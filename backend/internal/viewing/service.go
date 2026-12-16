package viewing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PavelKunavin/Vera/backend/internal/billing"
	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
)

// CinemaRooms is the subset of the cinemaroom module the viewing service needs.
// It is defined here (at the consumer) so the service depends on behaviour
// rather than a concrete type, and so it can be tested with a fake. GetRoom
// both confirms the room exists and confirms the caller is a member of it: a
// non-member receives cinemaroom.ErrNotFound, exactly as for a missing room.
type CinemaRooms interface {
	GetRoom(ctx context.Context, accountID, roomID string) (cinemaroom.RoomDetails, error)
}

// Catalog is the subset of the catalog module the viewing service needs.
type Catalog interface {
	GetContent(ctx context.Context, id string) (catalog.Content, error)
	GetEpisode(ctx context.Context, episodeID string) (catalog.EpisodeContext, error)
}

// Licensing is the subset of the licensing module the viewing service needs.
type Licensing interface {
	CheckAvailability(ctx context.Context, req licensing.CheckRequest) (licensing.Decision, error)
}

// Billing is the subset of the billing module the viewing service needs. The
// viewing module never duplicates billing's transition logic: it only reads a
// payment to confirm who it belongs to and whether it was paid.
type Billing interface {
	GetPayment(ctx context.Context, id string) (billing.Payment, error)
}

// Service implements the viewing use cases: creating sessions under a licence
// check, reading them, managing participants and driving the session lifecycle
// through its state machine. Its dependencies are injected explicitly and it
// holds no global state.
type Service struct {
	store           *store
	rooms           CinemaRooms
	catalog         Catalog
	licensing       Licensing
	billing         Billing
	logger          *slog.Logger
	defaultPageSize int
	maxPageSize     int
	clock           func() time.Time

	// deferLicensingChecks disables the mandatory content-licence availability
	// check at session creation and stores no licence snapshot (the columns are
	// NULL, meaning "no licence"). It is a development/test aid (see the
	// platform config's Licensing setting); production never enables it. All
	// other rules (room membership, publication, duration, payment) are
	// unaffected.
	deferLicensingChecks bool
}

// NewService builds the viewing service on top of the given pool and the
// collaborating modules. Zero Config fields fall back to the documented
// defaults.
func NewService(
	pool *pgxpool.Pool,
	rooms CinemaRooms,
	catalog Catalog,
	licensing Licensing,
	billing Billing,
	cfg Config,
	logger *slog.Logger,
) *Service {
	if cfg.DefaultPageSize <= 0 {
		cfg.DefaultPageSize = DefaultPageSize
	}
	if cfg.MaxPageSize <= 0 {
		cfg.MaxPageSize = MaxPageSize
	}
	if cfg.DefaultPageSize > cfg.MaxPageSize {
		cfg.DefaultPageSize = cfg.MaxPageSize
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	return &Service{
		store:                newStore(pool),
		rooms:                rooms,
		catalog:              catalog,
		licensing:            licensing,
		billing:              billing,
		logger:               logger,
		defaultPageSize:      cfg.DefaultPageSize,
		maxPageSize:          cfg.MaxPageSize,
		clock:                clock,
		deferLicensingChecks: cfg.DeferLicensingChecks,
	}
}

// CreateSession creates a viewing session in a cinema room the organiser is a
// member of, about a published catalog entry, under a licence availability
// check performed at creation time.
//
// The check covers license activity, validity window, territory, group-viewing
// permission, the expected viewer count and the expected duration. If it does
// not allow the use, creation is refused and no session is created. On success
// the licence conditions are captured as an immutable snapshot stored alongside
// the session, so a later change to the licence can never silently change an
// existing session. The organiser is added as the session's organiser
// participant in the same transaction.
func (s *Service) CreateSession(ctx context.Context, organizerID string, p CreateSessionParams) (SessionDetails, error) {
	if !isUUID(p.RoomID) || !isUUID(p.ContentID) {
		return SessionDetails{}, ErrInvalidInput
	}
	territory := normalizeTerritory(p.Territory)
	if !validTerritory(territory) {
		return SessionDetails{}, ErrInvalidInput
	}
	if p.ExpectedViewers < 0 || p.ExpectedDurationSeconds < 0 {
		return SessionDetails{}, ErrInvalidInput
	}
	expectedViewers := p.ExpectedViewers
	if expectedViewers == 0 {
		// The organiser is always the first viewer.
		expectedViewers = 1
	}

	// The organiser must be a member of the room. A non-member (or a missing
	// room) is reported as denied access.
	member, err := s.memberOfRoom(ctx, organizerID, p.RoomID)
	if err != nil {
		return SessionDetails{}, err
	}
	if !member {
		return SessionDetails{}, ErrRoomAccessDenied
	}

	// The content must exist and be published in the catalog.
	content, err := s.catalog.GetContent(ctx, p.ContentID)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			return SessionDetails{}, ErrContentUnavailable
		}
		return SessionDetails{}, fmt.Errorf("get content: %w", err)
	}

	// A concrete episode, when chosen, must belong to the chosen series. This
	// keeps the content selection unambiguous and reuses the catalog's own
	// series/season/episode model.
	episodeID := ""
	var episodeDurationSeconds *int
	if p.EpisodeID != "" {
		if !isUUID(p.EpisodeID) {
			return SessionDetails{}, ErrInvalidInput
		}
		if content.Type != catalog.ContentTypeSeries {
			return SessionDetails{}, ErrInvalidInput
		}
		episodeCtx, err := s.catalog.GetEpisode(ctx, p.EpisodeID)
		if err != nil {
			if errors.Is(err, catalog.ErrNotFound) {
				return SessionDetails{}, ErrContentUnavailable
			}
			return SessionDetails{}, fmt.Errorf("get episode: %w", err)
		}
		if episodeCtx.ContentID != p.ContentID {
			return SessionDetails{}, ErrInvalidInput
		}
		episodeID = p.EpisodeID
		episodeDurationSeconds = episodeCtx.Episode.DurationSeconds
	}

	// The selection must resolve to a single, known, positive playable
	// duration before a session is created: a movie takes its own duration, an
	// episode takes the selected episode's duration, and a series session with
	// no episode selects no single playable item and therefore has none. Content
	// whose duration is unknown is not admitted to viewing, so a later seek can
	// never be left unbounded. Viewing stores no duration itself; the catalog
	// remains the single source of truth.
	if !selectionDurationKnown(content, episodeID, episodeDurationSeconds) {
		return SessionDetails{}, ErrContentUnavailable
	}

	// Unless the permissive prototype mode is on, the licensing availability
	// check is mandatory and fail-closed: a missing or denied licence refuses
	// creation. In the prototype mode (development/test only) a session is
	// created without a licence snapshot (the columns are NULL, meaning "no
	// licence"), so the end-to-end prototype can run with test content that has
	// no real ContentLicense.
	var snapshot *licensing.TermsSnapshot
	if !s.deferLicensingChecks {
		decision, err := s.licensing.CheckAvailability(ctx, licensing.CheckRequest{
			ContentID:              p.ContentID,
			At:                     time.Now().UTC(),
			Territory:              territory,
			ViewerCount:            expectedViewers,
			SessionDurationSeconds: p.ExpectedDurationSeconds,
		})
		if err != nil {
			if errors.Is(err, licensing.ErrInvalidInput) || errors.Is(err, licensing.ErrNotFound) {
				return SessionDetails{}, ErrInvalidInput
			}
			return SessionDetails{}, fmt.Errorf("check availability: %w", err)
		}
		if !decision.Allowed || decision.Snapshot == nil {
			return SessionDetails{}, fmt.Errorf("%w: %s", ErrLicenseUnavailable, decision.Outcome)
		}
		snapshot = decision.Snapshot
	}

	session, err := s.store.createSession(ctx, createSessionRecord{
		RoomID:      p.RoomID,
		ContentID:   p.ContentID,
		ContentType: content.Type,
		EpisodeID:   episodeID,
		Territory:   territory,
	}, organizerID, snapshot)
	if err != nil {
		return SessionDetails{}, err
	}
	return s.details(ctx, session)
}

// GetSession returns a session with its participants, but only when the caller
// is the organiser or a member of the session's cinema room. A caller without
// access receives ErrNotFound, so session existence is not disclosed.
func (s *Service) GetSession(ctx context.Context, accountID, sessionID string) (SessionDetails, error) {
	if !isUUID(sessionID) {
		return SessionDetails{}, ErrNotFound
	}
	session, err := s.store.getSession(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return SessionDetails{}, ErrNotFound
		}
		return SessionDetails{}, err
	}
	if err := s.requireAccess(ctx, accountID, session); err != nil {
		return SessionDetails{}, err
	}
	// Lazy enforcement: an active session past its watch deadline must not be
	// reported as still running, so it is finished before the details are read.
	if session.Status == StatusActive && s.overDeadline(session, time.Now().UTC()) {
		if finished, ferr := s.finishOverdue(ctx, sessionID); ferr == nil {
			session = finished
		} else if !errors.Is(ferr, errInvalidTransition) && !isNotFound(ferr) {
			return SessionDetails{}, ferr
		}
	}
	return s.details(ctx, session)
}

// ListRoomSessions returns one page of a cinema room's sessions, newest first.
// It requires the caller to be a member of the room; a non-member receives
// ErrNotFound.
func (s *Service) ListRoomSessions(ctx context.Context, accountID, roomID string, filter ListFilter) ([]Session, Page, error) {
	if !isUUID(roomID) {
		return nil, Page{}, ErrNotFound
	}
	page, err := s.resolvePage(filter.Limit, filter.Offset)
	if err != nil {
		return nil, Page{}, err
	}
	member, err := s.memberOfRoom(ctx, accountID, roomID)
	if err != nil {
		return nil, Page{}, err
	}
	if !member {
		return nil, Page{}, ErrNotFound
	}

	// Lazy enforcement: finish the room's overdue active sessions before
	// listing, so a session past its watch deadline is never reported as active.
	if err := s.store.finishOverdueActiveSessions(ctx, roomID); err != nil {
		return nil, Page{}, err
	}
	sessions, err := s.store.listRoomSessions(ctx, roomID, page.Limit, page.Offset)
	if err != nil {
		return nil, Page{}, err
	}
	if sessions == nil {
		sessions = []Session{}
	}
	return sessions, page, nil
}

// HasActiveSession reports whether a cinema room has a viewing session in
// progress. It is used by the cinemaroom module to freeze a room's film
// selection while a session is running, so the selection and the session stay
// consistent. It is a read-only, membership-free query: the caller is trusted
// internal code (another module), not an end user, and it discloses only a
// boolean.
func (s *Service) HasActiveSession(ctx context.Context, roomID string) (bool, error) {
	if !isUUID(roomID) {
		return false, nil
	}
	return s.store.hasActiveSession(ctx, roomID)
}

// Join adds the caller to a session as a viewer. The caller must be a member of
// the session's cinema room. The session must accept participants (a cancelled,
// ended or expired session does not) and the number of active participants must
// not exceed the viewer limit captured from the licence. A repeated join by an
// already-active participant is idempotent: the existing record is returned and
// no duplicate is created, even under a concurrent race.
func (s *Service) Join(ctx context.Context, accountID, sessionID string) (Participant, bool, error) {
	if !isUUID(sessionID) {
		return Participant{}, false, ErrNotFound
	}
	session, err := s.store.getSession(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return Participant{}, false, ErrNotFound
		}
		return Participant{}, false, err
	}
	if err := s.requireAccess(ctx, accountID, session); err != nil {
		return Participant{}, false, err
	}

	participant, created, err := s.store.joinParticipant(ctx, sessionID, accountID)
	if err != nil {
		if errors.Is(err, errSessionUnavailable) {
			return Participant{}, false, ErrSessionNotJoinable
		}
		if errors.Is(err, errParticipantLimit) {
			return Participant{}, false, ErrParticipantLimit
		}
		if isNotFound(err) {
			return Participant{}, false, ErrNotFound
		}
		return Participant{}, false, err
	}
	return participant, created, nil
}

// Leave marks the caller as having left a session. The organiser cannot leave
// (ErrOrganizerCannotLeave); leaving a session one is not active in is
// idempotent and succeeds.
func (s *Service) Leave(ctx context.Context, accountID, sessionID string) error {
	if !isUUID(sessionID) {
		return ErrNotFound
	}
	if _, err := s.store.getSession(ctx, sessionID); err != nil {
		if isNotFound(err) {
			return ErrNotFound
		}
		return err
	}

	err := s.store.leaveParticipant(ctx, sessionID, accountID)
	if err == nil {
		return nil
	}
	if errors.Is(err, errOrganizerCannotGo) {
		return ErrOrganizerCannotLeave
	}
	return err
}

// LinkPayment links a billing payment to a session. Only the organiser may do
// so, and only while the session is pending payment. The payment must belong to
// this session and to the expected payer (the organiser, for the first version)
// — both are verified through billing's public interface, never assumed from the
// client. Linking the same payment again is idempotent; linking a different
// payment after one is set is refused.
func (s *Service) LinkPayment(ctx context.Context, accountID, sessionID, paymentID string) (Session, error) {
	if !isUUID(sessionID) || !isUUID(paymentID) {
		return Session{}, ErrInvalidInput
	}
	session, err := s.store.getSession(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	if err := s.requireManage(ctx, accountID, session); err != nil {
		return Session{}, err
	}

	payment, err := s.billing.GetPayment(ctx, paymentID)
	if err != nil {
		if errors.Is(err, billing.ErrNotFound) {
			return Session{}, ErrPaymentMismatch
		}
		return Session{}, fmt.Errorf("get payment: %w", err)
	}
	if payment.ViewingSessionID != sessionID {
		return Session{}, ErrPaymentMismatch
	}
	// For the first version the organiser is the expected payer. This is a
	// deliberate v1 convenience: the check lives here, not in the schema, so
	// changing who may pay does not require a migration.
	if payment.PayerID != session.OrganizerID {
		return Session{}, ErrPaymentMismatch
	}

	updated, err := s.store.linkPayment(ctx, sessionID, paymentID)
	if err != nil {
		if errors.Is(err, errPaymentLinkFrozen) {
			return Session{}, ErrPaymentMismatch
		}
		if errors.Is(err, errInvalidTransition) {
			return Session{}, ErrInvalidTransition
		}
		if isNotFound(err) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	return updated, nil
}

// ConfirmPayment moves a session to ready after verifying, through billing,
// that the linked payment was actually confirmed as paid. The client's claim of
// a successful payment is never trusted: the payment's status is read from
// billing. Only the organiser may do so. A session with no linked payment is
// ErrPaymentNotLinked; a payment that is not paid is ErrPaymentNotPaid.
func (s *Service) ConfirmPayment(ctx context.Context, accountID, sessionID string) (Session, error) {
	if !isUUID(sessionID) {
		return Session{}, ErrNotFound
	}
	session, err := s.store.getSession(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	if err := s.requireManage(ctx, accountID, session); err != nil {
		return Session{}, err
	}
	if session.Status == StatusReady {
		// Idempotent: already confirmed.
		return session, nil
	}
	if session.PaymentID == nil {
		return Session{}, ErrPaymentNotLinked
	}

	payment, err := s.billing.GetPayment(ctx, *session.PaymentID)
	if err != nil {
		if errors.Is(err, billing.ErrNotFound) {
			return Session{}, ErrPaymentMismatch
		}
		return Session{}, fmt.Errorf("get payment: %w", err)
	}
	if payment.ViewingSessionID != sessionID || payment.PayerID != session.OrganizerID {
		return Session{}, ErrPaymentMismatch
	}
	if payment.Status != billing.StatusPaid {
		return Session{}, ErrPaymentNotPaid
	}

	updated, err := s.store.transitionTo(ctx, sessionID, StatusReady)
	if err != nil {
		if errors.Is(err, errInvalidTransition) {
			return Session{}, ErrInvalidTransition
		}
		if isNotFound(err) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	return updated, nil
}

// Start begins viewing. Only the organiser may do so. The session must be ready
// (its payment confirmed); starting an unready session is ErrInvalidTransition.
// If the licence validity window has already passed before the session started,
// the session moves to expired and ErrSessionExpired is returned instead.
func (s *Service) Start(ctx context.Context, accountID, sessionID string) (Session, error) {
	if !isUUID(sessionID) {
		return Session{}, ErrNotFound
	}
	session, err := s.store.getSession(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	if err := s.requireManage(ctx, accountID, session); err != nil {
		return Session{}, err
	}

	// A not-yet-started session whose licence validity has passed expires
	// rather than starting.
	if (session.Status == StatusPendingPayment || session.Status == StatusReady) &&
		s.expired(session, time.Now().UTC()) {
		if _, err := s.store.transitionTo(ctx, sessionID, StatusExpired); err != nil {
			if !errors.Is(err, errInvalidTransition) && !isNotFound(err) {
				return Session{}, err
			}
		}
		return Session{}, ErrSessionExpired
	}

	updated, err := s.store.transitionTo(ctx, sessionID, StatusActive)
	if err != nil {
		if errors.Is(err, errInvalidTransition) {
			return Session{}, ErrInvalidTransition
		}
		if isNotFound(err) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	return updated, nil
}

// End finishes an active session. Only the organiser may do so. Ending a
// session that has already ended is idempotent; ending one that never started
// is ErrInvalidTransition.
func (s *Service) End(ctx context.Context, accountID, sessionID string) (Session, error) {
	return s.manageTransition(ctx, accountID, sessionID, StatusEnded)
}

// Cancel cancels a session before it started. Only the organiser may do so. A
// session may be cancelled while pending payment or ready; cancelling an already
// cancelled session is idempotent, and cancelling an active or ended one is
// ErrInvalidTransition.
func (s *Service) Cancel(ctx context.Context, accountID, sessionID string) (Session, error) {
	return s.manageTransition(ctx, accountID, sessionID, StatusCancelled)
}

// manageTransition is the shared body of the organiser-only lifecycle
// transitions: it loads the session, enforces the organiser's rights and moves
// the session to the target status, whose legality the state machine decides.
func (s *Service) manageTransition(ctx context.Context, accountID, sessionID string, to Status) (Session, error) {
	if !isUUID(sessionID) {
		return Session{}, ErrNotFound
	}
	session, err := s.store.getSession(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	if err := s.requireManage(ctx, accountID, session); err != nil {
		return Session{}, err
	}

	updated, err := s.store.transitionTo(ctx, sessionID, to)
	if err != nil {
		if errors.Is(err, errInvalidTransition) {
			return Session{}, ErrInvalidTransition
		}
		if isNotFound(err) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	return updated, nil
}

// details loads a session together with its participants.
func (s *Service) details(ctx context.Context, session Session) (SessionDetails, error) {
	participants, err := s.store.listParticipants(ctx, session.ID)
	if err != nil {
		return SessionDetails{}, err
	}
	if participants == nil {
		participants = []Participant{}
	}
	return SessionDetails{Session: session, Participants: participants}, nil
}

// memberOfRoom reports whether accountID is a member of roomID, using
// cinemaroom's public interface. A missing room and non-membership are
// indistinguishable, matching cinemaroom's own behaviour.
func (s *Service) memberOfRoom(ctx context.Context, accountID, roomID string) (bool, error) {
	_, err := s.rooms.GetRoom(ctx, accountID, roomID)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, cinemaroom.ErrNotFound) {
		return false, nil
	}
	return false, fmt.Errorf("get room: %w", err)
}

// requireAccess allows the organiser or any member of the session's room. A
// caller who is neither receives ErrNotFound, so a session's existence is not
// disclosed to outsiders.
func (s *Service) requireAccess(ctx context.Context, accountID string, session Session) error {
	if accountID == session.OrganizerID {
		return nil
	}
	member, err := s.memberOfRoom(ctx, accountID, session.RoomID)
	if err != nil {
		return err
	}
	if !member {
		return ErrNotFound
	}
	return nil
}

// requireManage allows only the organiser. A member who is not the organiser
// receives ErrForbidden; a caller with no access at all receives ErrNotFound.
func (s *Service) requireManage(ctx context.Context, accountID string, session Session) error {
	if accountID == session.OrganizerID {
		return nil
	}
	member, err := s.memberOfRoom(ctx, accountID, session.RoomID)
	if err != nil {
		return err
	}
	if !member {
		return ErrNotFound
	}
	return ErrForbidden
}

// expired reports whether a session has passed the end of its licence validity
// window at instant at. An open-ended licence (no valid_until), or a session
// with no licence snapshot at all, never expires.
func (s *Service) expired(session Session, at time.Time) bool {
	return session.License != nil && session.License.ValidUntil != nil && !at.Before(*session.License.ValidUntil)
}

// overDeadline reports whether an active session has passed its watch deadline
// at instant at. The deadline is the one fixed when the session started, from
// the licence snapshot's maximum duration clamped to the snapshot's validity
// end; a session that never started (no deadline) is never over it.
func (s *Service) overDeadline(session Session, at time.Time) bool {
	return session.WatchDeadline != nil && !at.Before(*session.WatchDeadline)
}

// finishOverdue finishes a session whose watch deadline has passed, using the
// existing active -> ended transition. It returns the ended session.
func (s *Service) finishOverdue(ctx context.Context, sessionID string) (Session, error) {
	return s.store.transitionTo(ctx, sessionID, StatusEnded)
}

// resolvePage validates a requested limit/offset pair and fills in the default
// page size. A limit of zero means "use the default"; a negative limit or
// offset, or a limit above the configured maximum, is ErrInvalidInput.
func (s *Service) resolvePage(limit, offset int) (Page, error) {
	if offset < 0 || limit < 0 {
		return Page{}, ErrInvalidInput
	}
	if limit == 0 {
		limit = s.defaultPageSize
	}
	if limit > s.maxPageSize {
		return Page{}, ErrInvalidInput
	}
	return Page{Limit: limit, Offset: offset}, nil
}

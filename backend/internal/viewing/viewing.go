// Package viewing implements the Vera viewing module: shared viewing sessions
// held inside a cinema room, the participants who join them, the licence
// conditions captured when they are created, and their lifecycle.
//
// A viewing session is a concrete, jointly-watched running of one catalog entry
// inside one cinema room. It is deliberately NOT a playback or streaming
// record: realtime transport, chat and playback synchronisation are separate,
// later modules.
//
// The module owns the viewing_sessions and viewing_participants tables. It
// cooperates with the other modules entirely through their public interfaces:
//
//   - cinemaroom: a session may only be created in a room the organiser is a
//     member of, and only room members may see a session or join it;
//   - catalog: a session may only reference existing, published content, and a
//     chosen episode must belong to the chosen series;
//   - licensing: creation is refused unless an availability check allows the
//     use, and the resulting TermsSnapshot is captured and stored so a later
//     change to the licence can never silently change the session;
//   - billing: a session stores the id of the payment it is for, and only a
//     payment confirmed paid by billing moves a session to ready.
//
// The module never writes another module's tables and never duplicates their
// business rules. References to a room, a catalog entry and a payment are
// stored as plain uuids and validated through those modules' public
// interfaces, because each module owns its own tables.
package viewing

import (
	"errors"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
)

// Status is the lifecycle state of a viewing session. Transitions between
// states are constrained (see the Service and the database guard): a session
// only follows the allowed paths, so a cancelled session cannot be started and
// an ended session is final.
//
// Payment and viewing are separate processes: the payment's own status lives in
// the billing module and is never stored here. A session's status only reflects
// where the session itself is in its lifecycle.
type Status string

const (
	// StatusPendingPayment is a session that has been created but whose payment
	// has not yet been confirmed. It cannot be started.
	StatusPendingPayment Status = "pending_payment"

	// StatusReady is a session whose payment has been confirmed; it is ready to
	// be started.
	StatusReady Status = "ready"

	// StatusActive is a session whose viewing has started.
	StatusActive Status = "active"

	// StatusEnded is a session whose viewing has finished. It is final.
	StatusEnded Status = "ended"

	// StatusCancelled is a session cancelled before it started. It is final.
	StatusCancelled Status = "cancelled"

	// StatusExpired is a session that passed the end of its licence validity
	// before it started. It is final.
	StatusExpired Status = "expired"
)

// Valid reports whether s is a known session status.
func (s Status) Valid() bool {
	switch s {
	case StatusPendingPayment, StatusReady, StatusActive, StatusEnded, StatusCancelled, StatusExpired:
		return true
	default:
		return false
	}
}

// ParticipantRole is an account's role inside a session. The organiser is the
// account that created the session; every other participant is a viewer.
type ParticipantRole string

const (
	// RoleOrganizer is the account that organised the session. There is exactly
	// one, and it cannot leave the session.
	RoleOrganizer ParticipantRole = "organizer"

	// RoleViewer is an invited or joining participant.
	RoleViewer ParticipantRole = "viewer"
)

// Valid reports whether r is a known participant role.
func (r ParticipantRole) Valid() bool {
	return r == RoleOrganizer || r == RoleViewer
}

// ParticipationState is the state of one participation record. A participant
// is active while they are in the session and left after they leave; a left
// record is final and joining again creates a new record.
type ParticipationState string

const (
	// ParticipationActive is a participant currently in the session.
	ParticipationActive ParticipationState = "active"

	// ParticipationLeft is a participant who has left the session.
	ParticipationLeft ParticipationState = "left"
)

// Valid reports whether s is a known participation state.
func (s ParticipationState) Valid() bool {
	return s == ParticipationActive || s == ParticipationLeft
}

// Sentinel errors returned by the Service. HTTP handlers map them to stable
// status codes. A denied availability check is a normal business outcome, not
// an error: it is reported through ErrLicenseUnavailable with the specific
// licence outcome carried in the message.
var (
	// ErrNotFound is returned when a session does not exist, or when the caller
	// is not allowed to know that it does.
	ErrNotFound = errors.New("viewing: session not found")

	// ErrInvalidInput is returned when a caller supplies an invalid argument,
	// such as a malformed identifier, a bad territory or an inconsistent
	// episode/content choice.
	ErrInvalidInput = errors.New("viewing: invalid input")

	// ErrForbidden is returned when the caller is authenticated but not allowed
	// to perform the operation (for example, a viewer trying to start a
	// session).
	ErrForbidden = errors.New("viewing: operation not permitted")

	// ErrRoomAccessDenied is returned when the organiser or a joining account
	// is not a member of the session's cinema room.
	ErrRoomAccessDenied = errors.New("viewing: no access to the cinema room")

	// ErrContentUnavailable is returned when the chosen content does not exist
	// or is not published in the catalog.
	ErrContentUnavailable = errors.New("viewing: content is not available")

	// ErrLicenseUnavailable is returned when the licensing availability check
	// does not allow the use. The specific outcome is carried in the error
	// message.
	ErrLicenseUnavailable = errors.New("viewing: content is not licensed for this session")

	// ErrParticipantLimit is returned when joining would exceed the viewer
	// limit captured from the licence.
	ErrParticipantLimit = errors.New("viewing: participant limit reached")

	// ErrSessionNotJoinable is returned when the session is in a state that
	// does not accept new participants (ended, cancelled or expired).
	ErrSessionNotJoinable = errors.New("viewing: session does not accept participants")

	// ErrOrganizerCannotLeave is returned when the organiser tries to leave;
	// there is no ownership transfer, so an organiser always stays.
	ErrOrganizerCannotLeave = errors.New("viewing: the organiser cannot leave the session")

	// ErrInvalidTransition is returned when an operation would move a session
	// through a transition the state machine forbids, such as starting a
	// cancelled session or ending one that never started.
	ErrInvalidTransition = errors.New("viewing: invalid status transition")

	// ErrPaymentNotLinked is returned when a session is expected to have a
	// linked payment but does not.
	ErrPaymentNotLinked = errors.New("viewing: no payment linked to the session")

	// ErrPaymentMismatch is returned when a linked payment does not belong to
	// the session or was not made by the expected payer.
	ErrPaymentMismatch = errors.New("viewing: payment does not belong to this session or payer")

	// ErrPaymentNotPaid is returned when the linked payment has not been
	// confirmed as successfully paid by billing.
	ErrPaymentNotPaid = errors.New("viewing: payment is not confirmed as paid")

	// ErrSessionExpired is returned when a session passed the end of its
	// licence validity before it started, so it can no longer be used.
	ErrSessionExpired = errors.New("viewing: session has expired")
)

// Internal errors used to translate storage results. They are wrapped, never
// returned to callers and never leak.
var (
	errRowNotFound        = errors.New("viewing: row not found")
	errInvalidTransition  = errors.New("viewing: invalid transition")
	errParticipantLimit   = errors.New("viewing: participant limit")
	errPaymentLinkFrozen  = errors.New("viewing: payment link is frozen")
	errOrganizerCannotGo  = errors.New("viewing: organiser cannot leave")
	errSessionUnavailable = errors.New("viewing: session unavailable")
)

// Session is a shared viewing session.
type Session struct {
	ID string
	// RoomID is the cinema room the session happens in. It references the
	// cinemaroom module by id only.
	RoomID string
	// ContentID is the catalog entry the session is about; ContentType is its
	// kind, captured so the reference is unambiguous.
	ContentID   string
	ContentType catalog.ContentType
	// EpisodeID is the specific episode for a series session, or nil for a
	// movie or a whole-series session.
	EpisodeID *string
	// OrganizerID is the account that organised the session. It is a role
	// separate from the cinema room owner.
	OrganizerID string
	// Status is the session's lifecycle state.
	Status Status
	// Territory is the territory the availability check was evaluated for.
	Territory string
	// PaymentID is the linked billing payment, if any.
	PaymentID *string
	// License is the licence snapshot captured at creation, or nil when the
	// session was created without a licence (the development/test prototype
	// mode). Nil means "no licence snapshot", never a zero-valued licence.
	License   *licensing.TermsSnapshot
	CreatedAt time.Time
	UpdatedAt time.Time
	// StartedAt/EndedAt/CancelledAt/ExpiredAt are set by the corresponding
	// transition and remain set afterwards.
	StartedAt   *time.Time
	EndedAt     *time.Time
	CancelledAt *time.Time
	ExpiredAt   *time.Time
	// WatchDeadline is the moment after which viewing must stop. It is set once,
	// when the session becomes active, as started_at plus the licence snapshot's
	// MaxSessionDurationSeconds, clamped to the snapshot's ValidUntil when the
	// licence ends sooner. It is derived only from the immutable snapshot, so
	// neither a later licence change nor repeated requests can extend it. It is
	// nil until the session has started.
	WatchDeadline *time.Time
}

// Participant is one participant of a session.
type Participant struct {
	ID        string
	SessionID string
	AccountID string
	Role      ParticipantRole
	State     ParticipationState
	JoinedAt  time.Time
	LeftAt    *time.Time
}

// SessionDetails is a session together with its participants.
type SessionDetails struct {
	Session
	Participants []Participant
}

// CreateSessionParams describes a new session. The organiser is supplied by
// trusted internal context (the authenticated account), never parsed from an
// untrusted field by this module.
type CreateSessionParams struct {
	// RoomID is the cinema room the session happens in. The organiser must be
	// a member of it.
	RoomID string

	// ContentID is the catalog entry the session is about. It must exist and be
	// published, and the licensing check must allow the use.
	ContentID string

	// EpisodeID optionally selects one episode of a series. When set, the
	// content must be a series and the episode must belong to it. It is left
	// empty for a movie or a whole-series session.
	EpisodeID string

	// Territory is the ISO 3166-1 alpha-2 code of the session. How the
	// territory is determined is not yet a settled product question; for the
	// first version it is supplied by the caller.
	Territory string

	// ExpectedViewers is the number of viewers the session is expected to
	// have, used in the licence availability check. Zero means "just the
	// organiser" (one viewer).
	ExpectedViewers int

	// ExpectedDurationSeconds is the expected duration of the session in
	// seconds, used in the licence availability check. Zero means "not
	// specified", in which case the duration limit is not pre-checked here (the
	// captured snapshot still bounds the session).
	ExpectedDurationSeconds int
}

// ListFilter narrows and pages a session listing.
type ListFilter struct {
	Limit  int
	Offset int
}

// Page size bounds. DefaultPageSize is used when a caller does not specify a
// limit; MaxPageSize caps how much a single request can ask for.
const (
	DefaultPageSize = 20
	MaxPageSize     = 100
)

// Page is a resolved, validated page request.
type Page struct {
	Limit  int
	Offset int
}

// Config holds the tunable viewing settings. Zero values fall back to the
// documented defaults in NewService.
type Config struct {
	// DefaultPageSize is the page size used when a listing omits the limit.
	DefaultPageSize int

	// MaxPageSize is the largest page size a single listing may ask for.
	MaxPageSize int

	// Clock returns the current time. It is the single source of "now" for
	// playback commands and snapshots, so the time anchor is always the server
	// clock and never a client-supplied value. A nil Clock uses time.Now. It
	// exists so tests can drive playback with a controlled clock instead of
	// sleeping.
	Clock func() time.Time

	// DeferLicensingChecks disables the mandatory content-licence availability
	// check at session creation and creates sessions without a licence snapshot
	// (the snapshot columns are NULL, meaning "no licence"). It is a
	// development/test aid (see the platform config's Licensing setting) and
	// must be false in production. Room-membership, publication, duration and
	// payment rules are unaffected.
	DeferLicensingChecks bool
}

// legalTransitions is the allowed session state machine, in one place. The
// database guard enforces the same rules, so a bug here cannot corrupt state.
var legalTransitions = map[Status]map[Status]bool{
	StatusPendingPayment: {
		StatusReady:     true,
		StatusCancelled: true,
		StatusExpired:   true,
	},
	StatusReady: {
		StatusActive:    true,
		StatusCancelled: true,
		StatusExpired:   true,
	},
	StatusActive: {
		StatusEnded: true,
	},
}

// canTransition reports whether from -> to is a legal transition.
func canTransition(from, to Status) bool {
	return legalTransitions[from][to]
}

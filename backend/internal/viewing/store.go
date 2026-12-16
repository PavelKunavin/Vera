package viewing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
)

// store holds the SQL queries owned by the viewing module. It is unexported so
// that other modules cannot bypass the Service and reach the tables directly.
type store struct {
	pool *pgxpool.Pool
}

func newStore(pool *pgxpool.Pool) *store {
	return &store{pool: pool}
}

// sessionColumns is the column list shared by the session queries, kept in one
// place so scanning stays in sync.
const sessionColumns = `id, room_id, content_id, content_type, episode_id, organizer_id,
    status, territory, payment_id,
    license_id, terms_version_id, terms_version, allows_group_viewing, max_viewers,
    max_session_duration_seconds, license_valid_from, license_valid_until,
    license_territories, snapshot_effective_at,
    created_at, updated_at, started_at, watch_deadline, ended_at, cancelled_at, expired_at`

// scanSession reads one session row in the order of sessionColumns. The licence
// snapshot columns are nullable: when no licence was captured every one of them
// is NULL and the session's License stays nil; otherwise they are all present
// (a storage CHECK keeps the snapshot all-or-nothing) and are loaded.
func scanSession(row pgx.Row) (Session, error) {
	var (
		s          Session
		contentTyp string
		status     string

		licenseID      *string
		termsVersionID *string
		termsVersion   *int
		allowsGroup    *bool
		maxViewers     *int
		maxDuration    *int
		validFrom      *time.Time
		validUntil     *time.Time
		territories    []string
		effectiveAt    *time.Time
	)
	err := row.Scan(
		&s.ID, &s.RoomID, &s.ContentID, &contentTyp, &s.EpisodeID, &s.OrganizerID,
		&status, &s.Territory, &s.PaymentID,
		&licenseID, &termsVersionID, &termsVersion,
		&allowsGroup, &maxViewers,
		&maxDuration, &validFrom, &validUntil,
		&territories, &effectiveAt,
		&s.CreatedAt, &s.UpdatedAt, &s.StartedAt, &s.WatchDeadline, &s.EndedAt, &s.CancelledAt, &s.ExpiredAt,
	)
	if err != nil {
		return Session{}, err
	}
	s.ContentType = catalog.ContentType(contentTyp)
	s.Status = Status(status)
	if licenseID != nil {
		snapshot := licensing.TermsSnapshot{
			LicenseID:                 *licenseID,
			TermsVersionID:            derefString(termsVersionID),
			Version:                   derefInt(termsVersion),
			AllowsGroupViewing:        derefBool(allowsGroup),
			MaxViewers:                derefInt(maxViewers),
			MaxSessionDurationSeconds: derefInt(maxDuration),
			ValidFrom:                 derefTime(validFrom),
			ValidUntil:                validUntil,
			Territories:               territories,
			EffectiveAt:               derefTime(effectiveAt),
		}
		// The snapshot's content id always equals the session's content id.
		snapshot.ContentID = s.ContentID
		s.License = &snapshot
	}
	return s, nil
}

// derefString/derefInt/derefBool/derefTime read a nullable snapshot column. They
// are only called once the snapshot's presence key (license_id) is known to be
// non-NULL, and the storage CHECK guarantees the rest of the snapshot is present
// too, so a nil here would be a storage invariant violation; the zero value is a
// safe fallback that never masks a missing requirement.
func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func derefBool(p *bool) bool {
	if p == nil {
		return false
	}
	return *p
}

func derefTime(p *time.Time) time.Time {
	if p == nil {
		return time.Time{}
	}
	return *p
}

// createSessionRecord is the resolved, internal description of a session to
// insert. It is separate from the public CreateSessionParams because the
// content type is resolved by the service from the catalog before the insert.
type createSessionRecord struct {
	RoomID      string
	ContentID   string
	ContentType catalog.ContentType
	EpisodeID   string
	Territory   string
}

// createSession inserts a session and its organiser participation row in one
// transaction, so a session is never left without its organiser and a failure
// leaves neither row behind. snapshot is nil when the session is created without
// a licence (the development/test prototype mode), in which case every snapshot
// column is stored as NULL.
func (s *store) createSession(ctx context.Context, p createSessionRecord, organizerID string, snapshot *licensing.TermsSnapshot) (Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Session{}, fmt.Errorf("begin create session transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const insertQ = `
INSERT INTO viewing_sessions (
    room_id, content_id, content_type, episode_id, organizer_id, status, territory,
    license_id, terms_version_id, terms_version, allows_group_viewing, max_viewers,
    max_session_duration_seconds, license_valid_from, license_valid_until,
    license_territories, snapshot_effective_at
)
VALUES ($1, $2, $3, $4, $5, 'pending_payment', $6,
        $7, $8, $9, $10, $11,
        $12, $13, $14,
        $15, $16)
RETURNING ` + sessionColumns

	var (
		licenseID      *string
		termsVersionID *string
		termsVersion   *int
		allowsGroup    *bool
		maxViewers     *int
		maxDuration    *int
		validFrom      *time.Time
		validUntil     *time.Time
		territories    []string
		effectiveAt    *time.Time
	)
	if snapshot != nil {
		licenseID = &snapshot.LicenseID
		termsVersionID = &snapshot.TermsVersionID
		termsVersion = &snapshot.Version
		allowsGroup = &snapshot.AllowsGroupViewing
		maxViewers = &snapshot.MaxViewers
		maxDuration = &snapshot.MaxSessionDurationSeconds
		validFrom = &snapshot.ValidFrom
		validUntil = snapshot.ValidUntil
		territories = snapshot.Territories
		effectiveAt = &snapshot.EffectiveAt
	}

	session, err := scanSession(tx.QueryRow(ctx, insertQ,
		p.RoomID, p.ContentID, contentTypeString(p.ContentType), nullableString(p.EpisodeID),
		organizerID, p.Territory,
		licenseID, termsVersionID, termsVersion,
		allowsGroup, maxViewers,
		maxDuration, validFrom, validUntil,
		territories, effectiveAt,
	))
	if err != nil {
		if isForeignKeyViolation(err) {
			return Session{}, ErrInvalidInput
		}
		return Session{}, fmt.Errorf("insert session: %w", err)
	}

	const organizerQ = `
INSERT INTO viewing_participants (session_id, account_id, role, state)
VALUES ($1, $2, 'organizer', 'active')`
	if _, err := tx.Exec(ctx, organizerQ, session.ID, organizerID); err != nil {
		if isForeignKeyViolation(err) {
			return Session{}, ErrInvalidInput
		}
		return Session{}, fmt.Errorf("insert organizer participant: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Session{}, fmt.Errorf("commit create session transaction: %w", err)
	}
	return session, nil
}

// getSession returns a session by id, or errRowNotFound.
func (s *store) getSession(ctx context.Context, id string) (Session, error) {
	const q = `SELECT ` + sessionColumns + ` FROM viewing_sessions WHERE id = $1`

	session, err := scanSession(s.pool.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, errRowNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("get session: %w", err)
	}
	return session, nil
}

// listRoomSessions returns one page of a room's sessions, newest first. The
// order is stable (created_at, then id, both descending) so pagination never
// skips or repeats rows.
func (s *store) listRoomSessions(ctx context.Context, roomID string, limit, offset int) ([]Session, error) {
	const q = `
SELECT ` + sessionColumns + `
FROM viewing_sessions
WHERE room_id = $1
ORDER BY created_at DESC, id DESC
LIMIT $2 OFFSET $3`

	rows, err := s.pool.Query(ctx, q, roomID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list room sessions: %w", err)
	}
	defer rows.Close()

	var out []Session
	for rows.Next() {
		session, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		out = append(out, session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list room sessions: %w", err)
	}
	return out, nil
}

// finishOverdueActiveSessions ends every active session of a room whose watch
// deadline has passed, in one set-based statement. It is the lazy, request-time
// enforcement of the permitted viewing window for listings, where there is no
// single row to lock: a session past its deadline cannot remain active, so it is
// finished through the existing active -> ended transition. The database guard
// owns the ended_at timestamp and validates the transition.
func (s *store) finishOverdueActiveSessions(ctx context.Context, roomID string) error {
	const q = `
UPDATE viewing_sessions
SET status = 'ended'
WHERE room_id = $1
  AND status = 'active'
  AND watch_deadline IS NOT NULL
  AND watch_deadline <= now()`
	if _, err := s.pool.Exec(ctx, q, roomID); err != nil {
		return fmt.Errorf("finish overdue active sessions: %w", err)
	}
	return nil
}

// hasActiveSession reports whether a room has a viewing session currently in
// progress (status active). It first finishes any overdue active session of the
// room, so a session past its watch deadline is not reported as still running.
func (s *store) hasActiveSession(ctx context.Context, roomID string) (bool, error) {
	if err := s.finishOverdueActiveSessions(ctx, roomID); err != nil {
		return false, err
	}
	const q = `
SELECT EXISTS (
    SELECT 1 FROM viewing_sessions
    WHERE room_id = $1 AND status = 'active'
)`
	var active bool
	if err := s.pool.QueryRow(ctx, q, roomID).Scan(&active); err != nil {
		return false, fmt.Errorf("check active session: %w", err)
	}
	return active, nil
}

// listParticipants returns a session's participants in join order.
func (s *store) listParticipants(ctx context.Context, sessionID string) ([]Participant, error) {
	const q = `
SELECT id, session_id, account_id, role, state, joined_at, left_at
FROM viewing_participants
WHERE session_id = $1
ORDER BY joined_at, id`

	rows, err := s.pool.Query(ctx, q, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list participants: %w", err)
	}
	defer rows.Close()

	var out []Participant
	for rows.Next() {
		p, err := scanParticipant(rows)
		if err != nil {
			return nil, fmt.Errorf("scan participant: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list participants: %w", err)
	}
	return out, nil
}

const participantColumns = `id, session_id, account_id, role, state, joined_at, left_at`

func scanParticipant(row pgx.Row) (Participant, error) {
	var (
		p     Participant
		role  string
		state string
	)
	if err := row.Scan(&p.ID, &p.SessionID, &p.AccountID, &role, &state, &p.JoinedAt, &p.LeftAt); err != nil {
		return Participant{}, err
	}
	p.Role = ParticipantRole(role)
	p.State = ParticipationState(state)
	return p, nil
}

// joinParticipant adds accountID as an active viewer of a session.
//
// The session row is locked FOR UPDATE for the whole operation, so concurrent
// joins to the same session serialise and the viewer count is checked against a
// stable value; the database's deferred limit trigger is the safety net. When
// the account already has an active participation row (a repeated join, even
// under a race) the existing row is returned and no new row is created.
func (s *store) joinParticipant(ctx context.Context, sessionID, accountID string) (Participant, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Participant{}, false, fmt.Errorf("begin join transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the session row and read its state, viewer limit and whether its
	// watch deadline has passed together. The deadline is evaluated with the
	// database clock, inside the lock, so a session that has run past its
	// permitted window cannot be joined even under a race. max_viewers comes
	// from the licence snapshot and is NULL for a session created without a
	// licence (the development/test prototype mode): NULL means "no
	// licence-imposed limit", so it is read as nullable.
	const lockQ = `
SELECT status, max_viewers,
       (watch_deadline IS NOT NULL AND watch_deadline <= now()) AS over_deadline
FROM viewing_sessions WHERE id = $1 FOR UPDATE`
	var (
		status string
		max    *int
		over   bool
	)
	err = tx.QueryRow(ctx, lockQ, sessionID).Scan(&status, &max, &over)
	if errors.Is(err, pgx.ErrNoRows) {
		return Participant{}, false, errRowNotFound
	}
	if err != nil {
		return Participant{}, false, fmt.Errorf("lock session: %w", err)
	}
	if !joinableStatus(Status(status)) {
		return Participant{}, false, errSessionUnavailable
	}
	if over {
		// The session is still active but its permitted window has ended. Finish
		// it here, inside the same transaction, using the existing active ->
		// ended transition, commit that, and refuse the join.
		const endQ = `UPDATE viewing_sessions SET status = 'ended' WHERE id = $1`
		if _, err := tx.Exec(ctx, endQ, sessionID); err != nil {
			return Participant{}, false, fmt.Errorf("end over-deadline session: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return Participant{}, false, fmt.Errorf("commit end over-deadline session: %w", err)
		}
		return Participant{}, false, errSessionUnavailable
	}

	// A repeated join by an account that is already an active participant is
	// idempotent: the existing row is returned and no new row is created. This
	// is checked before the viewer limit so an already-joined viewer can always
	// re-join a full session without error. Because the session row is locked,
	// concurrent joins by the same account serialise here.
	existing, err := readActiveParticipant(ctx, tx, sessionID, accountID)
	if err == nil {
		if err := tx.Commit(ctx); err != nil {
			return Participant{}, false, fmt.Errorf("commit join transaction: %w", err)
		}
		return existing, false, nil
	}
	if !errors.Is(err, errRowNotFound) {
		return Participant{}, false, err
	}

	const countQ = `
SELECT count(*) FROM viewing_participants WHERE session_id = $1 AND state = 'active'`
	var active int
	if err := tx.QueryRow(ctx, countQ, sessionID).Scan(&active); err != nil {
		return Participant{}, false, fmt.Errorf("count active participants: %w", err)
	}
	// A nil limit means the session captured no licence snapshot, so there is no
	// licence-imposed viewer count to enforce (the prototype mode). Otherwise
	// the captured snapshot's limit applies.
	if max != nil && active >= *max {
		return Participant{}, false, errParticipantLimit
	}

	const insertQ = `
INSERT INTO viewing_participants (session_id, account_id, role, state)
VALUES ($1, $2, 'viewer', 'active')
RETURNING ` + participantColumns
	p, err := scanParticipant(tx.QueryRow(ctx, insertQ, sessionID, accountID))
	if err != nil {
		if isUniqueViolation(err) {
			// Another active row already exists for this account (a repeated or
			// concurrent join). Return it as an idempotent success.
			existing, rerr := readActiveParticipant(ctx, tx, sessionID, accountID)
			if rerr != nil {
				return Participant{}, false, rerr
			}
			if err := tx.Commit(ctx); err != nil {
				return Participant{}, false, fmt.Errorf("commit join transaction: %w", err)
			}
			return existing, false, nil
		}
		if isForeignKeyViolation(err) {
			return Participant{}, false, ErrInvalidInput
		}
		return Participant{}, false, fmt.Errorf("insert participant: %w", err)
	}

	// Committing runs the deferred viewer-limit trigger; an over-limit join is
	// refused here even if the pre-check was bypassed.
	if err := tx.Commit(ctx); err != nil {
		if isCheckViolation(err) {
			return Participant{}, false, errParticipantLimit
		}
		return Participant{}, false, fmt.Errorf("commit join transaction: %w", err)
	}
	return p, true, nil
}

// readActiveParticipant returns the active participation row of an account in a
// session inside a transaction.
func readActiveParticipant(ctx context.Context, tx pgx.Tx, sessionID, accountID string) (Participant, error) {
	const q = `
SELECT ` + participantColumns + `
FROM viewing_participants
WHERE session_id = $1 AND account_id = $2 AND state = 'active'`
	p, err := scanParticipant(tx.QueryRow(ctx, q, sessionID, accountID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Participant{}, errRowNotFound
	}
	if err != nil {
		return Participant{}, fmt.Errorf("read active participant: %w", err)
	}
	return p, nil
}

// leaveParticipant marks an account's active participation row as left. The row
// is locked FOR UPDATE so a concurrent leave cannot race. The organiser cannot
// leave (errOrganizerCannotGo). An account with no active row (never joined, or
// already left) is an idempotent success.
func (s *store) leaveParticipant(ctx context.Context, sessionID, accountID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin leave transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const lockQ = `
SELECT id, role
FROM viewing_participants
WHERE session_id = $1 AND account_id = $2 AND state = 'active'
FOR UPDATE`
	var (
		id   string
		role string
	)
	err = tx.QueryRow(ctx, lockQ, sessionID, accountID).Scan(&id, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		// No active participation: treat a repeated leave as success.
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit leave transaction: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("lock participant: %w", err)
	}
	if ParticipantRole(role) == RoleOrganizer {
		return errOrganizerCannotGo
	}

	const updateQ = `
UPDATE viewing_participants
SET state = 'left', left_at = now()
WHERE id = $1`
	if _, err := tx.Exec(ctx, updateQ, id); err != nil {
		return fmt.Errorf("leave participant: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit leave transaction: %w", err)
	}
	return nil
}

// linkPayment sets a session's payment link once. The session row is locked FOR
// UPDATE. Linking the same payment again is an idempotent success; linking a
// different payment after one is set is refused (the database guard is the
// safety net); linking is only allowed while the session is pending_payment.
func (s *store) linkPayment(ctx context.Context, sessionID, paymentID string) (Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Session{}, fmt.Errorf("begin link payment transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const lockQ = `SELECT ` + sessionColumns + ` FROM viewing_sessions WHERE id = $1 FOR UPDATE`
	current, err := scanSession(tx.QueryRow(ctx, lockQ, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, errRowNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("lock session: %w", err)
	}

	if current.PaymentID != nil {
		if *current.PaymentID == paymentID {
			if err := tx.Commit(ctx); err != nil {
				return Session{}, fmt.Errorf("commit link payment transaction: %w", err)
			}
			return current, nil
		}
		return Session{}, errPaymentLinkFrozen
	}
	if current.Status != StatusPendingPayment {
		return Session{}, errInvalidTransition
	}

	const updateQ = `
UPDATE viewing_sessions
SET payment_id = $2
WHERE id = $1
RETURNING ` + sessionColumns
	updated, err := scanSession(tx.QueryRow(ctx, updateQ, sessionID, paymentID))
	if err != nil {
		if isCheckViolation(err) {
			return Session{}, errPaymentLinkFrozen
		}
		return Session{}, fmt.Errorf("link payment: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Session{}, fmt.Errorf("commit link payment transaction: %w", err)
	}
	return updated, nil
}

// transitionTo moves a session to the target status. The session row is locked
// FOR UPDATE. If the session is already in the target status the call is an
// idempotent success. A transition the state machine does not permit from the
// current status is errInvalidTransition; the database guard enforces the same
// rules and is the safety net, turning any rejected transition into the same
// error.
func (s *store) transitionTo(ctx context.Context, sessionID string, to Status) (Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Session{}, fmt.Errorf("begin transition transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const lockQ = `SELECT ` + sessionColumns + ` FROM viewing_sessions WHERE id = $1 FOR UPDATE`
	current, err := scanSession(tx.QueryRow(ctx, lockQ, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, errRowNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("lock session: %w", err)
	}

	if current.Status == to {
		if err := tx.Commit(ctx); err != nil {
			return Session{}, fmt.Errorf("commit transition transaction: %w", err)
		}
		return current, nil
	}
	if !canTransition(current.Status, to) {
		return Session{}, errInvalidTransition
	}

	const updateQ = `
UPDATE viewing_sessions
SET status = $2
WHERE id = $1
RETURNING ` + sessionColumns
	updated, err := scanSession(tx.QueryRow(ctx, updateQ, sessionID, string(to)))
	if err != nil {
		if isCheckViolation(err) {
			return Session{}, errInvalidTransition
		}
		return Session{}, fmt.Errorf("transition session: %w", err)
	}

	// A session that becomes active gains its playback state in the same
	// transaction, so the two can never disagree: an active session always has
	// a playback row, and a playback row only ever belongs to a started
	// session. The controller is the organiser for this first version; storing
	// it explicitly keeps the control rule distinct from the organiser role.
	if to == StatusActive {
		const playbackQ = `
INSERT INTO viewing_playback_states (session_id, status, position_ms, revision, controller_id)
VALUES ($1, 'paused', 0, 0, $2)
ON CONFLICT (session_id) DO NOTHING`
		if _, err := tx.Exec(ctx, playbackQ, sessionID, updated.OrganizerID); err != nil {
			if isForeignKeyViolation(err) {
				return Session{}, ErrInvalidInput
			}
			return Session{}, fmt.Errorf("create initial playback state: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return Session{}, fmt.Errorf("commit transition transaction: %w", err)
	}
	return updated, nil
}

// joinableStatus reports whether a session in this status accepts participants.
// A cancelled, ended or expired session does not.
func joinableStatus(s Status) bool {
	switch s {
	case StatusPendingPayment, StatusReady, StatusActive:
		return true
	default:
		return false
	}
}

// nullableString converts an empty string to a nil pointer, so an absent
// episode id is stored as NULL.
func nullableString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// contentTypeString renders a content type as the text the database stores.
func contentTypeString(t catalog.ContentType) string {
	return string(t)
}

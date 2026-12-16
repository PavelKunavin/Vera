package viewing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/PavelKunavin/Vera/backend/internal/platform/outbox"
)

// playbackColumns is the column list shared by the playback queries, kept in one
// place so scanning stays in sync.
const playbackColumns = `session_id, status, position_ms, updated_at, revision, controller_id, created_at`

// scanPlayback reads one playback row in the order of playbackColumns.
func scanPlayback(row pgx.Row) (PlaybackState, error) {
	var (
		p      PlaybackState
		status string
	)
	err := row.Scan(&p.SessionID, &status, &p.PositionMS, &p.UpdatedAt, &p.Revision, &p.ControllerID, &p.CreatedAt)
	if err != nil {
		return PlaybackState{}, err
	}
	p.Status = PlaybackStatus(status)
	return p, nil
}

// playbackEventPayload is the outbox payload published for a playback change.
// It carries only what a client needs to render the new state: no secrets, no
// tokens, no unnecessary personal data. The initiator is the account that issued
// the command; it is a session participant, so it is not private to the room.
type playbackEventPayload struct {
	SessionID   string    `json:"sessionId"`
	Revision    int64     `json:"revision"`
	Status      string    `json:"status"`
	PositionMS  int64     `json:"positionMs"`
	ServerTime  time.Time `json:"serverTime"`
	InitiatedBy string    `json:"initiatedBy"`
}

// playbackEventTopics are the outbox event types published for each accepted
// playback change.
const (
	eventPlaybackStarted = "playback.started"
	eventPlaybackPaused  = "playback.paused"
	eventPlaybackSeeked  = "playback.seeked"
)

// beginPlaybackCommand opens a transaction and locks the session and its
// playback row for the whole command, so concurrent commands serialise and the
// revision guard is evaluated against a stable value.
//
// It enforces, inside the lock, everything a playback command must satisfy
// before it can change state: the session exists and has a playback row, the
// caller is an active participant and the session's controller, and — for a
// command that is not a replay — the session is active and its watch deadline
// has not passed. A session that has run past its watch deadline is finished
// here (active -> ended) and reported as unavailable, rather than left active.
//
// Idempotency: when a non-empty key is supplied, it is resolved against the
// stored record under the lock and before any state-dependent rejection. A
// keyed retry of a committed command therefore returns that command's original
// result even if the revision (or the session's state) has since changed;
// reusing the key with different parameters is a conflict. An unkeyed command
// skips this entirely and behaves as before.
//
// The deadline is compared against the same server clock (now) the command uses
// as its time anchor, so one authoritative clock governs the whole command. now
// is the server time supplied by the service, never a client value.
//
// On success the caller owns the returned transaction and must Commit or
// Rollback it. When replay is non-nil the caller must still Commit (the
// transaction holds the locks but no changes were made). The deferred rollback
// the callers use is a no-op once committed.
func (s *store) beginPlaybackCommand(ctx context.Context, sessionID, accountID, scope, key, requestHash string, now time.Time) (pgx.Tx, PlaybackState, *PlaybackResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, PlaybackState{}, nil, fmt.Errorf("begin playback command transaction: %w", err)
	}
	// rollback defaults to true: every non-success return rolls the transaction
	// back, so a rejected command never leaks the connection or holds the row
	// lock. It is set to false on the paths that must keep or have already
	// completed the transaction: handing ownership to the caller (including the
	// replay hand-off) and the over-deadline finish that commits here.
	rollback := true
	defer func() {
		if rollback {
			_ = tx.Rollback(ctx)
		}
	}()

	const lockSessionQ = `
SELECT status, (watch_deadline IS NOT NULL AND watch_deadline <= $2) AS over_deadline
FROM viewing_sessions WHERE id = $1 FOR UPDATE`
	var (
		status string
		over   bool
	)
	err = tx.QueryRow(ctx, lockSessionQ, sessionID, now).Scan(&status, &over)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, PlaybackState{}, nil, errRowNotFound
	}
	if err != nil {
		return nil, PlaybackState{}, nil, fmt.Errorf("lock session for playback: %w", err)
	}

	const lockPlaybackQ = `SELECT ` + playbackColumns + ` FROM viewing_playback_states WHERE session_id = $1 FOR UPDATE`
	current, err := scanPlayback(tx.QueryRow(ctx, lockPlaybackQ, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		// An active session always has a playback row; if it is somehow
		// missing, playback is simply unavailable rather than a crash.
		return nil, PlaybackState{}, nil, errPlaybackUnavailable
	}
	if err != nil {
		return nil, PlaybackState{}, nil, fmt.Errorf("lock playback state: %w", err)
	}

	// The caller must be an active participant and the session's controller.
	// This is checked before idempotency so a caller who is not the controller
	// cannot replay another caller's command by guessing a key.
	const memberQ = `
SELECT 1 FROM viewing_participants
WHERE session_id = $1 AND account_id = $2 AND state = 'active'`
	var one int
	err = tx.QueryRow(ctx, memberQ, sessionID, accountID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, PlaybackState{}, nil, errPlaybackForbidden
	}
	if err != nil {
		return nil, PlaybackState{}, nil, fmt.Errorf("check playback participant: %w", err)
	}
	if accountID != current.ControllerID {
		return nil, PlaybackState{}, nil, errPlaybackForbidden
	}

	// Idempotency, before any state-dependent rejection: a committed command is
	// replayable regardless of later changes. The lock serialises concurrent
	// commands for the same session, so a second command with the same key sees
	// the first one's record here.
	if key != "" {
		rec, found, err := resolvePlaybackIdempotencyTx(ctx, tx, sessionID, scope, key, requestHash)
		if err != nil {
			return nil, PlaybackState{}, nil, err
		}
		if found {
			rollback = false
			return tx, current, &PlaybackResult{State: rec.state, Replayed: true}, nil
		}
	}

	if !playableStatus(Status(status)) {
		return nil, PlaybackState{}, nil, errPlaybackUnavailable
	}
	if over {
		// The permitted viewing window has ended but the session is still
		// active. Finish it with the existing active -> ended transition and
		// refuse the command.
		const endQ = `UPDATE viewing_sessions SET status = 'ended' WHERE id = $1`
		if _, err := tx.Exec(ctx, endQ, sessionID); err != nil {
			return nil, PlaybackState{}, nil, fmt.Errorf("end over-deadline session: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, PlaybackState{}, nil, fmt.Errorf("commit end over-deadline session: %w", err)
		}
		rollback = false
		return nil, PlaybackState{}, nil, errPlaybackUnavailable
	}

	// Hand ownership to the caller: do not roll back.
	rollback = false
	return tx, current, nil, nil
}

// guardRevision compares the caller's expected revision with the stored one and
// raises a conflict carrying the current state when they differ.
func guardRevision(current PlaybackState, expectedRevision int64) error {
	if current.Revision != expectedRevision {
		return &PlaybackConflictError{Current: current}
	}
	return nil
}

// updatePlayback writes the new state and returns it. updated_at is supplied by
// the caller as the server time anchor, so the anchor and any position the
// caller computed from it use one clock; revision is always the stored revision
// plus one.
func (s *store) updatePlayback(ctx context.Context, tx pgx.Tx, sessionID string, status PlaybackStatus, positionMS int64, now time.Time, revision int64) (PlaybackState, error) {
	const q = `
UPDATE viewing_playback_states
SET status = $2, position_ms = $3, updated_at = $4, revision = $5
WHERE session_id = $1
RETURNING ` + playbackColumns

	updated, err := scanPlayback(tx.QueryRow(ctx, q, sessionID, string(status), positionMS, now, revision))
	if err != nil {
		if isCheckViolation(err) {
			return PlaybackState{}, errPlaybackRevisionMismatch
		}
		return PlaybackState{}, fmt.Errorf("update playback state: %w", err)
	}
	return updated, nil
}

// publishPlayback appends a playback event to the outbox in the caller's
// transaction. The topic is the session channel the realtime module routes on.
func publishPlayback(ctx context.Context, tx pgx.Tx, eventType, sessionID, initiatorID string, state PlaybackState) error {
	payload, err := json.Marshal(playbackEventPayload{
		SessionID:   state.SessionID,
		Revision:    state.Revision,
		Status:      string(state.Status),
		PositionMS:  state.PositionMS,
		ServerTime:  state.UpdatedAt,
		InitiatedBy: initiatorID,
	})
	if err != nil {
		return fmt.Errorf("marshal playback event: %w", err)
	}
	if _, err := outbox.Append(ctx, tx, outbox.AppendParams{
		Topic:   "session:" + sessionID,
		Type:    eventType,
		Payload: payload,
	}); err != nil {
		return fmt.Errorf("publish playback event: %w", err)
	}
	return nil
}

// Play starts playback. The caller must pass the revision it expects. If the
// state is already playing, the call is an idempotent no-op: the time anchor and
// position are not reset, so a repeated Play never jumps the position forward.
//
// A non-empty key makes the command replayable: its result is recorded in the
// same transaction, and a later retry with the same key returns that result.
func (s *store) play(ctx context.Context, sessionID, accountID string, expectedRevision int64, key string, now time.Time) (PlaybackResult, error) {
	requestHash := playbackCommandRequestHash(sessionID, scopePlay, expectedRevision, nil)
	tx, current, replay, err := s.beginPlaybackCommand(ctx, sessionID, accountID, scopePlay, key, requestHash, now)
	if err != nil {
		return PlaybackResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if replay != nil {
		if err := tx.Commit(ctx); err != nil {
			return PlaybackResult{}, fmt.Errorf("commit playback play transaction: %w", err)
		}
		return *replay, nil
	}

	if err := guardRevision(current, expectedRevision); err != nil {
		return PlaybackResult{}, err
	}
	if current.Status == PlaybackPlaying {
		// Already playing: idempotent success, no anchor reset.
		return s.finishPlaybackCommand(ctx, tx, sessionID, scopePlay, key, requestHash, current)
	}

	updated, err := s.updatePlayback(ctx, tx, sessionID, PlaybackPlaying, current.PositionMS, now, current.Revision+1)
	if err != nil {
		return PlaybackResult{}, err
	}
	if err := publishPlayback(ctx, tx, eventPlaybackStarted, sessionID, accountID, updated); err != nil {
		return PlaybackResult{}, err
	}
	return s.finishPlaybackCommand(ctx, tx, sessionID, scopePlay, key, requestHash, updated)
}

// Pause stops playback and freezes the position. The position is computed from
// the server clock: the stored anchor position plus the elapsed time since the
// anchor, never negative. Pausing an already paused state is an idempotent no-op,
// so a repeated Pause never moves the frozen position.
//
// A non-empty key makes the command replayable, as for Play.
func (s *store) pause(ctx context.Context, sessionID, accountID string, expectedRevision int64, key string, now time.Time) (PlaybackResult, error) {
	requestHash := playbackCommandRequestHash(sessionID, scopePause, expectedRevision, nil)
	tx, current, replay, err := s.beginPlaybackCommand(ctx, sessionID, accountID, scopePause, key, requestHash, now)
	if err != nil {
		return PlaybackResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if replay != nil {
		if err := tx.Commit(ctx); err != nil {
			return PlaybackResult{}, fmt.Errorf("commit playback pause transaction: %w", err)
		}
		return *replay, nil
	}

	if err := guardRevision(current, expectedRevision); err != nil {
		return PlaybackResult{}, err
	}
	if current.Status == PlaybackPaused {
		// Already paused: idempotent success, position unchanged.
		return s.finishPlaybackCommand(ctx, tx, sessionID, scopePause, key, requestHash, current)
	}

	position := current.PositionMS + elapsedMS(current.UpdatedAt, now)
	if position < 0 {
		position = 0
	}
	updated, err := s.updatePlayback(ctx, tx, sessionID, PlaybackPaused, position, now, current.Revision+1)
	if err != nil {
		return PlaybackResult{}, err
	}
	if err := publishPlayback(ctx, tx, eventPlaybackPaused, sessionID, accountID, updated); err != nil {
		return PlaybackResult{}, err
	}
	return s.finishPlaybackCommand(ctx, tx, sessionID, scopePause, key, requestHash, updated)
}

// Seek moves playback to an absolute non-negative position. A seek while paused
// to the position already held is an idempotent no-op; otherwise the position is
// set and a new time anchor is written (playback continues from there if it was
// playing). The upper bound, when a duration is known, is validated by the
// caller before the store is reached.
//
// A non-empty key makes the command replayable, as for Play. The target
// position is part of the command identity, so reusing a key with a different
// position is a conflict.
func (s *store) seek(ctx context.Context, sessionID, accountID string, expectedRevision, positionMS int64, key string, now time.Time) (PlaybackResult, error) {
	requestHash := playbackCommandRequestHash(sessionID, scopeSeek, expectedRevision, &positionMS)
	tx, current, replay, err := s.beginPlaybackCommand(ctx, sessionID, accountID, scopeSeek, key, requestHash, now)
	if err != nil {
		return PlaybackResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if replay != nil {
		if err := tx.Commit(ctx); err != nil {
			return PlaybackResult{}, fmt.Errorf("commit playback seek transaction: %w", err)
		}
		return *replay, nil
	}

	if err := guardRevision(current, expectedRevision); err != nil {
		return PlaybackResult{}, err
	}
	if current.Status == PlaybackPaused && current.PositionMS == positionMS {
		// Already at the requested position while paused: idempotent success.
		return s.finishPlaybackCommand(ctx, tx, sessionID, scopeSeek, key, requestHash, current)
	}

	updated, err := s.updatePlayback(ctx, tx, sessionID, current.Status, positionMS, now, current.Revision+1)
	if err != nil {
		return PlaybackResult{}, err
	}
	if err := publishPlayback(ctx, tx, eventPlaybackSeeked, sessionID, accountID, updated); err != nil {
		return PlaybackResult{}, err
	}
	return s.finishPlaybackCommand(ctx, tx, sessionID, scopeSeek, key, requestHash, updated)
}

// playbackState reads a session's playback state without locking. It returns
// errPlaybackUnavailable when the session has no playback row (it never started)
// and errRowNotFound when the session does not exist.
func (s *store) playbackState(ctx context.Context, sessionID string) (PlaybackState, error) {
	const q = `SELECT ` + playbackColumns + ` FROM viewing_playback_states WHERE session_id = $1`
	state, err := scanPlayback(s.pool.QueryRow(ctx, q, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		// Distinguish "no playback yet" from "no session" so the caller can
		// report the right thing.
		if _, serr := s.getSession(ctx, sessionID); serr != nil {
			if isNotFound(serr) {
				return PlaybackState{}, errRowNotFound
			}
			return PlaybackState{}, serr
		}
		return PlaybackState{}, errPlaybackUnavailable
	}
	if err != nil {
		return PlaybackState{}, fmt.Errorf("get playback state: %w", err)
	}
	return state, nil
}

// elapsedMS returns the whole milliseconds elapsed from anchor to now, clamped
// at zero, so a clock that appears to move backwards cannot produce a negative
// elapsed time.
func elapsedMS(anchor, now time.Time) int64 {
	d := now.Sub(anchor)
	if d <= 0 {
		return 0
	}
	return d.Milliseconds()
}

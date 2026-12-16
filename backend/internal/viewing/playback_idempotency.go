package viewing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Playback idempotency scopes. A key is only meaningful within the command kind
// it was used for, so a play key never collides with a pause or seek key, and
// (with the session) it forms the full scope of a command.
const (
	scopePlay  = "play"
	scopePause = "pause"
	scopeSeek  = "seek"
)

// maxPlaybackIdempotencyKeyLength bounds playback idempotency keys; it matches
// the database CHECK constraint so validation and storage agree. The bound is
// the same as the other Vera modules use for caller-supplied idempotency keys.
const maxPlaybackIdempotencyKeyLength = 200

// validatePlaybackIdempotencyKey trims a caller-supplied key. An empty key
// means "ordinary command" (no idempotency record) and is returned as ""; a
// non-empty key must fit the length bound shared with the database.
func validatePlaybackIdempotencyKey(key string) (string, error) {
	trimmed := strings.TrimSpace(key)
	if len(trimmed) > maxPlaybackIdempotencyKeyLength {
		return "", ErrInvalidInput
	}
	return trimmed, nil
}

// playbackCommandRequest is the hashed identity of a playback command. Only the
// fields that distinguish one logical command from another are included, so an
// exact retry of the same command matches while reusing a key with different
// parameters does not. PositionMS is set only for a seek.
type playbackCommandRequest struct {
	SessionID        string
	Scope            string
	ExpectedRevision int64
	PositionMS       *int64
}

// playbackCommandRequestHash computes a stable hash of a command's identity. It
// is stored with an idempotency record so that reusing a key with different
// parameters can be detected as a conflict. The hash is over a canonical JSON
// encoding of the values, which is deterministic for the simple types used
// here.
func playbackCommandRequestHash(sessionID, scope string, expectedRevision int64, positionMS *int64) string {
	encoded, err := json.Marshal(playbackCommandRequest{
		SessionID:        sessionID,
		Scope:            scope,
		ExpectedRevision: expectedRevision,
		PositionMS:       positionMS,
	})
	if err != nil {
		// The values are simple scalars; marshalling cannot fail. If it ever
		// did, an unusable hash would be safer than a panic: it never equals a
		// real hash, so a conflict is still detected.
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// playbackIdempotencyRecord is a stored idempotency entry together with the
// full result the command produced.
type playbackIdempotencyRecord struct {
	requestHash string
	state       PlaybackState
}

// idempotencyColumns is the column list shared by the idempotency reads, kept
// in one place so scanning stays in sync.
const playbackIdempotencyColumns = `request_hash, result_status, result_position_ms,
    result_updated_at, result_revision, result_controller_id, result_created_at`

// scanPlaybackIdempotency reads one idempotency row in the order of
// playbackIdempotencyColumns. sessionID is the key column the row belongs to; it
// is stored back into the state so a replayed result carries the same session id
// a fresh result would.
func scanPlaybackIdempotency(row pgx.Row, sessionID string) (playbackIdempotencyRecord, error) {
	var (
		rec    playbackIdempotencyRecord
		status string
	)
	err := row.Scan(
		&rec.requestHash, &status, &rec.state.PositionMS,
		&rec.state.UpdatedAt, &rec.state.Revision, &rec.state.ControllerID, &rec.state.CreatedAt,
	)
	if err != nil {
		return playbackIdempotencyRecord{}, err
	}
	rec.state.SessionID = sessionID
	rec.state.Status = PlaybackStatus(status)
	return rec, nil
}

// resolvePlaybackIdempotencyTx checks a keyed command against the stored
// idempotency record inside the caller's transaction. When the (session, scope,
// key) already exists it either replays the captured result (the request
// matches) or reports errIdempotencyClash (a different request reused the key).
// found is false when the key is unused; an unkeyed command (key == "") is
// always resumed as a normal command.
func resolvePlaybackIdempotencyTx(ctx context.Context, tx pgx.Tx, sessionID, scope, key, requestHash string) (playbackIdempotencyRecord, bool, error) {
	if key == "" {
		return playbackIdempotencyRecord{}, false, nil
	}

	const q = `
SELECT ` + playbackIdempotencyColumns + `
FROM viewing_playback_idempotency
WHERE session_id = $1 AND scope = $2 AND key = $3`

	rec, err := scanPlaybackIdempotency(tx.QueryRow(ctx, q, sessionID, scope, key), sessionID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return playbackIdempotencyRecord{}, false, nil
		}
		return playbackIdempotencyRecord{}, false, fmt.Errorf("read playback idempotency: %w", err)
	}
	if rec.requestHash != requestHash {
		return playbackIdempotencyRecord{}, false, errIdempotencyClash
	}
	return rec, true, nil
}

// insertPlaybackIdempotency records a keyed command's result so a later retry
// can replay it. A duplicate (session, scope, key) raises a unique violation,
// which the caller resolves.
func insertPlaybackIdempotency(ctx context.Context, tx pgx.Tx, sessionID, scope, key, requestHash string, state PlaybackState) error {
	const q = `
INSERT INTO viewing_playback_idempotency (
    session_id, scope, key, request_hash,
    result_status, result_position_ms, result_updated_at,
    result_revision, result_controller_id, result_created_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`

	_, err := tx.Exec(ctx, q,
		sessionID, scope, key, requestHash,
		string(state.Status), state.PositionMS, state.UpdatedAt,
		state.Revision, state.ControllerID, state.CreatedAt,
	)
	return err
}

// readPlaybackIdempotency reads a record on its own, outside a transaction. It
// is used to resolve the rare race where two concurrent commands share a key
// and one loses the insert.
func (s *store) readPlaybackIdempotency(ctx context.Context, sessionID, scope, key string) (playbackIdempotencyRecord, bool, error) {
	const q = `
SELECT ` + playbackIdempotencyColumns + `
FROM viewing_playback_idempotency
WHERE session_id = $1 AND scope = $2 AND key = $3`

	rec, err := scanPlaybackIdempotency(s.pool.QueryRow(ctx, q, sessionID, scope, key), sessionID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return playbackIdempotencyRecord{}, false, nil
		}
		return playbackIdempotencyRecord{}, false, fmt.Errorf("read playback idempotency: %w", err)
	}
	return rec, true, nil
}

// resolvePlaybackReplay resolves a losing concurrent insert: it re-reads the
// existing record and either replays it or reports a conflict. It is called
// after the transaction that lost the insert has been rolled back.
func (s *store) resolvePlaybackReplay(ctx context.Context, sessionID, scope, key, requestHash string) (PlaybackResult, error) {
	rec, found, err := s.readPlaybackIdempotency(ctx, sessionID, scope, key)
	if err != nil {
		return PlaybackResult{}, err
	}
	if !found {
		return PlaybackResult{}, fmt.Errorf("playback idempotency record missing after conflict")
	}
	if rec.requestHash != requestHash {
		return PlaybackResult{}, errIdempotencyClash
	}
	return PlaybackResult{State: rec.state, Replayed: true}, nil
}

// finishPlaybackCommand records the command's result (when keyed) and commits,
// so a committed command and its replayable result can never be split. On a
// lost concurrent insert it resolves against the existing record instead.
func (s *store) finishPlaybackCommand(ctx context.Context, tx pgx.Tx, sessionID, scope, key, requestHash string, state PlaybackState) (PlaybackResult, error) {
	if key != "" {
		if err := insertPlaybackIdempotency(ctx, tx, sessionID, scope, key, requestHash, state); err != nil {
			if isUniqueViolation(err) {
				// A concurrent command with the same key won the race and
				// committed first. Discard our work and replay theirs.
				_ = tx.Rollback(ctx)
				return s.resolvePlaybackReplay(ctx, sessionID, scope, key, requestHash)
			}
			return PlaybackResult{}, fmt.Errorf("record playback idempotency: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return PlaybackResult{}, fmt.Errorf("commit playback command transaction: %w", err)
	}
	return PlaybackResult{State: state}, nil
}

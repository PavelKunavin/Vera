package viewing

import (
	"errors"
	"fmt"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
)

// PlaybackStatus is the playback state of an active viewing session. It is
// deliberately binary: a synchronised group watch only plays or pauses.
//
// The state is server-authoritative. It is stored in the viewing module's own
// table (viewing_playback_states), one row per session, and it is written only
// through the Service's command operations — never by a client directly and
// never by another module.
type PlaybackStatus string

const (
	// PlaybackPaused means playback is stopped at PositionMS. The position is
	// frozen; it does not advance with server time.
	PlaybackPaused PlaybackStatus = "paused"

	// PlaybackPlaying means playback is running. PositionMS is the position at
	// UpdatedAt; the position at any later server instant is
	// PositionMS + (instant - UpdatedAt), never negative.
	PlaybackPlaying PlaybackStatus = "playing"
)

// PlaybackState is the server-authoritative playback state of a viewing
// session. It belongs to exactly one session and exists only once the session
// has started; a session that never started has no playback state.
//
// The zero Revision is the state created when a session becomes active: paused
// at position zero, controlled by the organiser. Every accepted command
// increases Revision by exactly one, so Revision is a strict, gap-free version
// a client can use for optimistic concurrency and lost-update detection.
type PlaybackState struct {
	// SessionID is the session this state belongs to.
	SessionID string

	// Status is the playback status.
	Status PlaybackStatus

	// PositionMS is the playback position in milliseconds. When playing it is
	// the anchor position at UpdatedAt; when paused it is the frozen position.
	PositionMS int64

	// UpdatedAt is the server time anchor for PositionMS. It is assigned by the
	// database clock, never by a client.
	UpdatedAt time.Time

	// Revision is the monotonic version of this state.
	Revision int64

	// ControllerID is the account allowed to control this session's playback.
	// It is separate from the organiser and the payer. For this first version
	// it is the organiser (see the package documentation and the report for the
	// temporary rule); it is stored explicitly so the rule can change without a
	// schema change.
	ControllerID string

	// CreatedAt is when the playback state was created.
	CreatedAt time.Time
}

// PlaybackSnapshot is a playback state together with the server time at which
// it was read and the position expected at that instant. A client uses it to
// resume synchronisation after connecting or reconnecting: the expected
// position is derived with the server clock, so it never relies on the device
// clock as absolute truth.
type PlaybackSnapshot struct {
	State PlaybackState

	// ServerTime is the authoritative server time of the snapshot.
	ServerTime time.Time

	// ExpectedPositionMS is the position the state implies at ServerTime:
	// PositionMS + (ServerTime - UpdatedAt) when playing, PositionMS when
	// paused, never negative.
	ExpectedPositionMS int64
}

// PlaybackResult is the outcome of a playback command. State is the state the
// command produced — for a replayed command it is the exact result the original
// command returned, captured at command time, not the possibly-later current
// state. Replayed is true when the command matched an existing idempotency
// record and returned that original result instead of running again.
type PlaybackResult struct {
	State    PlaybackState
	Replayed bool
}

// Playback sentinel errors returned by the Service. HTTP handlers map them to
// stable status codes.
var (
	// ErrPlaybackUnavailable is returned when a session has no playback state
	// to act on: it has not started, has finished, was cancelled, expired, or
	// the request would change playback outside the session's permitted window.
	ErrPlaybackUnavailable = errors.New("viewing: playback is not available for this session")

	// ErrPlaybackConflict is returned when a client's expected revision does
	// not match the stored one, so a stale or replayed command is refused
	// rather than applied. The current state accompanies the error, so the
	// client can resynchronise instead of guessing.
	ErrPlaybackConflict = errors.New("viewing: playback revision conflict")

	// ErrPlaybackPositionInvalid is returned when a seek targets a negative
	// position or a position beyond the content's known duration.
	ErrPlaybackPositionInvalid = errors.New("viewing: playback position is invalid")

	// ErrIdempotencyConflict is returned when a playback command reuses an
	// idempotency key with different parameters than the original command. The
	// key already identifies a completed command, so the new parameters are
	// refused rather than silently applied.
	ErrIdempotencyConflict = errors.New("viewing: idempotency key reused with different parameters")
)

// Internal errors used to translate storage results. They are wrapped, never
// returned to callers and never leak through the public API.
var (
	// errPlaybackRevisionMismatch is raised by the store when the locked
	// playback row's revision differs from the one the command expected.
	errPlaybackRevisionMismatch = errors.New("viewing: playback revision mismatch")

	// errPlaybackUnavailable is raised by the store when the session is not in
	// a state that accepts playback commands.
	errPlaybackUnavailable = errors.New("viewing: playback unavailable")

	// errPlaybackForbidden is raised when the caller is not an active
	// participant of the session or is not its controller.
	errPlaybackForbidden = errors.New("viewing: not permitted to control playback")

	// errIdempotencyClash is raised when a command's idempotency key already
	// exists for a different request (different parameters). It is translated
	// to the public ErrIdempotencyConflict.
	errIdempotencyClash = errors.New("viewing: idempotency key reused with different parameters")
)

// PlaybackConflictError is returned when a playback command's expected revision
// does not match the stored one. It carries the current state, so the client can
// resynchronise from the server's truth instead of retrying blindly. It unwraps
// to ErrPlaybackConflict.
type PlaybackConflictError struct {
	// Current is the state the client must resynchronise from.
	Current PlaybackState
}

func (e *PlaybackConflictError) Error() string {
	return fmt.Sprintf("viewing: playback revision conflict (current revision %d)", e.Current.Revision)
}

// Unwrap reports ErrPlaybackConflict, so callers can test with errors.Is.
func (e *PlaybackConflictError) Unwrap() error { return ErrPlaybackConflict }

// playableStatus reports whether a session in this status accepts playback
// commands. Only an active session does.
func playableStatus(s Status) bool {
	return s == StatusActive
}

// playableDurationMS converts an optional episode duration in seconds to
// milliseconds. It reports whether a duration is known.
func playableDurationMS(durationSeconds *int) (int64, bool) {
	if durationSeconds == nil || *durationSeconds <= 0 {
		return 0, false
	}
	return int64(*durationSeconds) * 1000, true
}

// selectionDurationKnown reports whether a content selection resolves to a
// single, known, positive playable duration, and is the check applied when a
// viewing session is created. A movie's duration is its own (in milliseconds);
// an episode's is the selected episode's. A series session with no episode
// selects no single playable item and therefore has none.
func selectionDurationKnown(content catalog.Content, episodeID string, episodeDurationSeconds *int) bool {
	if episodeID != "" {
		_, known := playableDurationMS(episodeDurationSeconds)
		return known
	}
	_, known := content.PlayableDurationMS()
	return known
}

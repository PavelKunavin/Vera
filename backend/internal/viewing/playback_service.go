package viewing

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// PlaybackSnapshot returns the session's current playback state together with
// the authoritative server time and the position implied at that time. It is the
// source of truth a client fetches on connect or reconnect, instead of relying
// on WebSocket events alone.
//
// The caller must be able to see the session (the same rule as GetSession:
// organiser or member of the room). A caller without access receives
// ErrNotFound, so existence is not disclosed. A session with no playback state
// (it has not started) yields ErrPlaybackUnavailable.
func (s *Service) PlaybackSnapshot(ctx context.Context, accountID, sessionID string) (PlaybackSnapshot, error) {
	if !isUUID(sessionID) {
		return PlaybackSnapshot{}, ErrNotFound
	}
	session, err := s.store.getSession(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return PlaybackSnapshot{}, ErrNotFound
		}
		return PlaybackSnapshot{}, err
	}
	if err := s.requireAccess(ctx, accountID, session); err != nil {
		return PlaybackSnapshot{}, err
	}

	// Lazy enforcement: an active session past its watch deadline must not be
	// reported as still running.
	if session.Status == StatusActive && s.overDeadline(session, s.now()) {
		if finished, ferr := s.finishOverdue(ctx, sessionID); ferr == nil {
			session = finished
		} else if !errors.Is(ferr, errInvalidTransition) && !isNotFound(ferr) {
			return PlaybackSnapshot{}, ferr
		}
	}

	// Playback is a property of a running session. A finished, cancelled or
	// otherwise non-active session has no authoritative playback state to
	// synchronise to, even though its last stored row survives; a client must
	// not resume from it.
	if session.Status != StatusActive {
		return PlaybackSnapshot{}, ErrPlaybackUnavailable
	}

	state, err := s.store.playbackState(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return PlaybackSnapshot{}, ErrNotFound
		}
		if errors.Is(err, errPlaybackUnavailable) {
			return PlaybackSnapshot{}, ErrPlaybackUnavailable
		}
		return PlaybackSnapshot{}, err
	}

	serverTime := s.now()
	return PlaybackSnapshot{
		State:              state,
		ServerTime:         serverTime,
		ExpectedPositionMS: expectedPositionMS(state, serverTime),
	}, nil
}

// Play starts playback. The caller must be an active participant and the
// session's controller, and must pass the revision it believes is current. A
// mismatch is ErrPlaybackConflict (with the current state attached); a session
// that is not active, has finished, or whose viewing window has ended is
// ErrPlaybackUnavailable. Playing an already-playing session is an idempotent
// no-op: the time anchor is not reset, so the position never jumps.
//
// A non-empty idempotency key makes the command replayable: a later retry with
// the same key returns the original result (Replayed true) even if the revision
// has since changed, and reusing the key with different parameters is
// ErrIdempotencyConflict. An empty key is an ordinary command governed by
// expectedRevision alone.
func (s *Service) Play(ctx context.Context, accountID, sessionID string, expectedRevision int64, idempotencyKey string) (PlaybackResult, error) {
	key, err := validatePlaybackIdempotencyKey(idempotencyKey)
	if err != nil {
		return PlaybackResult{}, err
	}
	return s.playbackCommand(ctx, accountID, sessionID, func() (PlaybackResult, error) {
		return s.store.play(ctx, sessionID, accountID, expectedRevision, key, s.now())
	})
}

// Pause stops playback. Its authorisation, conflict and idempotency rules match
// Play. The frozen position is computed from the server clock, and pausing an
// already paused session is an idempotent no-op.
func (s *Service) Pause(ctx context.Context, accountID, sessionID string, expectedRevision int64, idempotencyKey string) (PlaybackResult, error) {
	key, err := validatePlaybackIdempotencyKey(idempotencyKey)
	if err != nil {
		return PlaybackResult{}, err
	}
	return s.playbackCommand(ctx, accountID, sessionID, func() (PlaybackResult, error) {
		return s.store.pause(ctx, sessionID, accountID, expectedRevision, key, s.now())
	})
}

// Seek moves playback to an absolute non-negative position. Its authorisation,
// conflict and idempotency rules match Play. A position beyond the content's
// known duration is refused with ErrPlaybackPositionInvalid; the client never
// supplies a server time. The duration comes from the catalog through the
// module's public interface, so the bound is always over the content the module
// already resolves and viewing stores no duplicate.
func (s *Service) Seek(ctx context.Context, accountID, sessionID string, expectedRevision, positionMS int64, idempotencyKey string) (PlaybackResult, error) {
	if positionMS < 0 {
		return PlaybackResult{}, ErrPlaybackPositionInvalid
	}
	key, err := validatePlaybackIdempotencyKey(idempotencyKey)
	if err != nil {
		return PlaybackResult{}, err
	}
	return s.playbackCommand(ctx, accountID, sessionID, func() (PlaybackResult, error) {
		if err := s.validatePosition(ctx, sessionID, positionMS); err != nil {
			return PlaybackResult{}, err
		}
		return s.store.seek(ctx, sessionID, accountID, expectedRevision, positionMS, key, s.now())
	})
}

// playbackCommand runs a playback operation with the shared validation and error
// translation: the session id must be a well-formed uuid, the session must exist
// and be visible to the caller (so a caller who may not even see the session
// learns nothing), and the store's internal outcomes are mapped to the module's
// sentinel errors.
//
// Note the split of responsibility: visibility is checked here (as for any read),
// while the stricter "active participant and controller" right is enforced inside
// the store's locked transaction, so it cannot be raced by a concurrent leave.
func (s *Service) playbackCommand(ctx context.Context, accountID, sessionID string, op func() (PlaybackResult, error)) (PlaybackResult, error) {
	if !isUUID(sessionID) {
		return PlaybackResult{}, ErrNotFound
	}
	session, err := s.store.getSession(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return PlaybackResult{}, ErrNotFound
		}
		return PlaybackResult{}, err
	}
	if err := s.requireAccess(ctx, accountID, session); err != nil {
		return PlaybackResult{}, err
	}

	result, err := op()
	if err == nil {
		return result, nil
	}

	var conflict *PlaybackConflictError
	if errors.As(err, &conflict) {
		return PlaybackResult{}, conflict
	}
	if errors.Is(err, ErrPlaybackConflict) {
		return PlaybackResult{}, err
	}
	if errors.Is(err, ErrIdempotencyConflict) {
		return PlaybackResult{}, err
	}
	if errors.Is(err, errIdempotencyClash) {
		return PlaybackResult{}, ErrIdempotencyConflict
	}
	if errors.Is(err, errPlaybackForbidden) {
		return PlaybackResult{}, ErrForbidden
	}
	if errors.Is(err, errPlaybackUnavailable) {
		return PlaybackResult{}, ErrPlaybackUnavailable
	}
	if isNotFound(err) {
		return PlaybackResult{}, ErrNotFound
	}
	return PlaybackResult{}, err
}

// validatePosition refuses a seek beyond the content's duration. The bound is
// resolved through the catalog's public interface, so the catalog stays the
// single source of truth for content metadata and viewing stores no duplicate.
//
// Which duration applies depends on the session's content selection, and only
// the matching kind is ever used:
//
//   - an episode session is bounded by the duration of the episode it selects
//     (never by the whole series, which has no single duration);
//   - a movie session is bounded by the duration of the movie itself.
//
// A session is only admitted to viewing when its content resolves to a known,
// positive duration (see CreateSession), so a duration is expected here. If it
// cannot be resolved at seek time the seek is refused rather than left
// unbounded: an unknown duration must never silently bypass the check. The
// client never supplies a server time and the bound is on the media position,
// not the session's wall-clock window.
func (s *Service) validatePosition(ctx context.Context, sessionID string, positionMS int64) error {
	session, err := s.store.getSession(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return ErrNotFound
		}
		return err
	}

	limit, known, err := s.contentDurationMS(ctx, session)
	if err != nil {
		return err
	}
	if !known {
		// Such content is not admitted to viewing, so this is a defensive
		// refusal: never let an unknown duration become an unbounded seek.
		return ErrPlaybackPositionInvalid
	}
	if positionMS > limit {
		return ErrPlaybackPositionInvalid
	}
	return nil
}

// contentDurationMS resolves the playable duration of the content a session
// selects, in milliseconds, and whether it is known. It reads only through the
// catalog's public interface:
//
//   - an episode session takes the selected episode's duration;
//   - a movie session takes the movie's own duration.
//
// A series session without an episode selects no single playable item and
// therefore has no duration (a series is watched episode by episode); such a
// selection is not admitted to viewing. A missing duration (for example an
// episode with no duration_seconds, or a movie whose duration_ms is still
// NULL) is reported as unknown: the module never invents a duration and never
// borrows another kind's.
func (s *Service) contentDurationMS(ctx context.Context, session Session) (int64, bool, error) {
	if session.EpisodeID != nil {
		episodeCtx, err := s.catalog.GetEpisode(ctx, *session.EpisodeID)
		if err != nil {
			// The episode exists because the session references it; a
			// transient read failure must not silently drop the bound. Surface
			// it rather than allow an unbounded seek.
			return 0, false, fmt.Errorf("get episode for position bound: %w", err)
		}
		durationMS, known := playableDurationMS(episodeCtx.Episode.DurationSeconds)
		return durationMS, known, nil
	}

	content, err := s.catalog.GetContent(ctx, session.ContentID)
	if err != nil {
		return 0, false, fmt.Errorf("get content for position bound: %w", err)
	}
	limit, known := content.PlayableDurationMS()
	return limit, known, nil
}

// now returns the current server time from the configured clock.
func (s *Service) now() time.Time {
	return s.clock().UTC()
}

// expectedPositionMS computes the position a playback state implies at instant
// at: the anchor position advanced by the elapsed time when playing, the frozen
// position when paused, and never negative.
func expectedPositionMS(state PlaybackState, at time.Time) int64 {
	position := state.PositionMS
	if state.Status == PlaybackPlaying {
		position += elapsedMS(state.UpdatedAt, at)
	}
	if position < 0 {
		return 0
	}
	return position
}

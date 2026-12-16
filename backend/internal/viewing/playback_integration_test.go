package viewing_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// clock is a manually advanced server clock for playback tests. It lets the
// tests move server time deterministically without any real sleep.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

// newClock returns a manually advanced server clock for playback tests. It lets
// the tests move server time deterministically without any real sleep.
//
// The base is the real current time, not an arbitrary constant: a session's
// watch_deadline is stamped by the database clock when it becomes active, so a
// controlled clock that starts at real "now" stays consistent with the deadline
// and can be advanced past it deterministically.
func newClock() *clock {
	return &clock{now: time.Now().UTC()}
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// activeSession builds an active session ready for playback, using a controlled
// clock, and returns the environment, clock and session details.
func activePlaybackSession(t *testing.T) (testEnv, *clock, viewing.SessionDetails, string) {
	t.Helper()
	clk := newClock()
	env := newTestEnvConfig(t, viewing.Config{Clock: clk.Now})

	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)
	advanceToReady(t, env, organizer, details.ID)

	started, err := env.viewing.Start(context.Background(), organizer, details.ID)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if started.Status != viewing.StatusActive {
		t.Fatalf("status = %q, want active", started.Status)
	}
	return env, clk, viewing.SessionDetails{Session: started, Participants: details.Participants}, organizer
}

// --- Playback: initial snapshot --------------------------------------------------

func TestPlaybackSnapshotInitialPaused(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)

	snapshot, err := env.viewing.PlaybackSnapshot(context.Background(), organizer, details.ID)
	if err != nil {
		t.Fatalf("PlaybackSnapshot: %v", err)
	}
	if snapshot.State.Status != viewing.PlaybackPaused {
		t.Errorf("status = %q, want paused", snapshot.State.Status)
	}
	if snapshot.State.PositionMS != 0 || snapshot.State.Revision != 0 {
		t.Errorf("position/revision = %d/%d, want 0/0", snapshot.State.PositionMS, snapshot.State.Revision)
	}
	if snapshot.State.ControllerID != organizer {
		t.Errorf("controller = %q, want organiser %q", snapshot.State.ControllerID, organizer)
	}
	if snapshot.ExpectedPositionMS != 0 {
		t.Errorf("expected position = %d, want 0 while paused", snapshot.ExpectedPositionMS)
	}
}

// A session that never started has no playback state.
func TestPlaybackUnavailableBeforeStart(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)
	details := createSession(t, env, organizer, roomID, contentID)

	_, err := env.viewing.PlaybackSnapshot(context.Background(), organizer, details.ID)
	if !errors.Is(err, viewing.ErrPlaybackUnavailable) {
		t.Fatalf("error = %v, want ErrPlaybackUnavailable", err)
	}
}

// --- Playback: play / pause ------------------------------------------------------

func TestPlayThenPauseFreezesPosition(t *testing.T) {
	env, clk, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	played, err := env.viewing.Play(ctx, organizer, details.ID, 0, "")
	if err != nil {
		t.Fatalf("Play: %v", err)
	}
	if played.State.Status != viewing.PlaybackPlaying || played.State.Revision != 1 {
		t.Fatalf("played = %+v, want playing revision 1", played.State)
	}

	clk.Advance(5 * time.Second)
	paused, err := env.viewing.Pause(ctx, organizer, details.ID, 1, "")
	if err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if paused.State.Status != viewing.PlaybackPaused || paused.State.PositionMS != 5000 {
		t.Errorf("paused = %+v, want paused at 5000ms", paused.State)
	}
	if paused.State.Revision != 2 {
		t.Errorf("revision = %d, want 2", paused.State.Revision)
	}

	// Time keeps passing, but a paused session's stored position is frozen.
	clk.Advance(10 * time.Second)
	state, err := env.viewing.PlaybackSnapshot(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("PlaybackSnapshot: %v", err)
	}
	if state.State.PositionMS != 5000 || state.ExpectedPositionMS != 5000 {
		t.Errorf("position = %d, expected = %d, want both 5000", state.State.PositionMS, state.ExpectedPositionMS)
	}
}

// A repeated Play does not reset the time anchor or jump the position.
func TestRepeatedPlayDoesNotResetAnchor(t *testing.T) {
	env, clk, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); err != nil {
		t.Fatalf("Play: %v", err)
	}
	clk.Advance(3 * time.Second)

	// The client still believes revision 0 (e.g. it missed the ack). A repeated
	// Play with the stale revision must be a conflict, not a reset.
	_, err := env.viewing.Play(ctx, organizer, details.ID, 0, "")
	if !errors.Is(err, viewing.ErrPlaybackConflict) {
		t.Fatalf("repeated Play error = %v, want ErrPlaybackConflict", err)
	}

	// With the correct revision it is idempotent: still playing, same position,
	// no new revision and no anchor reset.
	again, err := env.viewing.Play(ctx, organizer, details.ID, 1, "")
	if err != nil {
		t.Fatalf("idempotent Play: %v", err)
	}
	if again.State.Status != viewing.PlaybackPlaying || again.State.Revision != 1 {
		t.Errorf("again = %+v, want playing revision 1 (unchanged)", again.State)
	}
	// The anchor must still be the original Play instant, roughly 3s before
	// "now": if the repeated Play had reset it, the anchor would be ~now. A
	// small tolerance absorbs the microsecond rounding PostgreSQL applies to
	// the nanosecond-resolution time the service passes.
	if again.State.PositionMS != 0 {
		t.Errorf("position = %d, want 0 (anchor not reset)", again.State.PositionMS)
	}
	if d := clk.Now().Sub(again.State.UpdatedAt); d < 2500*time.Millisecond || d > 3500*time.Millisecond {
		t.Errorf("anchor moved: updatedAt=%v is %v before now, want ~3s", again.State.UpdatedAt, d)
	}

	// The expected position advanced by the real elapsed server time, so the
	// anchor really was not reset.
	snapshot, err := env.viewing.PlaybackSnapshot(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("PlaybackSnapshot: %v", err)
	}
	if snapshot.ExpectedPositionMS != 3000 {
		t.Errorf("expected position = %d, want 3000", snapshot.ExpectedPositionMS)
	}
}

// A repeated Pause does not change the frozen position.
func TestRepeatedPauseKeepsPosition(t *testing.T) {
	env, clk, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); err != nil {
		t.Fatalf("Play: %v", err)
	}
	clk.Advance(2 * time.Second)
	paused, err := env.viewing.Pause(ctx, organizer, details.ID, 1, "")
	if err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if paused.State.PositionMS != 2000 {
		t.Fatalf("paused position = %d, want 2000", paused.State.PositionMS)
	}

	clk.Advance(4 * time.Second)
	again, err := env.viewing.Pause(ctx, organizer, details.ID, 2, "")
	if err != nil {
		t.Fatalf("repeated Pause: %v", err)
	}
	if again.State.PositionMS != 2000 || again.State.Revision != 2 {
		t.Errorf("again = %+v, want unchanged position 2000 revision 2", again.State)
	}
}

// --- Playback: seek --------------------------------------------------------------

func TestSeekWhilePaused(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	seeked, err := env.viewing.Seek(ctx, organizer, details.ID, 0, 90000, "")
	if err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if seeked.State.Status != viewing.PlaybackPaused || seeked.State.PositionMS != 90000 {
		t.Errorf("seeked = %+v, want paused at 90000", seeked.State)
	}
	if seeked.State.Revision != 1 {
		t.Errorf("revision = %d, want 1", seeked.State.Revision)
	}
}

func TestSeekNegativeRejected(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)

	_, err := env.viewing.Seek(context.Background(), organizer, details.ID, 0, -1, "")
	if !errors.Is(err, viewing.ErrPlaybackPositionInvalid) {
		t.Fatalf("error = %v, want ErrPlaybackPositionInvalid", err)
	}
}

// A seek beyond a known episode duration is refused; the exact boundary is
// accepted.
func TestSeekBeyondDurationRejected(t *testing.T) {
	clk := newClock()
	env := newTestEnvConfig(t, viewing.Config{Clock: clk.Now})
	ctx := context.Background()

	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	seriesID := newContent(t, env, "series", "Series")
	seasonID := newSeason(t, env, seriesID, 1)
	episodeID := newEpisode(t, env, seasonID, 1) // 3000 seconds
	activeLicense(t, env, seriesID, 4)

	details, err := env.viewing.CreateSession(ctx, organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: seriesID, EpisodeID: episodeID, Territory: "US",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	advanceToReady(t, env, organizer, details.ID)
	if _, err := env.viewing.Start(ctx, organizer, details.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// 3000s = 3_000_000 ms. One millisecond past it is refused...
	if _, err := env.viewing.Seek(ctx, organizer, details.ID, 0, 3_000_001, ""); !errors.Is(err, viewing.ErrPlaybackPositionInvalid) {
		t.Fatalf("over-duration seek error = %v, want ErrPlaybackPositionInvalid", err)
	}
	// ...the exact boundary is accepted (the rejected seek wrote no revision)...
	if _, err := env.viewing.Seek(ctx, organizer, details.ID, 0, 3_000_000, ""); err != nil {
		t.Fatalf("seek to the exact duration boundary: %v", err)
	}
	// ...and one within it is fine.
	if _, err := env.viewing.Seek(ctx, organizer, details.ID, 1, 2_999_000, ""); err != nil {
		t.Fatalf("within-duration seek: %v", err)
	}
}

// An episode session cannot even be created when the selected episode has no
// known duration: content whose playable duration is unknown is not admitted to
// viewing, so a seek can never be left unbounded.
func TestCreateSessionEpisodeWithoutDurationDenied(t *testing.T) {
	clk := newClock()
	env := newTestEnvConfig(t, viewing.Config{Clock: clk.Now})
	ctx := context.Background()

	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	seriesID := newContent(t, env, "series", "Series")
	seasonID := newSeason(t, env, seriesID, 1)
	var episodeID string
	if err := env.db.Pool.QueryRow(ctx,
		`INSERT INTO catalog_episodes (season_id, episode_number, title, duration_seconds)
		 VALUES ($1, 1, 'No duration', NULL) RETURNING id`, seasonID).Scan(&episodeID); err != nil {
		t.Fatalf("insert episode: %v", err)
	}
	activeLicense(t, env, seriesID, 4)

	_, err := env.viewing.CreateSession(ctx, organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: seriesID, EpisodeID: episodeID, Territory: "US",
	})
	if !errors.Is(err, viewing.ErrContentUnavailable) {
		t.Fatalf("error = %v, want ErrContentUnavailable for unknown episode duration", err)
	}
}

// A movie whose catalog duration is not known is not admitted to viewing: a
// session cannot be created for it.
func TestCreateSessionMovieWithoutDurationDenied(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	movieID := newContentNoDuration(t, env, "No duration film")
	activeLicense(t, env, movieID, 4)

	_, err := env.viewing.CreateSession(ctx, organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: movieID, Territory: "US",
	})
	if !errors.Is(err, viewing.ErrContentUnavailable) {
		t.Fatalf("error = %v, want ErrContentUnavailable for unknown movie duration", err)
	}
}

// A whole-series session (no episode) selects no single playable item and has no
// duration, so it is not admitted to viewing.
func TestCreateSessionWholeSeriesDenied(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	seriesID := newContent(t, env, "series", "Series")
	_ = newSeason(t, env, seriesID, 1)
	activeLicense(t, env, seriesID, 4)

	_, err := env.viewing.CreateSession(ctx, organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: seriesID, Territory: "US",
	})
	if !errors.Is(err, viewing.ErrContentUnavailable) {
		t.Fatalf("error = %v, want ErrContentUnavailable for a whole-series session", err)
	}
}

// A movie session is bounded by the movie's own catalog duration: a seek at the
// exact boundary is accepted, one past it is refused, and a seek back to the
// start is accepted.
func TestSeekMovieDurationBound(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	// activePlaybackSession builds a movie with defaultMovieDurationMS. Seeking
	// exactly on the boundary is allowed.
	if _, err := env.viewing.Seek(ctx, organizer, details.ID, 0, defaultMovieDurationMS, ""); err != nil {
		t.Fatalf("seek to the exact boundary: %v", err)
	}
	// One millisecond past it is refused. The rejected seek writes no revision,
	// so the next seek still expects revision 1.
	if _, err := env.viewing.Seek(ctx, organizer, details.ID, 1, defaultMovieDurationMS+1, ""); !errors.Is(err, viewing.ErrPlaybackPositionInvalid) {
		t.Fatalf("seek past the movie boundary error = %v, want ErrPlaybackPositionInvalid", err)
	}
	// A seek back to the start is allowed.
	if _, err := env.viewing.Seek(ctx, organizer, details.ID, 1, 0, ""); err != nil {
		t.Fatalf("seek back to start: %v", err)
	}
}

// Changing a movie's catalog duration is a metadata edit and must not touch the
// stored playback state: position_ms and revision stay as they were. Viewing
// re-checks the bound against the current duration on the next seek, so a stored
// position that the new duration no longer covers is neither reset nor
// rewritten, but a new out-of-range seek is refused.
func TestDurationChangeDoesNotResetPlaybackState(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	// Seek within the original duration; this sets position and revision.
	inRange := defaultMovieDurationMS - 1000
	seeked, err := env.viewing.Seek(ctx, organizer, details.ID, 0, inRange, "")
	if err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if seeked.State.PositionMS != inRange || seeked.State.Revision != 1 {
		t.Fatalf("seeked = %+v, want position %d revision 1", seeked.State, inRange)
	}

	// Shrink the movie's duration below the stored position.
	if _, err := env.db.Pool.Exec(ctx,
		`UPDATE catalog_contents SET duration_ms = 1000
		 WHERE id = (SELECT content_id FROM viewing_sessions WHERE id = $1)`, details.ID); err != nil {
		t.Fatalf("shrink duration: %v", err)
	}

	// The stored playback state is untouched: same position, same revision.
	snapshot, err := env.viewing.PlaybackSnapshot(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("PlaybackSnapshot: %v", err)
	}
	if snapshot.State.PositionMS != inRange || snapshot.State.Revision != 1 {
		t.Errorf("state after duration change = %+v, want unchanged (position %d, revision 1)", snapshot.State, inRange)
	}

	// A new seek is validated against the current duration: a position beyond it
	// is refused...
	if _, err := env.viewing.Seek(ctx, organizer, details.ID, 1, 2000, ""); !errors.Is(err, viewing.ErrPlaybackPositionInvalid) {
		t.Fatalf("seek beyond new duration error = %v, want ErrPlaybackPositionInvalid", err)
	}
	// ...and one within it is accepted at revision 1 (the refused seek wrote
	// nothing).
	seeked, err = env.viewing.Seek(ctx, organizer, details.ID, 1, 1000, "")
	if err != nil {
		t.Fatalf("seek within new duration: %v", err)
	}
	if seeked.State.Revision != 2 || seeked.State.PositionMS != 1000 {
		t.Errorf("seeked = %+v, want revision 2 position 1000", seeked.State)
	}
}

// A seek while playing keeps playing and re-anchors the position.
func TestSeekWhilePlayingKeepsPlaying(t *testing.T) {
	env, clk, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); err != nil {
		t.Fatalf("Play: %v", err)
	}
	clk.Advance(1 * time.Second)
	seeked, err := env.viewing.Seek(ctx, organizer, details.ID, 1, 30000, "")
	if err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if seeked.State.Status != viewing.PlaybackPlaying || seeked.State.PositionMS != 30000 {
		t.Errorf("seeked = %+v, want playing at 30000", seeked.State)
	}
	// The anchor is now the seek instant, so the position advances from 30000.
	clk.Advance(2 * time.Second)
	snapshot, err := env.viewing.PlaybackSnapshot(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("PlaybackSnapshot: %v", err)
	}
	if snapshot.ExpectedPositionMS != 32000 {
		t.Errorf("expected = %d, want 32000", snapshot.ExpectedPositionMS)
	}
}

// --- Playback: revision conflict -------------------------------------------------

func TestStaleRevisionConflictCarriesCurrent(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); err != nil {
		t.Fatalf("Play: %v", err)
	}

	_, err := env.viewing.Seek(ctx, organizer, details.ID, 0, 1000, "")
	if !errors.Is(err, viewing.ErrPlaybackConflict) {
		t.Fatalf("error = %v, want ErrPlaybackConflict", err)
	}
	var conflict *viewing.PlaybackConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("error is not *PlaybackConflictError: %T", err)
	}
	if conflict.Current.Revision != 1 || conflict.Current.Status != viewing.PlaybackPlaying {
		t.Errorf("current = %+v, want playing revision 1", conflict.Current)
	}
}

// --- Playback: idempotency key ---------------------------------------------------

// A retry of a successful Play with the same key returns the original result,
// even after another command advanced the revision in between.
func TestPlayIdempotentReplayAfterRevisionAdvanced(t *testing.T) {
	env, clk, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	first, err := env.viewing.Play(ctx, organizer, details.ID, 0, "play-key")
	if err != nil {
		t.Fatalf("first Play: %v", err)
	}
	if first.Replayed {
		t.Fatalf("first Play marked replayed; want a fresh command")
	}

	// Another command advances the revision past the one the Play recorded.
	clk.Advance(time.Second)
	if _, err := env.viewing.Seek(ctx, organizer, details.ID, first.State.Revision, 12000, ""); err != nil {
		t.Fatalf("Seek: %v", err)
	}

	// The retry with the same key and parameters returns the ORIGINAL result,
	// not the current state and not a conflict, and writes no new event.
	var before int
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&before); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	replay, err := env.viewing.Play(ctx, organizer, details.ID, 0, "play-key")
	if err != nil {
		t.Fatalf("replayed Play: %v", err)
	}
	if !replay.Replayed {
		t.Errorf("replayed Play not marked replayed")
	}
	if replay.State.Revision != first.State.Revision || replay.State.Status != first.State.Status {
		t.Errorf("replay state = %+v, want original %+v", replay.State, first.State)
	}

	var after int
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&after); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if after != before {
		t.Errorf("outbox count = %d, want unchanged %d after a replay", after, before)
	}
}

// Reusing a key with different parameters is a conflict.
func TestPlayIdempotencyKeyConflict(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, "k"); err != nil {
		t.Fatalf("Play: %v", err)
	}
	// Same key, different expected revision: a conflict, not a replay.
	_, err := env.viewing.Play(ctx, organizer, details.ID, 99, "k")
	if !errors.Is(err, viewing.ErrIdempotencyConflict) {
		t.Fatalf("reused key error = %v, want ErrIdempotencyConflict", err)
	}
}

// A seek key is bound to its target position: the same key with a different
// position is a conflict.
func TestSeekIdempotencyKeyBoundToPosition(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	first, err := env.viewing.Seek(ctx, organizer, details.ID, 0, 5000, "seek-key")
	if err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if first.Replayed {
		t.Fatalf("first Seek marked replayed")
	}

	// Same key, same parameters: replay.
	replay, err := env.viewing.Seek(ctx, organizer, details.ID, 0, 5000, "seek-key")
	if err != nil {
		t.Fatalf("replayed Seek: %v", err)
	}
	if !replay.Replayed {
		t.Errorf("replayed Seek not marked replayed")
	}

	// Same key, different position: conflict.
	if _, err := env.viewing.Seek(ctx, organizer, details.ID, 0, 6000, "seek-key"); !errors.Is(err, viewing.ErrIdempotencyConflict) {
		t.Fatalf("different position error = %v, want ErrIdempotencyConflict", err)
	}
}

// The same key used in two different sessions does not conflict: the key is
// scoped to its session (and command kind).
func TestIdempotencyKeyScopedToSession(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	// A second active session in another room, by the same organiser.
	roomID := newRoom(t, env, organizer, "Second room")
	contentID := newContent(t, env, "movie", "Second film")
	activeLicense(t, env, contentID, 4)
	second := createSession(t, env, organizer, roomID, contentID)
	advanceToReady(t, env, organizer, second.ID)
	if _, err := env.viewing.Start(ctx, organizer, second.ID); err != nil {
		t.Fatalf("Start second: %v", err)
	}

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, "shared-key"); err != nil {
		t.Fatalf("Play first: %v", err)
	}
	// The same key in the other session must be accepted, not a conflict.
	if _, err := env.viewing.Play(ctx, organizer, second.ID, 0, "shared-key"); err != nil {
		t.Fatalf("Play second with same key: %v", err)
	}
}

// Concurrent retries of the same keyed command collapse to one accepted command
// and one event; the losers replay the winner's result.
func TestConcurrentIdempotentPlayOneResult(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		replayed int
		fresh    int
	)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := env.viewing.Play(ctx, organizer, details.ID, 0, "race-key")
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Errorf("concurrent Play: %v", err)
				return
			}
			if res.Replayed {
				replayed++
			} else {
				fresh++
			}
		}()
	}
	wg.Wait()

	if fresh != 1 {
		t.Errorf("fresh results = %d, want exactly 1", fresh)
	}
	if replayed != 3 {
		t.Errorf("replayed results = %d, want 3", replayed)
	}

	// Exactly one play event was written, and the stored revision is 1.
	var events int
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM outbox_events WHERE type = 'playback.started'`).Scan(&events); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if events != 1 {
		t.Errorf("playback.started events = %d, want 1", events)
	}
	var revision int64
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT revision FROM viewing_playback_states WHERE session_id = $1`, details.ID).Scan(&revision); err != nil {
		t.Fatalf("read revision: %v", err)
	}
	if revision != 1 {
		t.Errorf("revision = %d, want 1", revision)
	}
}

// A keyed command whose parameters are rejected (here a stale revision) writes
// no idempotency record, so the same key can be retried with the correct
// parameters afterwards.
func TestRejectedIdempotentCommandRecordsNothing(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); err != nil {
		t.Fatalf("Play: %v", err)
	}
	// Stale revision with a key: rejected, and no record is stored.
	if _, err := env.viewing.Pause(ctx, organizer, details.ID, 0, "pause-key"); !errors.Is(err, viewing.ErrPlaybackConflict) {
		t.Fatalf("stale keyed Pause error = %v, want ErrPlaybackConflict", err)
	}
	// The same key with the correct revision now succeeds.
	if _, err := env.viewing.Pause(ctx, organizer, details.ID, 1, "pause-key"); err != nil {
		t.Fatalf("Pause with correct revision: %v", err)
	}
}

// A rejected (stale) command must not write any event.
func TestRejectedPlaybackWritesNoEvent(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); err != nil {
		t.Fatalf("Play: %v", err)
	}
	var before int
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&before); err != nil {
		t.Fatalf("count: %v", err)
	}

	if _, err := env.viewing.Pause(ctx, organizer, details.ID, 0, ""); !errors.Is(err, viewing.ErrPlaybackConflict) {
		t.Fatalf("stale Pause error = %v, want ErrPlaybackConflict", err)
	}

	var after int
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&after); err != nil {
		t.Fatalf("count: %v", err)
	}
	if after != before {
		t.Errorf("outbox count = %d, want unchanged %d after a rejected command", after, before)
	}
}

// --- Playback: authorization -----------------------------------------------------

func TestPlaybackRequiresController(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	// A room member who is not the controller (the organiser) may read the
	// snapshot but may not command playback.
	member := newAccount(t, env, "member@example.com")
	joinRoom(t, env, organizer, member, details.RoomID)
	if _, _, err := env.viewing.Join(ctx, member, details.ID); err != nil {
		t.Fatalf("Join: %v", err)
	}

	if _, err := env.viewing.PlaybackSnapshot(ctx, member, details.ID); err != nil {
		t.Fatalf("member PlaybackSnapshot: %v", err)
	}
	if _, err := env.viewing.Play(ctx, member, details.ID, 0, "member-key"); !errors.Is(err, viewing.ErrForbidden) {
		t.Fatalf("member Play error = %v, want ErrForbidden", err)
	}

	// An outsider may not even read the snapshot.
	outsider := newAccount(t, env, "outsider@example.com")
	if _, err := env.viewing.PlaybackSnapshot(ctx, outsider, details.ID); !errors.Is(err, viewing.ErrNotFound) {
		t.Fatalf("outsider PlaybackSnapshot error = %v, want ErrNotFound", err)
	}
}

// The controller must also be an active participant. This test promotes a room
// member to controller directly (simulating the explicit controller assignment a
// later version adds through an API), then shows that leaving removes the right
// even though the member was the controller.
func TestPlaybackRequiresActiveParticipant(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	member := newAccount(t, env, "member@example.com")
	joinRoom(t, env, organizer, member, details.RoomID)
	if _, _, err := env.viewing.Join(ctx, member, details.ID); err != nil {
		t.Fatalf("Join: %v", err)
	}

	// Promote the member to controller at the storage level. The controller is
	// an explicit, separate field, so this does not touch the organiser role.
	// The playback guard requires every update to advance the revision.
	if _, err := env.db.Pool.Exec(ctx,
		`UPDATE viewing_playback_states SET controller_id = $2, revision = revision + 1 WHERE session_id = $1`,
		details.ID, member); err != nil {
		t.Fatalf("assign controller: %v", err)
	}
	if _, err := env.viewing.Play(ctx, member, details.ID, 1, ""); err != nil {
		t.Fatalf("controller Play: %v", err)
	}

	// Once the controller leaves, they are no longer an active participant and
	// the command is refused with ErrForbidden.
	if err := env.viewing.Leave(ctx, member, details.ID); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	if _, err := env.viewing.Pause(ctx, member, details.ID, 2, ""); !errors.Is(err, viewing.ErrForbidden) {
		t.Fatalf("Pause as inactive participant error = %v, want ErrForbidden", err)
	}
}

// --- Playback: finished / expired sessions ---------------------------------------

func TestPlaybackUnavailableAfterEnd(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.End(ctx, organizer, details.ID); err != nil {
		t.Fatalf("End: %v", err)
	}
	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); !errors.Is(err, viewing.ErrPlaybackUnavailable) {
		t.Fatalf("Play after end error = %v, want ErrPlaybackUnavailable", err)
	}
	if _, err := env.viewing.PlaybackSnapshot(ctx, organizer, details.ID); !errors.Is(err, viewing.ErrPlaybackUnavailable) {
		// The playback row survives (the session was active), but the session
		// is over; the snapshot reports the state as unavailable for control.
		t.Fatalf("snapshot after end error = %v, want ErrPlaybackUnavailable", err)
	}
}

// --- Playback: watch-deadline expiry ---------------------------------------------

func TestPlaybackUnavailableAfterWatchDeadline(t *testing.T) {
	env, clk, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	// The licence snapshot's max duration is 7200s; move well past it.
	clk.Advance(3 * time.Hour)

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); !errors.Is(err, viewing.ErrPlaybackUnavailable) {
		t.Fatalf("Play past deadline error = %v, want ErrPlaybackUnavailable", err)
	}

	// The session was lazily finished by the command.
	var status string
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT status FROM viewing_sessions WHERE id = $1`, details.ID).Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if status != "ended" {
		t.Errorf("status = %q, want ended after the deadline", status)
	}
}

// A committed keyed command is replayable even after its session has ended: the
// original result is returned, not ErrPlaybackUnavailable.
func TestIdempotentReplayAfterSessionEnded(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	first, err := env.viewing.Play(ctx, organizer, details.ID, 0, "play-key")
	if err != nil {
		t.Fatalf("Play: %v", err)
	}
	if _, err := env.viewing.End(ctx, organizer, details.ID); err != nil {
		t.Fatalf("End: %v", err)
	}

	replay, err := env.viewing.Play(ctx, organizer, details.ID, 0, "play-key")
	if err != nil {
		t.Fatalf("replayed Play after end: %v", err)
	}
	if !replay.Replayed || replay.State.Revision != first.State.Revision {
		t.Errorf("replay = %+v, want original revision %d", replay, first.State.Revision)
	}
}

// --- Playback: atomicity of state and outbox -------------------------------------

func TestPlaybackStateAndEventAreAtomic(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); err != nil {
		t.Fatalf("Play: %v", err)
	}

	// Every accepted command writes exactly one playback event on the session
	// topic, with the new revision.
	rows, err := env.db.Pool.Query(ctx,
		`SELECT type, topic, payload->>'revision' FROM outbox_events WHERE topic = $1 ORDER BY seq`,
		"session:"+details.ID)
	if err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	defer rows.Close()

	var types, topics, revisions []string
	for rows.Next() {
		var typ, topic, rev string
		if err := rows.Scan(&typ, &topic, &rev); err != nil {
			t.Fatalf("scan: %v", err)
		}
		types = append(types, typ)
		topics = append(topics, topic)
		revisions = append(revisions, rev)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate: %v", err)
	}
	if len(types) != 1 || types[0] != "playback.started" {
		t.Fatalf("event types = %v, want [playback.started]", types)
	}
	if revisions[0] != "1" {
		t.Errorf("event revision = %q, want 1", revisions[0])
	}
	if topics[0] != "session:"+details.ID {
		t.Errorf("topic = %q, want session:%s", topics[0], details.ID)
	}
}

// --- Playback: concurrency -------------------------------------------------------

// Two different commands at the same revision: exactly one wins, the other is a
// conflict, and the state is consistent.
func TestConcurrentPlaybackCommandsOneWins(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		success  int
		conflict int
	)
	run := func(fn func() (viewing.PlaybackResult, error)) {
		defer wg.Done()
		_, err := fn()
		mu.Lock()
		defer mu.Unlock()
		switch {
		case err == nil:
			success++
		case errors.Is(err, viewing.ErrPlaybackConflict):
			conflict++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}

	wg.Add(2)
	go run(func() (viewing.PlaybackResult, error) { return env.viewing.Play(ctx, organizer, details.ID, 0, "") })
	go run(func() (viewing.PlaybackResult, error) {
		return env.viewing.Seek(ctx, organizer, details.ID, 0, 5000, "")
	})

	wg.Wait()
	if success != 1 || conflict != 1 {
		t.Fatalf("success=%d conflict=%d, want exactly one of each", success, conflict)
	}

	// The stored revision is exactly 1 (one accepted change).
	var revision int64
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT revision FROM viewing_playback_states WHERE session_id = $1`, details.ID).Scan(&revision); err != nil {
		t.Fatalf("read revision: %v", err)
	}
	if revision != 1 {
		t.Errorf("revision = %d, want exactly 1", revision)
	}
}

// --- Playback: recovery after re-read --------------------------------------------

func TestPlaybackStateRecoversFromDatabase(t *testing.T) {
	env, clk, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); err != nil {
		t.Fatalf("Play: %v", err)
	}
	clk.Advance(4 * time.Second)

	// A fresh service over the same pool (as after a restart) reads the same
	// persisted state.
	reloaded := viewing.NewService(env.db.Pool, env.rooms, env.catalog, env.licensing, env.billing,
		viewing.Config{Clock: clk.Now}, discardLogger())
	snapshot, err := reloaded.PlaybackSnapshot(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("reloaded PlaybackSnapshot: %v", err)
	}
	if snapshot.State.Status != viewing.PlaybackPlaying || snapshot.State.Revision != 1 {
		t.Errorf("state = %+v, want playing revision 1", snapshot.State)
	}
	if snapshot.ExpectedPositionMS != 4000 {
		t.Errorf("expected = %d, want 4000", snapshot.ExpectedPositionMS)
	}
}

// A keyed command stays replayable across a fresh service (and therefore across
// a process restart), because the record is in the database, not in memory.
func TestIdempotencySurvivesRestart(t *testing.T) {
	env, clk, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, "restart-key"); err != nil {
		t.Fatalf("Play: %v", err)
	}

	reloaded := viewing.NewService(env.db.Pool, env.rooms, env.catalog, env.licensing, env.billing,
		viewing.Config{Clock: clk.Now}, discardLogger())
	replay, err := reloaded.Play(ctx, organizer, details.ID, 0, "restart-key")
	if err != nil {
		t.Fatalf("replayed Play after restart: %v", err)
	}
	if !replay.Replayed {
		t.Errorf("replay after restart not marked replayed")
	}
}

// --- Playback: migration / guard -----------------------------------------------

func TestPlaybackRevisionGuardRejectsBackwards(t *testing.T) {
	env, _, details, organizer := activePlaybackSession(t)
	ctx := context.Background()

	if _, err := env.viewing.Play(ctx, organizer, details.ID, 0, ""); err != nil {
		t.Fatalf("Play: %v", err)
	}

	// A direct backwards update (bypassing the service) is refused by the
	// storage guard.
	_, err := env.db.Pool.Exec(ctx,
		`UPDATE viewing_playback_states SET revision = 0 WHERE session_id = $1`, details.ID)
	if err == nil {
		t.Fatal("backwards revision update succeeded, want a guard error")
	}
}

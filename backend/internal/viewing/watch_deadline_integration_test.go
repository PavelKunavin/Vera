package viewing_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/licensing"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// activeLicenseWith creates an active license for content from the given terms,
// so a test can control the maximum session duration and the validity window.
func activeLicenseWith(t *testing.T, env testEnv, contentID string, terms licensing.TermsParams) {
	t.Helper()
	ctx := context.Background()
	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{
		ContentID: contentID, Licensor: "Studio", ContractRef: "CTR-1",
	})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, terms)
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}
	if _, err := env.licensing.ActivateTermsVersion(ctx, tv.ID); err != nil {
		t.Fatalf("ActivateTermsVersion: %v", err)
	}
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusActive); err != nil {
		t.Fatalf("SetStatus active: %v", err)
	}
}

// termsWithDuration builds complete terms with the given maximum session
// duration and an hour-old, open-ended validity.
func termsWithDuration(at time.Time, maxViewers, durationSeconds int) licensing.TermsParams {
	return licensing.TermsParams{
		AllowsGroupViewing:        boolPtr(true),
		MaxViewers:                intPtr(maxViewers),
		MaxSessionDurationSeconds: intPtr(durationSeconds),
		ValidFrom:                 timePtr(at.Add(-time.Hour)),
		Territories:               []string{"US"},
	}
}

// startSession creates a session, advances it to ready and starts it, returning
// the active session.
func startSession(t *testing.T, env testEnv, organizer, roomID, contentID string) viewing.Session {
	t.Helper()
	details := createSession(t, env, organizer, roomID, contentID)
	advanceToReady(t, env, organizer, details.ID)
	started, err := env.viewing.Start(context.Background(), organizer, details.ID)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return started
}

// --- The watch deadline is fixed from the licence snapshot at start --------------

func TestStartFixesWatchDeadlineFromSnapshot(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicenseWith(t, env, contentID, termsWithDuration(time.Now().UTC(), 4, 3600))

	started := startSession(t, env, organizer, roomID, contentID)

	if started.Status != viewing.StatusActive {
		t.Fatalf("status = %q, want active", started.Status)
	}
	if started.StartedAt == nil || started.WatchDeadline == nil {
		t.Fatalf("started_at/watch_deadline = %v/%v, want both set", started.StartedAt, started.WatchDeadline)
	}
	got := started.WatchDeadline.Sub(*started.StartedAt)
	if got < 3599*time.Second || got > 3601*time.Second {
		t.Errorf("watch deadline offset = %v, want 1h (the snapshot maximum)", got)
	}
}

// --- The watch deadline is clamped to the licence validity end -------------------

func TestWatchDeadlineClampedToLicenseEnd(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")

	now := time.Now().UTC()
	validUntil := now.Add(30 * time.Second)
	terms := licensing.TermsParams{
		AllowsGroupViewing:        boolPtr(true),
		MaxViewers:                intPtr(4),
		MaxSessionDurationSeconds: intPtr(3600),
		ValidFrom:                 timePtr(now.Add(-time.Hour)),
		ValidUntil:                timePtr(validUntil),
		Territories:               []string{"US"},
	}
	activeLicenseWith(t, env, contentID, terms)

	started := startSession(t, env, organizer, roomID, contentID)
	if started.WatchDeadline == nil {
		t.Fatal("watch deadline is nil after start")
	}
	// The snapshot's maximum is one hour, but the licence ends sooner, so the
	// deadline must be the licence end, not start + 1h.
	if d := started.WatchDeadline.Sub(*started.StartedAt); d >= 3600*time.Second {
		t.Errorf("deadline offset = %v, want it clamped to the licence end", d)
	}
	if d := started.WatchDeadline.Sub(validUntil); d < -time.Second || d > time.Second {
		t.Errorf("deadline = %v, want the licence end %v", *started.WatchDeadline, validUntil)
	}
}

// --- Repeated requests do not extend the deadline --------------------------------

func TestRepeatedStartDoesNotExtendDeadline(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicenseWith(t, env, contentID, termsWithDuration(time.Now().UTC(), 4, 3600))

	started := startSession(t, env, organizer, roomID, contentID)
	first := *started.WatchDeadline
	firstStarted := *started.StartedAt

	// A second Start is idempotent and must not move either boundary.
	time.Sleep(50 * time.Millisecond)
	again, err := env.viewing.Start(context.Background(), organizer, started.ID)
	if err != nil {
		t.Fatalf("repeated Start: %v", err)
	}
	if again.Status != viewing.StatusActive {
		t.Errorf("status = %q, want active", again.Status)
	}
	if again.WatchDeadline == nil || !again.WatchDeadline.Equal(first) {
		t.Errorf("watch deadline changed on repeated Start: %v -> %v", first, again.WatchDeadline)
	}
	if again.StartedAt == nil || !again.StartedAt.Equal(firstStarted) {
		t.Errorf("started_at changed on repeated Start: %v -> %v", firstStarted, again.StartedAt)
	}
}

// --- An active session past its deadline is finished -----------------------------

func TestActiveSessionPastDeadlineEndedOnRead(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicenseWith(t, env, contentID, termsWithDuration(time.Now().UTC(), 4, 1))

	started := startSession(t, env, organizer, roomID, contentID)
	time.Sleep(1500 * time.Millisecond)

	got, err := env.viewing.GetSession(context.Background(), organizer, started.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.Status != viewing.StatusEnded {
		t.Errorf("status = %q, want ended", got.Status)
	}
	if got.EndedAt == nil {
		t.Error("ended_at is nil after the deadline passed")
	}
	// The captured deadline is still recorded.
	if got.WatchDeadline == nil {
		t.Error("watch_deadline is nil after the session ended")
	}
}

func TestJoinRefusedAfterDeadline(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	viewer := newAccount(t, env, "viewer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	joinRoom(t, env, organizer, viewer, roomID)
	contentID := newContent(t, env, "movie", "Film")
	activeLicenseWith(t, env, contentID, termsWithDuration(time.Now().UTC(), 4, 1))

	started := startSession(t, env, organizer, roomID, contentID)
	time.Sleep(1500 * time.Millisecond)

	// The viewer cannot join a session past its deadline, and the session is
	// finished by that attempt.
	if _, _, err := env.viewing.Join(context.Background(), viewer, started.ID); !errors.Is(err, viewing.ErrSessionNotJoinable) {
		t.Fatalf("Join error = %v, want ErrSessionNotJoinable", err)
	}

	var activeParticipants int
	if err := env.db.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM viewing_participants WHERE session_id = $1 AND state = 'active'`,
		started.ID).Scan(&activeParticipants); err != nil {
		t.Fatalf("count active participants: %v", err)
	}
	if activeParticipants != 1 {
		t.Errorf("active participants = %d, want 1 (organiser only)", activeParticipants)
	}

	got, err := env.viewing.GetSession(context.Background(), organizer, started.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.Status != viewing.StatusEnded {
		t.Errorf("status = %q, want ended", got.Status)
	}

	// A repeated join stays refused; it cannot reopen the ended session.
	if _, _, err := env.viewing.Join(context.Background(), viewer, started.ID); !errors.Is(err, viewing.ErrSessionNotJoinable) {
		t.Errorf("repeated Join error = %v, want ErrSessionNotJoinable", err)
	}
}

func TestListRoomSessionsFinishesOverdue(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicenseWith(t, env, contentID, termsWithDuration(time.Now().UTC(), 4, 1))

	started := startSession(t, env, organizer, roomID, contentID)
	time.Sleep(1500 * time.Millisecond)

	sessions, _, err := env.viewing.ListRoomSessions(context.Background(), organizer, roomID, viewing.ListFilter{})
	if err != nil {
		t.Fatalf("ListRoomSessions: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(sessions))
	}
	if sessions[0].ID != started.ID {
		t.Fatalf("session id = %q, want %q", sessions[0].ID, started.ID)
	}
	if sessions[0].Status != viewing.StatusEnded {
		t.Errorf("listed status = %q, want ended", sessions[0].Status)
	}
}

// --- Starting after the licence window has passed -------------------------------

func TestStartDeniedWhenLicenseExpiredBeforeStart(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")

	now := time.Now().UTC()
	terms := licensing.TermsParams{
		AllowsGroupViewing:        boolPtr(true),
		MaxViewers:                intPtr(4),
		MaxSessionDurationSeconds: intPtr(3600),
		ValidFrom:                 timePtr(now.Add(-time.Hour)),
		// The licence is valid long enough to create the session, then expires.
		ValidUntil:  timePtr(now.Add(2 * time.Second)),
		Territories: []string{"US"},
	}
	activeLicenseWith(t, env, contentID, terms)

	details := createSession(t, env, organizer, roomID, contentID)
	time.Sleep(2500 * time.Millisecond)

	ctx := context.Background()
	if _, err := env.viewing.Start(ctx, organizer, details.ID); !errors.Is(err, viewing.ErrSessionExpired) {
		t.Fatalf("Start error = %v, want ErrSessionExpired", err)
	}

	got, err := env.viewing.GetSession(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.Status != viewing.StatusExpired {
		t.Errorf("status = %q, want expired", got.Status)
	}
}

// --- The deadline is frozen at the storage layer ---------------------------------

func TestWatchDeadlineGuardedInDatabase(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicenseWith(t, env, contentID, termsWithDuration(time.Now().UTC(), 4, 3600))

	started := startSession(t, env, organizer, roomID, contentID)

	_, err := env.db.Pool.Exec(context.Background(),
		`UPDATE viewing_sessions SET watch_deadline = now() + interval '100 years' WHERE id = $1`,
		started.ID)
	if err == nil {
		t.Fatal("updating watch_deadline directly succeeded, want a guard error")
	}

	var unchanged time.Time
	if err := env.db.Pool.QueryRow(context.Background(),
		`SELECT watch_deadline FROM viewing_sessions WHERE id = $1`, started.ID).Scan(&unchanged); err != nil {
		t.Fatalf("read watch_deadline: %v", err)
	}
	if !unchanged.Equal(*started.WatchDeadline) {
		t.Errorf("watch_deadline = %v, want it unchanged at %v", unchanged, *started.WatchDeadline)
	}
}

package viewing_test

import (
	"context"
	"testing"

	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// HasActiveSession is the read-only query the cinemaroom module uses to freeze a
// room's film selection while a session runs. These tests pin its behaviour: it
// is false for an unknown room and for a room with no session, true while a
// session is active, and false again once the session ends.

func TestHasActiveSessionFalseWithNoSession(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")

	active, err := env.viewing.HasActiveSession(context.Background(), roomID)
	if err != nil {
		t.Fatalf("HasActiveSession: %v", err)
	}
	if active {
		t.Error("active = true for a room with no session, want false")
	}
}

func TestHasActiveSessionFalseForUnknownRoom(t *testing.T) {
	env := newTestEnv(t)

	active, err := env.viewing.HasActiveSession(context.Background(),
		"00000000-0000-0000-0000-000000000000")
	if err != nil {
		t.Fatalf("HasActiveSession: %v", err)
	}
	if active {
		t.Error("active = true for an unknown room, want false")
	}
}

func TestHasActiveSessionTrueWhileRunning(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)
	advanceToReady(t, env, organizer, details.ID)

	ctx := context.Background()

	// A pending_payment session is not yet "active".
	if active, err := env.viewing.HasActiveSession(ctx, roomID); err != nil {
		t.Fatalf("HasActiveSession (ready): %v", err)
	} else if active {
		t.Error("active = true for a ready (not yet started) session, want false")
	}

	if _, err := env.viewing.Start(ctx, organizer, details.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if active, err := env.viewing.HasActiveSession(ctx, roomID); err != nil {
		t.Fatalf("HasActiveSession (active): %v", err)
	} else if !active {
		t.Error("active = false while a session is active, want true")
	}

	if _, err := env.viewing.End(ctx, organizer, details.ID); err != nil {
		t.Fatalf("End: %v", err)
	}
	if active, err := env.viewing.HasActiveSession(ctx, roomID); err != nil {
		t.Fatalf("HasActiveSession (ended): %v", err)
	} else if active {
		t.Error("active = true after the session ended, want false")
	}
}

// The state used by the guard is the same status the session API exposes.
var _ = viewing.StatusActive

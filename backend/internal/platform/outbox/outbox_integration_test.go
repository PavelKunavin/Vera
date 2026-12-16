package outbox_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/outbox"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newStore(t *testing.T) (testdb.Database, *outbox.Store) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)
	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	return db, outbox.NewStore(db.Pool)
}

// TestAppendAndRead verifies an event written in a transaction is read back
// with all fields intact and ordered by seq.
func TestAppendAndRead(t *testing.T) {
	db, store := newStore(t)
	ctx := context.Background()

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	payload := json.RawMessage(`{"content":"hello"}`)
	if _, err := outbox.Append(ctx, tx, outbox.AppendParams{
		Topic:   "room:1",
		Type:    "chat.message.created",
		Payload: payload,
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	events, err := store.ReadAfter(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ReadAfter: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	ev := events[0]
	if ev.EventID == "" {
		t.Error("event id is empty")
	}
	if ev.Topic != "room:1" || ev.Type != "chat.message.created" {
		t.Errorf("topic/type = %q/%q", ev.Topic, ev.Type)
	}
	// jsonb canonicalises the stored JSON, so compare semantically rather than
	// byte-for-byte.
	var got, want map[string]any
	if err := json.Unmarshal(ev.Payload, &got); err != nil {
		t.Fatalf("decode stored payload: %v", err)
	}
	if err := json.Unmarshal(payload, &want); err != nil {
		t.Fatalf("decode want payload: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("payload = %s, want equivalent of %s", ev.Payload, payload)
	}
	if ev.Seq <= 0 {
		t.Errorf("seq = %d, want > 0", ev.Seq)
	}
	if ev.CreatedAt.IsZero() {
		t.Error("created_at is zero")
	}
}

// TestAppendRollbackLeavesNoEvent verifies a rolled-back transaction stores no
// event, which is what makes the outbox atomic with the business change.
func TestAppendRollbackLeavesNoEvent(t *testing.T) {
	db, store := newStore(t)
	ctx := context.Background()

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := outbox.Append(ctx, tx, outbox.AppendParams{Topic: "room:1", Type: "t"}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback: %v", err)
	}

	events, err := store.ReadAfter(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ReadAfter: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %d, want 0 after rollback", len(events))
	}
}

// TestReadAfterCursor verifies the cursor skips already-seen events.
func TestReadAfterCursor(t *testing.T) {
	db, store := newStore(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		tx, err := db.Pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		if _, err := outbox.Append(ctx, tx, outbox.AppendParams{Topic: "room:1", Type: "t"}); err != nil {
			t.Fatalf("append: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}

	all, err := store.ReadAfter(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ReadAfter all: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("all events = %d, want 3", len(all))
	}

	after, err := store.ReadAfter(ctx, all[0].Seq, 0)
	if err != nil {
		t.Fatalf("ReadAfter cursor: %v", err)
	}
	if len(after) != 2 || after[0].Seq != all[1].Seq {
		t.Fatalf("after cursor = %+v, want the two later events", after)
	}

	last, err := store.LastSeq(ctx)
	if err != nil {
		t.Fatalf("LastSeq: %v", err)
	}
	if last != all[2].Seq {
		t.Errorf("LastSeq = %d, want %d", last, all[2].Seq)
	}
}

// TestReadAfterLimit verifies the read batch is bounded.
func TestReadAfterLimit(t *testing.T) {
	db, store := newStore(t)
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		tx, err := db.Pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		if _, err := outbox.Append(ctx, tx, outbox.AppendParams{Topic: "room:1", Type: "t"}); err != nil {
			t.Fatalf("append: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}

	events, err := store.ReadAfter(ctx, 0, 2)
	if err != nil {
		t.Fatalf("ReadAfter: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2 (limit)", len(events))
	}
}

// TestExplicitEventID verifies a caller-supplied id is stored and returned.
func TestExplicitEventID(t *testing.T) {
	db, store := newStore(t)
	ctx := context.Background()

	const id = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := outbox.Append(ctx, tx, outbox.AppendParams{
		EventID: id, Topic: "room:1", Type: "t",
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	events, err := store.ReadAfter(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ReadAfter: %v", err)
	}
	if len(events) != 1 || events[0].EventID != id {
		t.Fatalf("events = %+v, want one with id %s", events, id)
	}
}

// TestEventIDUnique verifies two events never share an id.
func TestEventIDUnique(t *testing.T) {
	db, store := newStore(t)
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		tx, err := db.Pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		if _, err := outbox.Append(ctx, tx, outbox.AppendParams{Topic: "room:1", Type: "t"}); err != nil {
			t.Fatalf("append: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}

	events, err := store.ReadAfter(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ReadAfter: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	if events[0].EventID == events[1].EventID {
		t.Errorf("duplicate event ids: %s", events[0].EventID)
	}
}

// TestImmutabilityAndDeleteGuard verifies the triggers refuse an update and a
// delete, so the recorded history cannot be rewritten.
func TestImmutabilityAndDeleteGuard(t *testing.T) {
	db, store := newStore(t)
	ctx := context.Background()

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := outbox.Append(ctx, tx, outbox.AppendParams{Topic: "room:1", Type: "t"}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	events, err := store.ReadAfter(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ReadAfter: %v", err)
	}
	id := events[0].EventID

	if _, err := db.Pool.Exec(ctx, `UPDATE outbox_events SET type = 'changed' WHERE event_id = $1`, id); err == nil {
		t.Error("updating an outbox event succeeded, want a guard error")
	}
	if _, err := db.Pool.Exec(ctx, `DELETE FROM outbox_events WHERE event_id = $1`, id); err == nil {
		t.Error("deleting an outbox event succeeded, want a guard error")
	}
}

// TestEmptyTopicRejected verifies the append rejects an empty routing key.
func TestEmptyTopicRejected(t *testing.T) {
	db, _ := newStore(t)
	ctx := context.Background()

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := outbox.Append(ctx, tx, outbox.AppendParams{Topic: "", Type: "t"}); err == nil {
		t.Error("append with an empty topic succeeded, want an error")
	}
	if _, err := outbox.Append(ctx, tx, outbox.AppendParams{Topic: "room:1", Type: ""}); err == nil {
		t.Error("append with an empty type succeeded, want an error")
	}
}

// TestListenerWakesOnCommit verifies the LISTEN/NOTIFY signal fires on commit.
// The listener is only an accelerator: the test still reads the event back
// through the store to confirm the wake-up corresponds to a readable event.
func TestListenerWakesOnCommit(t *testing.T) {
	db, store := newStore(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	listener, err := outbox.NewListener(ctx, db.Pool, discardLogger())
	if err != nil {
		t.Fatalf("NewListener: %v", err)
	}
	defer listener.Close()

	// Commit a new event after the listener is armed.
	go func() {
		tx, err := db.Pool.Begin(ctx)
		if err != nil {
			return
		}
		if _, err := outbox.Append(ctx, tx, outbox.AppendParams{Topic: "room:1", Type: "t"}); err != nil {
			_ = tx.Rollback(ctx)
			return
		}
		_ = tx.Commit(ctx)
	}()

	if err := listener.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	events, err := store.ReadAfter(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ReadAfter: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events after wake-up = %d, want 1", len(events))
	}
}

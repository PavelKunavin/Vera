package realtime

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/platform/outbox"
)

// fakeOutbox is a fake OutboxReader that serves a fixed set of events and
// records how far it has been read.
type fakeOutbox struct {
	mu     sync.Mutex
	events []outbox.Event
}

func (f *fakeOutbox) ReadAfter(_ context.Context, afterSeq int64, limit int) ([]outbox.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if limit <= 0 {
		limit = outbox.DefaultReadLimit
	}
	var out []outbox.Event
	for _, ev := range f.events {
		if ev.Seq > afterSeq {
			out = append(out, ev)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (f *fakeOutbox) LastSeq(_ context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var last int64
	for _, ev := range f.events {
		if ev.Seq > last {
			last = ev.Seq
		}
	}
	return last, nil
}

func (f *fakeOutbox) append(ev outbox.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ev)
}

func TestDelivererDrainsOutboxToHub(t *testing.T) {
	hub := NewHub(Config{}, testLogger())
	sub := &fakeSubscriber{name: "a"}
	hub.register(sub)
	if err := hub.subscribe(sub, "room:1"); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	store := &fakeOutbox{}
	d := NewDeliverer(store, nil, hub, Config{}, testLogger())

	// A historical event is below the starting position, so it must not be
	// delivered; only what is committed after the baseline is.
	store.append(outbox.Event{Seq: 1, EventID: "old", Topic: "room:1", Type: "t"})
	d.lastSeq = 1

	// Now a new event must be delivered.
	store.append(outbox.Event{
		Seq:     2,
		EventID: "new",
		Topic:   "room:1",
		Type:    "chat.message.created",
		Payload: json.RawMessage(`{"content":"hi"}`),
	})
	if err := d.drain(context.Background()); err != nil {
		t.Fatalf("drain: %v", err)
	}

	frames := sub.received()
	if len(frames) != 1 {
		t.Fatalf("delivered frames = %d, want 1", len(frames))
	}
	var msg eventMessage
	if err := json.Unmarshal(frames[0], &msg); err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	if msg.Event.ID != "new" || msg.Event.Channel != "room:1" {
		t.Errorf("event = %+v, want id new on room:1", msg.Event)
	}
}

// TestDelivererRunStartsAtCurrentPosition verifies that Run skips history and
// delivers only events committed after it starts.
func TestDelivererRunStartsAtCurrentPosition(t *testing.T) {
	hub := NewHub(Config{}, testLogger())
	sub := &fakeSubscriber{name: "a"}
	hub.register(sub)
	if err := hub.subscribe(sub, "room:1"); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	store := &fakeOutbox{}
	store.append(outbox.Event{Seq: 1, EventID: "old", Topic: "room:1", Type: "t"})

	// A short reconcile interval keeps the test fast.
	d := NewDeliverer(store, nil, hub, Config{ReconcileInterval: 20 * time.Millisecond}, testLogger())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		d.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	// Give Run a moment to establish the baseline and reconcile once.
	time.Sleep(80 * time.Millisecond)
	if got := len(sub.received()); got != 0 {
		t.Fatalf("history was delivered: %d frames, want 0", got)
	}

	store.append(outbox.Event{Seq: 2, EventID: "new", Topic: "room:1", Type: "chat.message.created"})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(sub.received()) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := len(sub.received()); got != 1 {
		t.Fatalf("new event frames = %d, want 1", got)
	}
}

package realtime

import (
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"testing"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakeSubscriber is a subscriber that records the frames enqueued to it.
type fakeSubscriber struct {
	name   string
	mu     sync.Mutex
	frames [][]byte
	closed bool
}

func (f *fakeSubscriber) id() string { return f.name }

func (f *fakeSubscriber) enqueue(msg []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]byte, len(msg))
	copy(cp, msg)
	f.frames = append(f.frames, cp)
}

func (f *fakeSubscriber) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
}

func (f *fakeSubscriber) received() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]byte, len(f.frames))
	copy(out, f.frames)
	return out
}

func TestHubSubscribeAndBroadcast(t *testing.T) {
	hub := NewHub(Config{}, testLogger())

	a := &fakeSubscriber{name: "a"}
	b := &fakeSubscriber{name: "b"}
	hub.register(a)
	hub.register(b)

	if err := hub.subscribe(a, "room:1"); err != nil {
		t.Fatalf("subscribe a: %v", err)
	}
	if err := hub.subscribe(b, "room:2"); err != nil {
		t.Fatalf("subscribe b: %v", err)
	}

	hub.Broadcast("room:1", Event{ID: "e1", Type: "t", Channel: "room:1"})

	if got := len(a.received()); got != 1 {
		t.Errorf("subscriber a frames = %d, want 1", got)
	}
	if got := len(b.received()); got != 0 {
		t.Errorf("subscriber b frames = %d, want 0 (different channel)", got)
	}

	// The delivered frame must be a well-formed event frame.
	var msg eventMessage
	if err := json.Unmarshal(a.received()[0], &msg); err != nil {
		t.Fatalf("decode event frame: %v", err)
	}
	if msg.Type != serverEvent || msg.Event.ID != "e1" {
		t.Errorf("frame = %+v, want an event frame for e1", msg)
	}
}

func TestHubSubscribeIdempotent(t *testing.T) {
	hub := NewHub(Config{}, testLogger())
	a := &fakeSubscriber{name: "a"}
	hub.register(a)

	if err := hub.subscribe(a, "room:1"); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := hub.subscribe(a, "room:1"); err != nil {
		t.Fatalf("second subscribe: %v", err)
	}
	if got := hub.SubscriberCount("room:1"); got != 1 {
		t.Errorf("subscriber count = %d, want 1 (idempotent subscribe)", got)
	}
}

func TestHubUnsubscribe(t *testing.T) {
	hub := NewHub(Config{}, testLogger())
	a := &fakeSubscriber{name: "a"}
	hub.register(a)
	_ = hub.subscribe(a, "room:1")

	hub.unsubscribe(a, "room:1")
	if got := hub.SubscriberCount("room:1"); got != 0 {
		t.Errorf("subscriber count after unsubscribe = %d, want 0", got)
	}
	hub.Broadcast("room:1", Event{ID: "e1"})
	if got := len(a.received()); got != 0 {
		t.Errorf("frames after unsubscribe = %d, want 0", got)
	}

	// Unsubscribing again is a no-op.
	hub.unsubscribe(a, "room:1")
}

func TestHubUnregisterClearsSubscriptions(t *testing.T) {
	hub := NewHub(Config{}, testLogger())
	a := &fakeSubscriber{name: "a"}
	b := &fakeSubscriber{name: "b"}
	hub.register(a)
	hub.register(b)
	_ = hub.subscribe(a, "room:1")
	_ = hub.subscribe(b, "room:1")

	hub.unregister(a)
	if got := hub.SubscriberCount("room:1"); got != 1 {
		t.Errorf("subscriber count = %d, want 1 after a unregisters", got)
	}
	if got := hub.ConnectionCount(); got != 1 {
		t.Errorf("connection count = %d, want 1", got)
	}

	// Unregistering again is idempotent.
	hub.unregister(a)

	hub.Broadcast("room:1", Event{ID: "e1"})
	if got := len(a.received()); got != 0 {
		t.Errorf("unregistered subscriber a got %d frames, want 0", got)
	}
	if got := len(b.received()); got != 1 {
		t.Errorf("subscriber b got %d frames, want 1", got)
	}
}

func TestHubSubscriptionLimit(t *testing.T) {
	hub := NewHub(Config{MaxSubscriptionsPerConnection: 2}, testLogger())
	a := &fakeSubscriber{name: "a"}
	hub.register(a)

	if err := hub.subscribe(a, "room:1"); err != nil {
		t.Fatalf("subscribe 1: %v", err)
	}
	if err := hub.subscribe(a, "room:2"); err != nil {
		t.Fatalf("subscribe 2: %v", err)
	}
	if err := hub.subscribe(a, "room:3"); err != errTooManySubscriptions {
		t.Fatalf("subscribe 3 error = %v, want errTooManySubscriptions", err)
	}
	// Resubscribing an existing channel is still allowed at the limit.
	if err := hub.subscribe(a, "room:1"); err != nil {
		t.Fatalf("resubscribe 1: %v", err)
	}
}

// TestHubConcurrentAccess exercises subscribe, unsubscribe, broadcast and
// unregister from many goroutines to catch data races and deadlocks. It is not
// a race-detector substitute; it is run without -race on ARM64.
func TestHubConcurrentAccess(t *testing.T) {
	hub := NewHub(Config{MaxSubscriptionsPerConnection: 1000}, testLogger())

	const conns = 16
	const channels = 8
	subs := make([]*fakeSubscriber, conns)
	for i := range subs {
		subs[i] = &fakeSubscriber{name: string(rune('a' + i))}
		hub.register(subs[i])
	}

	var wg sync.WaitGroup
	for i := 0; i < conns; i++ {
		wg.Add(1)
		go func(c *fakeSubscriber) {
			defer wg.Done()
			for j := 0; j < channels; j++ {
				ch := "room:" + string(rune('0'+j))
				_ = hub.subscribe(c, ch)
				hub.Broadcast(ch, Event{ID: "e"})
				hub.unsubscribe(c, ch)
			}
		}(subs[i])
	}
	// A concurrent broadcaster.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < channels; j++ {
			hub.Broadcast("room:"+string(rune('0'+j)), Event{ID: "x"})
		}
	}()
	wg.Wait()

	for _, c := range subs {
		hub.unregister(c)
	}
	if got := hub.ConnectionCount(); got != 0 {
		t.Errorf("connection count = %d, want 0", got)
	}
}

func TestHubCloseAllMarksClosed(t *testing.T) {
	hub := NewHub(Config{}, testLogger())
	a := &fakeSubscriber{name: "a"}
	b := &fakeSubscriber{name: "b"}
	hub.register(a)
	hub.register(b)

	hub.CloseAll()

	if !a.closed || !b.closed {
		t.Errorf("CloseAll did not close every connection (a=%v b=%v)", a.closed, b.closed)
	}
}

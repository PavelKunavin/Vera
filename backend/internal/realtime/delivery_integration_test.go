package realtime

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/chat"
	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/outbox"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func integrationLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// integrationEnv bundles the real module stack over one isolated migrated
// schema, so the test exercises the true publish-to-delivery path: a chat
// message written through the chat service, read back through the platform
// outbox and broadcast to a subscribed connection's queue.
type integrationEnv struct {
	identity *identity.Service
	rooms    *cinemaroom.Service
	chat     *chat.Service
	store    *outbox.Store
	db       testdb.Database
}

func newIntegrationEnv(t *testing.T) integrationEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)
	runner := migration.New(db.Pool, migrations.FS, integrationLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	identitySvc := identity.NewService(db.Pool, identity.Config{}, integrationLogger())
	roomsSvc := cinemaroom.NewService(db.Pool, cinemaroom.Config{}, integrationLogger())
	chatSvc := chat.NewService(db.Pool, roomsSvc, chat.Config{}, integrationLogger())

	return integrationEnv{
		identity: identitySvc,
		rooms:    roomsSvc,
		chat:     chatSvc,
		store:    outbox.NewStore(db.Pool),
		db:       db,
	}
}

func newIntegrationAccount(t *testing.T, env integrationEnv, email string) string {
	t.Helper()
	auth, err := env.identity.Register(context.Background(), email, "secret-password")
	if err != nil {
		t.Fatalf("register %s: %v", email, err)
	}
	return auth.Account.ID
}

// intUUID builds a distinct well-formed UUID from a byte, for idempotency keys.
func intUUID(b byte) string {
	const hex = "0123456789abcdef"
	out := make([]byte, 36)
	for i := range out {
		switch i {
		case 8, 13, 18, 23:
			out[i] = '-'
		default:
			out[i] = hex[b&0x0f]
		}
	}
	out[0] = hex[(b>>4)&0x0f]
	out[1] = hex[b&0x0f]
	return string(out)
}

// TestPublishChatMessageDeliveredThroughOutbox is the end-to-end check: a chat
// send publishes a chat.message.created event atomically, and the realtime
// deliverer broadcasts it to a connection subscribed to the room channel. This
// proves the module boundary — realtime never reads the chat table; it reads the
// platform outbox and routes by topic.
func TestPublishChatMessageDeliveredThroughOutbox(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := context.Background()

	sender := newIntegrationAccount(t, env, "sender@example.com")
	room, err := env.rooms.CreateRoom(ctx, sender, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	hub := NewHub(Config{}, integrationLogger())
	sub := &fakeSubscriber{name: "ws-1"}
	hub.register(sub)
	if err := hub.subscribe(sub, "room:"+room.ID); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	d := NewDeliverer(env.store, nil, hub, Config{}, integrationLogger())
	// Start from the current position, matching Run's behaviour.
	if seq, err := env.store.LastSeq(ctx); err != nil {
		t.Fatalf("LastSeq: %v", err)
	} else {
		d.lastSeq = seq
	}

	// A successful send must publish exactly one event.
	if _, err := env.chat.Send(ctx, sender, chat.SendParams{
		RoomID:          room.ID,
		ClientMessageID: intUUID(1),
		Content:         "hello realtime",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if err := d.drain(ctx); err != nil {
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
	if msg.Type != serverEvent {
		t.Errorf("frame type = %q, want %q", msg.Type, serverEvent)
	}
	if msg.Event.Type != "chat.message.created" {
		t.Errorf("event type = %q, want chat.message.created", msg.Event.Type)
	}
	if msg.Event.Channel != "room:"+room.ID {
		t.Errorf("event channel = %q, want room:%s", msg.Event.Channel, room.ID)
	}
	if msg.Event.ID == "" {
		t.Error("event id is empty; clients need it to de-duplicate")
	}
	var payload struct {
		Content string `json:"content"`
		RoomID  string `json:"roomId"`
	}
	if err := json.Unmarshal(msg.Event.Payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload.Content != "hello realtime" {
		t.Errorf("payload content = %q, want hello realtime", payload.Content)
	}
	if payload.RoomID != room.ID {
		t.Errorf("payload roomId = %q, want %s", payload.RoomID, room.ID)
	}
}

// TestIdempotentSendPublishesOnce verifies a retried send (same idempotency key)
// does not publish a second event, because the retry inserts no message and
// therefore appends no outbox row.
func TestIdempotentSendPublishesOnce(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := context.Background()

	sender := newIntegrationAccount(t, env, "sender@example.com")
	room, err := env.rooms.CreateRoom(ctx, sender, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	params := chat.SendParams{
		RoomID:          room.ID,
		ClientMessageID: intUUID(7),
		Content:         "once",
	}
	if _, err := env.chat.Send(ctx, sender, params); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	res, err := env.chat.Send(ctx, sender, params)
	if err != nil {
		t.Fatalf("second Send: %v", err)
	}
	if !res.Replayed {
		t.Error("second Send replayed = false, want true")
	}

	events, err := env.store.ReadAfter(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ReadAfter: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("outbox events = %d, want 1 (retry must not publish again)", len(events))
	}
}

// TestEventDeliveredOnlyToSubscribedRoom verifies the topic routes the event:
// a subscriber to another room does not receive it.
func TestEventDeliveredOnlyToSubscribedRoom(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := context.Background()

	sender := newIntegrationAccount(t, env, "sender@example.com")
	roomA, err := env.rooms.CreateRoom(ctx, sender, "Room A")
	if err != nil {
		t.Fatalf("CreateRoom A: %v", err)
	}
	roomB, err := env.rooms.CreateRoom(ctx, sender, "Room B")
	if err != nil {
		t.Fatalf("CreateRoom B: %v", err)
	}

	hub := NewHub(Config{}, integrationLogger())
	subA := &fakeSubscriber{name: "a"}
	subB := &fakeSubscriber{name: "b"}
	hub.register(subA)
	hub.register(subB)
	_ = hub.subscribe(subA, "room:"+roomA.ID)
	_ = hub.subscribe(subB, "room:"+roomB.ID)

	d := NewDeliverer(env.store, nil, hub, Config{}, integrationLogger())
	if seq, err := env.store.LastSeq(ctx); err == nil {
		d.lastSeq = seq
	}

	if _, err := env.chat.Send(ctx, sender, chat.SendParams{
		RoomID: roomA.ID, ClientMessageID: intUUID(1), Content: "only A",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if err := d.drain(ctx); err != nil {
		t.Fatalf("drain: %v", err)
	}

	if got := len(subA.received()); got != 1 {
		t.Errorf("room A subscriber frames = %d, want 1", got)
	}
	if got := len(subB.received()); got != 0 {
		t.Errorf("room B subscriber frames = %d, want 0", got)
	}
}

// TestDelivererRedeliveryAfterRestart verifies a new deliverer created with a
// baseline before the event reads it back, which is the restart-resume path: a
// committed event is never lost from the log even if the process restarted.
func TestDelivererRedeliveryAfterRestart(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := context.Background()

	sender := newIntegrationAccount(t, env, "sender@example.com")
	room, err := env.rooms.CreateRoom(ctx, sender, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	baseline, err := env.store.LastSeq(ctx)
	if err != nil {
		t.Fatalf("LastSeq: %v", err)
	}

	if _, err := env.chat.Send(ctx, sender, chat.SendParams{
		RoomID: room.ID, ClientMessageID: intUUID(1), Content: "survives restart",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	// A fresh hub and deliverer, as after a restart, resuming from the baseline.
	hub := NewHub(Config{}, integrationLogger())
	sub := &fakeSubscriber{name: "reconnected"}
	hub.register(sub)
	if err := hub.subscribe(sub, "room:"+room.ID); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	d := NewDeliverer(env.store, nil, hub, Config{}, integrationLogger())
	d.lastSeq = baseline

	if err := d.drain(ctx); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if got := len(sub.received()); got != 1 {
		t.Fatalf("redelivered frames = %d, want 1", got)
	}
}

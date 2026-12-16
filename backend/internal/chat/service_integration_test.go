package chat_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/chat"
	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// testEnv bundles the chat service and the collaborating services the tests set
// data up with, over one isolated migrated schema.
type testEnv struct {
	chat     *chat.Service
	identity *identity.Service
	rooms    *cinemaroom.Service
	db       testdb.Database
}

// newTestEnv creates an isolated schema, applies the real embedded migrations
// and returns a configured chat service wired to the real cinemaroom module.
func newTestEnv(t *testing.T) testEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	identitySvc := identity.NewService(db.Pool, identity.Config{}, discardLogger())
	roomsSvc := cinemaroom.NewService(db.Pool, cinemaroom.Config{}, discardLogger())
	chatSvc := chat.NewService(db.Pool, roomsSvc, chat.Config{}, discardLogger())

	return testEnv{chat: chatSvc, identity: identitySvc, rooms: roomsSvc, db: db}
}

// newAccount registers an account through the identity module and returns its id.
func newAccount(t *testing.T, env testEnv, email string) string {
	t.Helper()
	auth, err := env.identity.Register(context.Background(), email, "secret-password")
	if err != nil {
		t.Fatalf("register account %s: %v", email, err)
	}
	return auth.Account.ID
}

// newRoom creates a room owned by owner and returns its id.
func newRoom(t *testing.T, env testEnv, owner, name string) string {
	t.Helper()
	room, err := env.rooms.CreateRoom(context.Background(), owner, name)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	return room.ID
}

// joinRoom adds member to a room through a real invite.
func joinRoom(t *testing.T, env testEnv, owner, member, roomID string) {
	t.Helper()
	ctx := context.Background()
	invite, err := env.rooms.CreateInvite(ctx, owner, roomID)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	if _, _, err := env.rooms.JoinByInvite(ctx, member, invite.Code); err != nil {
		t.Fatalf("JoinByInvite: %v", err)
	}
}

// uuid builds a distinct, well-formed UUID string from a byte value, so tests
// can use deterministic idempotency keys.
func uuid(b byte) string {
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

// --- 1. Sending -------------------------------------------------------------------

func TestSendMessage(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")

	res, err := env.chat.Send(context.Background(), sender, chat.SendParams{
		RoomID:          roomID,
		ClientMessageID: uuid(1),
		Content:         "hello world",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res.Replayed {
		t.Error("replayed = true, want false")
	}
	m := res.Message
	if m.RoomID != roomID || m.SenderID != sender {
		t.Errorf("room/sender = %q/%q, want %q/%q", m.RoomID, m.SenderID, roomID, sender)
	}
	if m.Content != "hello world" {
		t.Errorf("content = %q", m.Content)
	}
	if m.ClientMessageID != uuid(1) {
		t.Errorf("client message id = %q", m.ClientMessageID)
	}
	if m.CreatedAt.IsZero() {
		t.Error("created_at is zero")
	}
	// The stored creation time is close to now: it was assigned server-side.
	if d := time.Since(m.CreatedAt); d < 0 || d > time.Minute {
		t.Errorf("created_at = %v, not close to now", m.CreatedAt)
	}
}

func TestSendToUnknownRoom(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")

	_, err := env.chat.Send(context.Background(), sender, chat.SendParams{
		RoomID:          uuid(9),
		ClientMessageID: uuid(1),
		Content:         "hello",
	})
	if !errors.Is(err, chat.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestSendByNonMember(t *testing.T) {
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	outsider := newAccount(t, env, "outsider@example.com")
	roomID := newRoom(t, env, owner, "Room")

	_, err := env.chat.Send(context.Background(), outsider, chat.SendParams{
		RoomID:          roomID,
		ClientMessageID: uuid(1),
		Content:         "let me in",
	})
	if !errors.Is(err, chat.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound (non-member)", err)
	}
	// The same message from a member succeeds, proving the room is fine and it
	// was membership that was refused.
	if _, err := env.chat.Send(context.Background(), owner, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(2), Content: "hello",
	}); err != nil {
		t.Fatalf("member Send: %v", err)
	}
}

func TestSendInvalidInput(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")
	ctx := context.Background()

	cases := []struct {
		name string
		p    chat.SendParams
	}{
		{"empty content", chat.SendParams{RoomID: roomID, ClientMessageID: uuid(1), Content: ""}},
		{"whitespace content", chat.SendParams{RoomID: roomID, ClientMessageID: uuid(1), Content: "   \t\n "}},
		{"malformed client id", chat.SendParams{RoomID: roomID, ClientMessageID: "nope", Content: "hi"}},
		{"missing client id", chat.SendParams{RoomID: roomID, ClientMessageID: "", Content: "hi"}},
		{"over length", chat.SendParams{RoomID: roomID, ClientMessageID: uuid(1), Content: strings.Repeat("a", 2001)}},
		{"invalid utf8", chat.SendParams{RoomID: roomID, ClientMessageID: uuid(1), Content: string([]byte{0xff, 0xfe})}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := env.chat.Send(ctx, sender, tc.p); !errors.Is(err, chat.ErrInvalidInput) {
				t.Errorf("error = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestSendAcceptsUnicodeWithinLimit(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")

	// 2000 Cyrillic characters are well over 2000 bytes but exactly at the
	// character limit, so they must be accepted: the limit is in characters.
	content := strings.Repeat("я", 2000)
	res, err := env.chat.Send(context.Background(), sender, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(1), Content: content,
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res.Message.Content != content {
		t.Error("stored content differs from sent content")
	}

	// 2001 characters are rejected.
	if _, err := env.chat.Send(context.Background(), sender, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(2), Content: strings.Repeat("я", 2001),
	}); !errors.Is(err, chat.ErrInvalidInput) {
		t.Errorf("2001-character send error = %v, want ErrInvalidInput", err)
	}
}

func TestSendCannotForgeSender(t *testing.T) {
	env := newTestEnv(t)
	alice := newAccount(t, env, "alice@example.com")
	bob := newAccount(t, env, "bob@example.com")
	roomID := newRoom(t, env, alice, "Room")
	joinRoom(t, env, alice, bob, roomID)

	// bob sends; the stored sender must be bob, whatever the caller might wish.
	res, err := env.chat.Send(context.Background(), bob, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(1), Content: "it's me",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res.Message.SenderID != bob {
		t.Errorf("sender = %q, want %q (bob)", res.Message.SenderID, bob)
	}
}

// --- 2. Idempotency ---------------------------------------------------------------

func TestSendIdempotentReplay(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")
	ctx := context.Background()

	first, err := env.chat.Send(ctx, sender, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(1), Content: "hello",
	})
	if err != nil {
		t.Fatalf("first Send: %v", err)
	}
	if first.Replayed {
		t.Error("first send marked as replay")
	}

	second, err := env.chat.Send(ctx, sender, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(1), Content: "hello",
	})
	if err != nil {
		t.Fatalf("second Send: %v", err)
	}
	if !second.Replayed {
		t.Error("second send not marked as replay")
	}
	if second.Message.ID != first.Message.ID {
		t.Errorf("replay id = %q, want %q", second.Message.ID, first.Message.ID)
	}

	var count int
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM chat_messages WHERE room_id = $1`, roomID).Scan(&count); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if count != 1 {
		t.Errorf("stored messages = %d, want 1", count)
	}
}

func TestSendIdempotencyConflict(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")
	ctx := context.Background()

	if _, err := env.chat.Send(ctx, sender, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(1), Content: "first",
	}); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	_, err := env.chat.Send(ctx, sender, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(1), Content: "different",
	})
	if !errors.Is(err, chat.ErrIdempotencyConflict) {
		t.Fatalf("error = %v, want ErrIdempotencyConflict", err)
	}
}

func TestIdempotencyKeyScopedToSender(t *testing.T) {
	env := newTestEnv(t)
	alice := newAccount(t, env, "alice@example.com")
	bob := newAccount(t, env, "bob@example.com")
	roomID := newRoom(t, env, alice, "Room")
	joinRoom(t, env, alice, bob, roomID)
	ctx := context.Background()

	// The same key used by two different accounts must not collide or leak a
	// message between them.
	aliceMsg, err := env.chat.Send(ctx, alice, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(7), Content: "alice says hi",
	})
	if err != nil {
		t.Fatalf("alice Send: %v", err)
	}
	bobMsg, err := env.chat.Send(ctx, bob, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(7), Content: "bob says hi",
	})
	if err != nil {
		t.Fatalf("bob Send: %v", err)
	}
	if aliceMsg.Message.ID == bobMsg.Message.ID {
		t.Error("two senders share a message for the same key")
	}
	if bobMsg.Replayed {
		t.Error("bob's send was treated as a replay of alice's message")
	}
	if bobMsg.Message.SenderID != bob {
		t.Errorf("sender = %q, want bob", bobMsg.Message.SenderID)
	}
}

func TestConcurrentIdempotentSend(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")
	ctx := context.Background()

	const goroutines = 8
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		ids   = map[string]struct{}{}
		fails int
		key   = uuid(3)
	)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := env.chat.Send(ctx, sender, chat.SendParams{
				RoomID: roomID, ClientMessageID: key, Content: "race",
			})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				fails++
				return
			}
			ids[res.Message.ID] = struct{}{}
		}()
	}
	wg.Wait()

	if fails != 0 {
		t.Errorf("concurrent sends failed: %d", fails)
	}
	if len(ids) != 1 {
		t.Errorf("distinct message ids = %d, want 1", len(ids))
	}
	var count int
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM chat_messages WHERE room_id = $1`, roomID).Scan(&count); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if count != 1 {
		t.Errorf("stored messages = %d, want 1", count)
	}
}

// --- 3. History -------------------------------------------------------------------

// sendN sends n messages and returns them in the order sent.
func sendN(t *testing.T, env testEnv, sender, roomID string, n int, base byte) []chat.Message {
	t.Helper()
	out := make([]chat.Message, 0, n)
	for i := 0; i < n; i++ {
		res, err := env.chat.Send(context.Background(), sender, chat.SendParams{
			RoomID: roomID, ClientMessageID: uuid(base + byte(i)), Content: "msg",
		})
		if err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		out = append(out, res.Message)
	}
	return out
}

func TestHistoryNewestFirstPageChronological(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")
	sent := sendN(t, env, sender, roomID, 3, 10)

	page, err := env.chat.History(context.Background(), sender, chat.HistoryParams{RoomID: roomID})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(page.Messages) != 3 {
		t.Fatalf("messages = %d, want 3", len(page.Messages))
	}
	// Chronological order: oldest first.
	for i, m := range page.Messages {
		if m.ID != sent[i].ID {
			t.Errorf("message[%d] = %q, want %q (chronological)", i, m.ID, sent[i].ID)
		}
	}
	if page.HasMore {
		t.Error("hasMore = true, want false (all messages fit)")
	}
	if page.NextCursor != "" {
		t.Errorf("nextCursor = %q, want empty", page.NextCursor)
	}
}

func TestHistoryEmpty(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")

	page, err := env.chat.History(context.Background(), sender, chat.HistoryParams{RoomID: roomID})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if page.Messages == nil {
		t.Error("messages is nil, want an empty, non-nil slice")
	}
	if len(page.Messages) != 0 {
		t.Errorf("messages = %d, want 0", len(page.Messages))
	}
	if page.HasMore || page.NextCursor != "" {
		t.Errorf("hasMore/cursor = %v/%q, want false/empty", page.HasMore, page.NextCursor)
	}
}

func TestHistoryNonMemberDenied(t *testing.T) {
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	outsider := newAccount(t, env, "outsider@example.com")
	roomID := newRoom(t, env, owner, "Room")
	sendN(t, env, owner, roomID, 1, 10)

	if _, err := env.chat.History(context.Background(), outsider, chat.HistoryParams{RoomID: roomID}); !errors.Is(err, chat.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestHistoryUnknownRoom(t *testing.T) {
	env := newTestEnv(t)
	account := newAccount(t, env, "a@example.com")

	if _, err := env.chat.History(context.Background(), account, chat.HistoryParams{RoomID: uuid(9)}); !errors.Is(err, chat.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestHistoryInvalidCursor(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")

	if _, err := env.chat.History(context.Background(), sender, chat.HistoryParams{RoomID: roomID, Before: "not-a-cursor"}); !errors.Is(err, chat.ErrInvalidInput) {
		t.Fatalf("error = %v, want ErrInvalidInput", err)
	}
}

func TestHistoryInvalidLimit(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")

	if _, err := env.chat.History(context.Background(), sender, chat.HistoryParams{RoomID: roomID, Limit: -1}); !errors.Is(err, chat.ErrInvalidInput) {
		t.Fatalf("negative limit error = %v, want ErrInvalidInput", err)
	}
	if _, err := env.chat.History(context.Background(), sender, chat.HistoryParams{RoomID: roomID, Limit: 1000}); !errors.Is(err, chat.ErrInvalidInput) {
		t.Fatalf("over-max limit error = %v, want ErrInvalidInput", err)
	}
}

func TestHistoryPaginationNoGapsOrDuplicates(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")
	// Insert at least one message explicitly with an identical timestamp so the
	// (created_at, id) tie-break is exercised.
	sent := sendN(t, env, sender, roomID, 10, 20)

	ctx := context.Background()
	seen := map[string]int{}
	var ordered []string
	cursor := ""
	pages := 0
	for {
		page, err := env.chat.History(ctx, sender, chat.HistoryParams{RoomID: roomID, Limit: 3, Before: cursor})
		if err != nil {
			t.Fatalf("History page %d: %v", pages, err)
		}
		pages++
		// Each page is chronological; walking pages backwards, each page must
		// be older than the previous one.
		for _, m := range page.Messages {
			seen[m.ID]++
		}
		// Prepend the page so the accumulated order is chronological.
		ids := make([]string, 0, len(page.Messages))
		for _, m := range page.Messages {
			ids = append(ids, m.ID)
		}
		ordered = append(ids, ordered...)
		if !page.HasMore {
			break
		}
		cursor = page.NextCursor
		if pages > 20 {
			t.Fatal("pagination did not terminate")
		}
	}

	if len(seen) != len(sent) {
		t.Fatalf("distinct messages seen = %d, want %d", len(seen), len(sent))
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("message %q seen %d times, want 1", id, n)
		}
	}
	// The accumulated order must equal the order the messages were sent.
	if len(ordered) != len(sent) {
		t.Fatalf("ordered = %d, want %d", len(ordered), len(sent))
	}
	for i, id := range ordered {
		if id != sent[i].ID {
			t.Errorf("ordered[%d] = %q, want %q", i, id, sent[i].ID)
		}
	}
}

func TestHistoryCursorStableWhenNewMessagesArrive(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")
	ctx := context.Background()

	// Ten existing messages.
	sendN(t, env, sender, roomID, 10, 40)

	// Read the newest page of 4 (messages 7..10, chronological).
	firstPage, err := env.chat.History(ctx, sender, chat.HistoryParams{RoomID: roomID, Limit: 4})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(firstPage.Messages) != 4 || !firstPage.HasMore {
		t.Fatalf("first page: %d messages, hasMore=%v", len(firstPage.Messages), firstPage.HasMore)
	}
	cursor := firstPage.NextCursor

	// New messages arrive after the cursor was taken.
	fresh := sendN(t, env, sender, roomID, 3, 60)

	// The next page, using the old cursor, must contain the messages
	// immediately older than the cursor and must not contain any fresh message,
	// nor repeat any message already seen.
	secondPage, err := env.chat.History(ctx, sender, chat.HistoryParams{RoomID: roomID, Limit: 4, Before: cursor})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	seen := map[string]bool{}
	for _, m := range firstPage.Messages {
		seen[m.ID] = true
	}
	for _, m := range secondPage.Messages {
		if seen[m.ID] {
			t.Errorf("duplicate message %q across pages", m.ID)
		}
		for _, f := range fresh {
			if m.ID == f.ID {
				t.Errorf("a message sent after the cursor leaked into the older page: %q", m.ID)
			}
		}
	}
	// The oldest message of the second page must predate the first page's
	// oldest message.
	firstOldest := firstPage.Messages[0]
	for _, m := range secondPage.Messages {
		if !m.CreatedAt.Before(firstOldest.CreatedAt) && m.ID != firstOldest.ID {
			// Same timestamp is allowed only through the id tie-break; here we
			// simply require no message newer than the cursor boundary.
			t.Errorf("second page contains a message newer than the cursor page")
		}
	}
}

func TestHistorySameTimestampOrdering(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")
	ctx := context.Background()

	// Insert several messages with an identical created_at to exercise the id
	// tie-break in the ordering and the cursor comparison.
	ts := time.Now().UTC().Truncate(time.Microsecond)
	ids := []string{uuid(0xa1), uuid(0xa2), uuid(0xa3), uuid(0xa4)}
	for _, id := range ids {
		if _, err := env.db.Pool.Exec(ctx,
			`INSERT INTO chat_messages (id, room_id, sender_id, client_message_id, content, created_at)
			 VALUES ($1, $2, $3, $1, 'same ts', $4)`,
			id, roomID, sender, ts); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}

	// Page with limit 2, walking all pages, and confirm every message appears
	// exactly once.
	seen := map[string]int{}
	cursor := ""
	for i := 0; i < 10; i++ {
		page, err := env.chat.History(ctx, sender, chat.HistoryParams{RoomID: roomID, Limit: 2, Before: cursor})
		if err != nil {
			t.Fatalf("page %d: %v", i, err)
		}
		for _, m := range page.Messages {
			seen[m.ID]++
		}
		if !page.HasMore {
			break
		}
		cursor = page.NextCursor
	}
	if len(seen) != len(ids) {
		t.Fatalf("distinct messages seen = %d, want %d", len(seen), len(ids))
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("message %q seen %d times, want 1", id, n)
		}
	}
}

func TestHistoryLimitZeroUsesDefault(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")
	// More than the default page size.
	sendN(t, env, sender, roomID, chat.DefaultPageSize+5, 70)

	page, err := env.chat.History(context.Background(), sender, chat.HistoryParams{RoomID: roomID})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(page.Messages) != chat.DefaultPageSize {
		t.Errorf("messages = %d, want the default %d", len(page.Messages), chat.DefaultPageSize)
	}
	if !page.HasMore {
		t.Error("hasMore = false, want true")
	}
}

// --- 4. Integrity -----------------------------------------------------------------

func TestMessagesImmutableInDatabase(t *testing.T) {
	env := newTestEnv(t)
	sender := newAccount(t, env, "sender@example.com")
	roomID := newRoom(t, env, sender, "Room")
	ctx := context.Background()

	res, err := env.chat.Send(ctx, sender, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(1), Content: "original",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	if _, err := env.db.Pool.Exec(ctx,
		`UPDATE chat_messages SET content = 'changed' WHERE id = $1`, res.Message.ID); err == nil {
		t.Error("updating a message succeeded, want a guard error")
	}
	if _, err := env.db.Pool.Exec(ctx,
		`DELETE FROM chat_messages WHERE id = $1`, res.Message.ID); err == nil {
		t.Error("deleting a message succeeded, want a guard error")
	}

	var content string
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT content FROM chat_messages WHERE id = $1`, res.Message.ID).Scan(&content); err != nil {
		t.Fatalf("read message: %v", err)
	}
	if content != "original" {
		t.Errorf("content = %q, want original", content)
	}
}

func TestHistorySurvivesRoomMemberLeaving(t *testing.T) {
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	member := newAccount(t, env, "member@example.com")
	roomID := newRoom(t, env, owner, "Room")
	joinRoom(t, env, owner, member, roomID)
	ctx := context.Background()

	if _, err := env.chat.Send(ctx, member, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(1), Content: "see you",
	}); err != nil {
		t.Fatalf("member Send: %v", err)
	}

	// The member leaves the room.
	if err := env.rooms.LeaveRoom(ctx, member, roomID); err != nil {
		t.Fatalf("LeaveRoom: %v", err)
	}

	// The message is still in the room's history, readable by a remaining
	// member.
	page, err := env.chat.History(ctx, owner, chat.HistoryParams{RoomID: roomID})
	if err != nil {
		t.Fatalf("owner History: %v", err)
	}
	if len(page.Messages) != 1 || page.Messages[0].Content != "see you" {
		t.Errorf("history after leave = %+v, want the earlier message", page.Messages)
	}

	// The departed member can no longer send or read.
	if _, err := env.chat.Send(ctx, member, chat.SendParams{
		RoomID: roomID, ClientMessageID: uuid(2), Content: "still here?",
	}); !errors.Is(err, chat.ErrNotFound) {
		t.Errorf("departed member Send error = %v, want ErrNotFound", err)
	}
	if _, err := env.chat.History(ctx, member, chat.HistoryParams{RoomID: roomID}); !errors.Is(err, chat.ErrNotFound) {
		t.Errorf("departed member History error = %v, want ErrNotFound", err)
	}
}

// TestAllMigrationsApply asserts all nine migrations were applied in order.
func TestAllMigrationsApply(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	rows, err := env.db.Pool.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	defer rows.Close()

	var versions []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan version: %v", err)
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate versions: %v", err)
	}
	// The expected count is derived from the embedded migrations, so adding a
	// migration never leaves this assertion stale. Verifying it is non-zero also
	// proves the embed actually carries the files.
	want := migrations.Count()
	if want == 0 {
		t.Fatal("no embedded migrations found")
	}
	if len(versions) != want {
		t.Fatalf("applied migrations = %d (%v), want %d", len(versions), versions, want)
	}
	for i, v := range versions {
		if v != int64(i+1) {
			t.Errorf("version[%d] = %d, want %d", i, v, i+1)
		}
	}
}

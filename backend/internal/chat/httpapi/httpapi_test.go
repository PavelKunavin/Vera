package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/chat"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// fakeChat is a controllable fake of the Chat interface.
type fakeChat struct {
	sendFn    func(ctx context.Context, senderID string, p chat.SendParams) (chat.SendResult, error)
	historyFn func(ctx context.Context, accountID string, p chat.HistoryParams) (chat.HistoryPage, error)
}

func (f fakeChat) Send(ctx context.Context, senderID string, p chat.SendParams) (chat.SendResult, error) {
	return f.sendFn(ctx, senderID, p)
}

func (f fakeChat) History(ctx context.Context, accountID string, p chat.HistoryParams) (chat.HistoryPage, error) {
	return f.historyFn(ctx, accountID, p)
}

// fakeAuth accepts the token "token-abc" as account acc-1.
type fakeAuth struct{}

func (fakeAuth) Authenticate(_ context.Context, token string) (identity.Account, error) {
	if token == "token-abc" {
		return identity.Account{ID: "acc-1", Email: "user@example.com"}, nil
	}
	return identity.Account{}, identity.ErrInvalidToken
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// noopChat returns a fake whose methods fail the test if called; individual
// tests override just the method they exercise.
func noopChat(t *testing.T) *fakeChat {
	t.Helper()
	fail := func(name string) {
		t.Fatalf("unexpected call to %s", name)
	}
	return &fakeChat{
		sendFn: func(context.Context, string, chat.SendParams) (chat.SendResult, error) {
			fail("Send")
			return chat.SendResult{}, nil
		},
		historyFn: func(context.Context, string, chat.HistoryParams) (chat.HistoryPage, error) {
			fail("History")
			return chat.HistoryPage{}, nil
		},
	}
}

func newTestServer(service Chat) *http.ServeMux {
	mux := http.NewServeMux()
	New(service, fakeAuth{}, discardLogger()).RegisterRoutes(mux)
	return mux
}

func do(t *testing.T, mux *http.ServeMux, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var resp errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode error envelope: %v (body: %s)", err, rec.Body.String())
	}
	return resp.Error.Code
}

func sampleMessage() chat.Message {
	return chat.Message{
		ID:              "11111111-1111-1111-1111-111111111111",
		RoomID:          "22222222-2222-2222-2222-222222222222",
		SenderID:        "acc-1",
		ClientMessageID: "33333333-3333-3333-3333-333333333333",
		Content:         "hello",
		CreatedAt:       time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
	}
}

func TestRequiresAuth(t *testing.T) {
	mux := newTestServer(noopChat(t))

	rec := do(t, mux, http.MethodGet, "/cinema-rooms/22222222-2222-2222-2222-222222222222/messages", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if code := errorCode(t, rec); code != "unauthorized" {
		t.Errorf("code = %q, want unauthorized", code)
	}

	rec = do(t, mux, http.MethodPost, "/cinema-rooms/22222222-2222-2222-2222-222222222222/messages",
		`{"clientMessageId":"33333333-3333-3333-3333-333333333333","content":"hi"}`, "wrong")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestSendSuccess(t *testing.T) {
	fake := noopChat(t)
	fake.sendFn = func(_ context.Context, senderID string, p chat.SendParams) (chat.SendResult, error) {
		// The sender must come from the authenticated context, not the body.
		if senderID != "acc-1" {
			t.Errorf("senderID = %q, want acc-1", senderID)
		}
		if p.RoomID != "room-x" || p.Content != "hello" {
			t.Errorf("params = %+v, want room-x/hello", p)
		}
		if p.ClientMessageID != "33333333-3333-3333-3333-333333333333" {
			t.Errorf("clientMessageId = %q", p.ClientMessageID)
		}
		return chat.SendResult{Message: sampleMessage()}, nil
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost, "/cinema-rooms/room-x/messages",
		`{"clientMessageId":"33333333-3333-3333-3333-333333333333","content":"hello"}`, "token-abc")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp sendMessageResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Message.ID != sampleMessage().ID {
		t.Errorf("id = %q, want %q", resp.Message.ID, sampleMessage().ID)
	}
	if resp.Replayed {
		t.Error("replayed = true, want false on a first send")
	}
}

func TestSendReplayReturns200(t *testing.T) {
	fake := noopChat(t)
	fake.sendFn = func(context.Context, string, chat.SendParams) (chat.SendResult, error) {
		return chat.SendResult{Message: sampleMessage(), Replayed: true}, nil
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost, "/cinema-rooms/room-x/messages",
		`{"clientMessageId":"33333333-3333-3333-3333-333333333333","content":"hello"}`, "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for a replay", rec.Code)
	}
	var resp sendMessageResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Replayed {
		t.Error("replayed = false, want true")
	}
}

func TestSendMapsErrors(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not found", chat.ErrNotFound, http.StatusNotFound, "not_found"},
		{"invalid input", chat.ErrInvalidInput, http.StatusBadRequest, "invalid_input"},
		{"conflict", chat.ErrIdempotencyConflict, http.StatusConflict, "idempotency_conflict"},
		{"unknown", errors.New("boom"), http.StatusInternalServerError, "internal_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := noopChat(t)
			fake.sendFn = func(context.Context, string, chat.SendParams) (chat.SendResult, error) {
				return chat.SendResult{}, tc.err
			}
			mux := newTestServer(fake)

			rec := do(t, mux, http.MethodPost, "/cinema-rooms/room-x/messages",
				`{"clientMessageId":"33333333-3333-3333-3333-333333333333","content":"hi"}`, "token-abc")
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.status, rec.Body.String())
			}
			if code := errorCode(t, rec); code != tc.code {
				t.Errorf("code = %q, want %q", code, tc.code)
			}
		})
	}
}

func TestSendInvalidJSON(t *testing.T) {
	mux := newTestServer(noopChat(t))

	rec := do(t, mux, http.MethodPost, "/cinema-rooms/room-x/messages", `{"content":`, "token-abc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_json" {
		t.Errorf("code = %q, want invalid_json", code)
	}
}

func TestSendRejectsUnknownField(t *testing.T) {
	mux := newTestServer(noopChat(t))

	// A client must not be able to smuggle a sender id: the field is rejected.
	rec := do(t, mux, http.MethodPost, "/cinema-rooms/room-x/messages",
		`{"clientMessageId":"33333333-3333-3333-3333-333333333333","content":"hi","senderId":"someone-else"}`,
		"token-abc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an unknown field", rec.Code)
	}
}

func TestHistorySuccess(t *testing.T) {
	fake := noopChat(t)
	fake.historyFn = func(_ context.Context, accountID string, p chat.HistoryParams) (chat.HistoryPage, error) {
		if accountID != "acc-1" {
			t.Errorf("accountID = %q, want acc-1", accountID)
		}
		if p.RoomID != "room-x" || p.Before != "cur" || p.Limit != 10 {
			t.Errorf("params = %+v, want room-x/cur/10", p)
		}
		older := sampleMessage()
		older.ID = "44444444-4444-4444-4444-444444444444"
		return chat.HistoryPage{
			Messages:   []chat.Message{sampleMessage(), older},
			NextCursor: "next-cursor",
			HasMore:    true,
		}, nil
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodGet, "/cinema-rooms/room-x/messages?limit=10&before=cur", "", "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp historyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(resp.Messages))
	}
	if resp.Messages[0].ID != sampleMessage().ID {
		t.Errorf("first message id = %q, want %q", resp.Messages[0].ID, sampleMessage().ID)
	}
	if resp.NextCursor != "next-cursor" || !resp.HasMore {
		t.Errorf("cursor/hasMore = %q/%v, want next-cursor/true", resp.NextCursor, resp.HasMore)
	}
}

func TestHistoryEmptyReturnsEmptyArray(t *testing.T) {
	fake := noopChat(t)
	fake.historyFn = func(context.Context, string, chat.HistoryParams) (chat.HistoryPage, error) {
		return chat.HistoryPage{Messages: nil}, nil
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodGet, "/cinema-rooms/room-x/messages", "", "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	// An empty history must serialise as [], never null.
	if !strings.Contains(rec.Body.String(), `"messages":[]`) {
		t.Errorf("body = %s, want messages:[]", rec.Body.String())
	}
}

func TestHistoryInvalidLimit(t *testing.T) {
	mux := newTestServer(noopChat(t))

	rec := do(t, mux, http.MethodGet, "/cinema-rooms/room-x/messages?limit=-1", "", "token-abc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_query" {
		t.Errorf("code = %q, want invalid_query", code)
	}
}

func TestHistoryNotFoundHidesRoom(t *testing.T) {
	fake := noopChat(t)
	fake.historyFn = func(context.Context, string, chat.HistoryParams) (chat.HistoryPage, error) {
		return chat.HistoryPage{}, chat.ErrNotFound
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodGet, "/cinema-rooms/room-x/messages", "", "token-abc")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "not_found" {
		t.Errorf("code = %q, want not_found", code)
	}
}

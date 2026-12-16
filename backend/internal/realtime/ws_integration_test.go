package realtime

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

const (
	roomA    = "11111111-1111-1111-1111-111111111111"
	roomB    = "22222222-2222-2222-2222-222222222222"
	sessionX = "33333333-3333-3333-3333-333333333333"
)

// fakeAuth authenticates a small fixed set of tokens.
type fakeAuth struct{}

func (fakeAuth) Authenticate(_ context.Context, token string) (identity.Account, error) {
	switch token {
	case "member-token":
		return identity.Account{ID: "acc-member"}, nil
	case "outsider-token":
		return identity.Account{ID: "acc-outsider"}, nil
	default:
		return identity.Account{}, identity.ErrInvalidToken
	}
}

// fakeCinemaRooms grants roomA to acc-member and denies everything else.
type fakeCinemaRooms struct{}

func (fakeCinemaRooms) GetRoom(_ context.Context, accountID, roomID string) (cinemaroom.RoomDetails, error) {
	if accountID == "acc-member" && roomID == roomA {
		return cinemaroom.RoomDetails{Room: cinemaroom.Room{ID: roomID}}, nil
	}
	return cinemaroom.RoomDetails{}, cinemaroom.ErrNotFound
}

// fakeViewing grants sessionX to acc-member and denies everything else.
type fakeViewing struct{}

func (fakeViewing) GetSession(_ context.Context, accountID, sessionID string) (viewing.SessionDetails, error) {
	if accountID == "acc-member" && sessionID == sessionX {
		return viewing.SessionDetails{Session: viewing.Session{ID: sessionID}}, nil
	}
	return viewing.SessionDetails{}, viewing.ErrNotFound
}

// newWSEnv builds a realtime server on fakes and returns an httptest server plus
// the realtime server (for hub assertions).
func newWSEnv(t *testing.T, cfg Config) (*httptest.Server, *Server) {
	t.Helper()

	access := NewModuleAccess(fakeCinemaRooms{}, fakeViewing{})
	srv := NewServer(fakeAuth{}, access, cfg, discardLogger())

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	t.Cleanup(srv.CloseAll)

	return ts, srv
}

// dial opens a WebSocket to the test server with the given bearer token.
func dial(t *testing.T, ts *httptest.Server, token string) *websocket.Conn {
	t.Helper()

	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/realtime"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	header := http.Header{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}

	c, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		if resp != nil {
			t.Fatalf("dial: %v (status %d)", err, resp.StatusCode)
		}
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close(websocket.StatusNormalClosure, "test done") })
	return c
}

// readFrame reads one text frame and decodes it into a generic map.
func readFrame(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	typ, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("frame type = %v, want text", typ)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode frame %q: %v", data, err)
	}
	return m
}

// sendFrame writes a raw text frame.
func sendFrame(t *testing.T, c *websocket.Conn, body string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, []byte(body)); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

// expectConnected reads and validates the initial connected frame.
func expectConnected(t *testing.T, c *websocket.Conn) {
	t.Helper()
	msg := readFrame(t, c)
	if msg["type"] != serverConnected {
		t.Fatalf("first frame type = %v, want %v", msg["type"], serverConnected)
	}
	if id, _ := msg["connectionId"].(string); id == "" {
		t.Errorf("connected frame has no connectionId: %v", msg)
	}
}

// subscribe sends a subscribe and returns the ack/error frame.
func subscribe(t *testing.T, c *websocket.Conn, channel string) map[string]any {
	t.Helper()
	sendFrame(t, c, `{"type":"subscribe","channel":"`+channel+`"}`)
	return readFrame(t, c)
}

// errorCode extracts the error code from a frame, or "" if the frame is not an
// error frame.
func errorCode(frame map[string]any) string {
	obj, _ := frame["error"].(map[string]any)
	code, _ := obj["code"].(string)
	return code
}

func TestWSRequiresAuth(t *testing.T) {
	ts, _ := newWSEnv(t, Config{})

	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/realtime"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// No token.
	_, resp, err := websocket.Dial(ctx, url, nil)
	if err == nil {
		t.Fatal("dial without a token succeeded, want failure")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated dial status = %v, want 401", resp)
	}

	// Bad token.
	header := http.Header{}
	header.Set("Authorization", "Bearer nope")
	_, resp, err = websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: header})
	if err == nil {
		t.Fatal("dial with a bad token succeeded, want failure")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad-token dial status = %v, want 401", resp)
	}
}

func TestWSConnectedAndSubscribe(t *testing.T) {
	ts, srv := newWSEnv(t, Config{})
	c := dial(t, ts, "member-token")
	expectConnected(t, c)

	frame := subscribe(t, c, "room:"+roomA)
	if frame["type"] != serverAck || frame["action"] != clientSubscribe {
		t.Fatalf("subscribe response = %v, want an ack", frame)
	}
	if frame["channel"] != "room:"+roomA {
		t.Errorf("ack channel = %v", frame["channel"])
	}
	waitFor(t, func() bool { return srv.hub.SubscriberCount("room:"+roomA) == 1 })
}

func TestWSSubscribeDeniedIsNotFound(t *testing.T) {
	ts, _ := newWSEnv(t, Config{})

	// The outsider may not subscribe to roomA even though it exists.
	c := dial(t, ts, "outsider-token")
	expectConnected(t, c)

	frame := subscribe(t, c, "room:"+roomA)
	if frame["type"] != serverError {
		t.Fatalf("response = %v, want an error frame", frame)
	}
	if code := errorCode(frame); code != codeNotFound {
		t.Errorf("error code = %v, want %v", code, codeNotFound)
	}

	// A non-existent room yields the same code, so existence is not disclosed.
	frame = subscribe(t, c, "room:"+roomB)
	if code := errorCode(frame); code != codeNotFound {
		t.Errorf("missing-room error code = %v, want %v", code, codeNotFound)
	}
}

func TestWSSubscribeInvalidChannel(t *testing.T) {
	ts, _ := newWSEnv(t, Config{})
	c := dial(t, ts, "member-token")
	expectConnected(t, c)

	for _, bad := range []string{"nonsense", "room:not-a-uuid", "topic:" + roomA} {
		frame := subscribe(t, c, bad)
		if frame["type"] != serverError {
			t.Fatalf("channel %q response = %v, want error", bad, frame)
		}
		if code := errorCode(frame); code != codeInvalidChannel {
			t.Errorf("channel %q error code = %v, want %v", bad, code, codeInvalidChannel)
		}
	}
}

func TestWSInvalidJSONAndUnknownType(t *testing.T) {
	ts, _ := newWSEnv(t, Config{})
	c := dial(t, ts, "member-token")
	expectConnected(t, c)

	sendFrame(t, c, `{not json`)
	frame := readFrame(t, c)
	if frame["type"] != serverError || errorCode(frame) != codeInvalidJSON {
		t.Errorf("invalid JSON frame = %v, want %v error", frame, codeInvalidJSON)
	}

	sendFrame(t, c, `{"type":"launch-missiles"}`)
	frame = readFrame(t, c)
	if frame["type"] != serverError || errorCode(frame) != codeInvalidType {
		t.Errorf("unknown type frame = %v, want %v error", frame, codeInvalidType)
	}
}

func TestWSUnsubscribe(t *testing.T) {
	ts, srv := newWSEnv(t, Config{})
	c := dial(t, ts, "member-token")
	expectConnected(t, c)

	if frame := subscribe(t, c, "room:"+roomA); frame["type"] != serverAck {
		t.Fatalf("subscribe = %v", frame)
	}
	waitFor(t, func() bool { return srv.hub.SubscriberCount("room:"+roomA) == 1 })

	sendFrame(t, c, `{"type":"unsubscribe","channel":"room:`+roomA+`"}`)
	frame := readFrame(t, c)
	if frame["type"] != serverAck || frame["action"] != clientUnsubscribe {
		t.Fatalf("unsubscribe response = %v, want an ack", frame)
	}
	waitFor(t, func() bool { return srv.hub.SubscriberCount("room:"+roomA) == 0 })

	// Unsubscribing again is still acknowledged (idempotent).
	sendFrame(t, c, `{"type":"unsubscribe","channel":"room:`+roomA+`"}`)
	frame = readFrame(t, c)
	if frame["type"] != serverAck {
		t.Fatalf("second unsubscribe response = %v, want an ack", frame)
	}
}

func TestWSMultipleSubscriptionsOneConnection(t *testing.T) {
	ts, srv := newWSEnv(t, Config{})
	c := dial(t, ts, "member-token")
	expectConnected(t, c)

	for _, ch := range []string{"room:" + roomA, "session:" + sessionX} {
		if frame := subscribe(t, c, ch); frame["type"] != serverAck {
			t.Fatalf("subscribe %s = %v", ch, frame)
		}
	}
	waitFor(t, func() bool {
		return srv.hub.SubscriberCount("room:"+roomA) == 1 && srv.hub.SubscriberCount("session:"+sessionX) == 1
	})
}

func TestWSSubscribeLimit(t *testing.T) {
	ts, _ := newWSEnv(t, Config{MaxSubscriptionsPerConnection: 1})
	c := dial(t, ts, "member-token")
	expectConnected(t, c)

	if frame := subscribe(t, c, "room:"+roomA); frame["type"] != serverAck {
		t.Fatalf("first subscribe = %v", frame)
	}
	frame := subscribe(t, c, "session:"+sessionX)
	if frame["type"] != serverError || errorCode(frame) != codeTooManySubscriptions {
		t.Fatalf("second subscribe = %v, want %v", frame, codeTooManySubscriptions)
	}
}

func TestWSControlRateLimit(t *testing.T) {
	ts, _ := newWSEnv(t, Config{
		ControlRatePerSecond: 1,
		ControlBurst:         2,
	})
	c := dial(t, ts, "member-token")
	expectConnected(t, c)

	// Burst two are allowed, then the limiter rejects until the bucket refills.
	sawRateLimited := false
	for i := 0; i < 6; i++ {
		sendFrame(t, c, `{"type":"unsubscribe","channel":"room:`+roomA+`"}`)
		frame := readFrame(t, c)
		if frame["type"] == serverError && errorCode(frame) == codeRateLimited {
			sawRateLimited = true
		}
	}
	if !sawRateLimited {
		t.Error("control rate limit never triggered, want at least one rate_limited error")
	}
}

func TestWSBroadcastDelivery(t *testing.T) {
	ts, srv := newWSEnv(t, Config{})

	c := dial(t, ts, "member-token")
	expectConnected(t, c)
	if frame := subscribe(t, c, "room:"+roomA); frame["type"] != serverAck {
		t.Fatalf("subscribe = %v", frame)
	}
	waitFor(t, func() bool { return srv.hub.SubscriberCount("room:"+roomA) == 1 })

	srv.hub.Broadcast("room:"+roomA, Event{
		ID:        "evt-1",
		Type:      "chat.message.created",
		Channel:   "room:" + roomA,
		CreatedAt: time.Now().UTC(),
		Payload:   json.RawMessage(`{"content":"hi"}`),
	})

	frame := readFrame(t, c)
	if frame["type"] != serverEvent {
		t.Fatalf("frame = %v, want event", frame)
	}
	ev, _ := frame["event"].(map[string]any)
	if ev["id"] != "evt-1" || ev["type"] != "chat.message.created" {
		t.Errorf("event = %v", ev)
	}
	payload, _ := ev["payload"].(map[string]any)
	if payload["content"] != "hi" {
		t.Errorf("payload = %v, want content hi", payload)
	}
}

func TestWSBroadcastNotDeliveredToOtherChannel(t *testing.T) {
	ts, srv := newWSEnv(t, Config{})

	c := dial(t, ts, "member-token")
	expectConnected(t, c)
	if frame := subscribe(t, c, "room:"+roomA); frame["type"] != serverAck {
		t.Fatalf("subscribe = %v", frame)
	}
	waitFor(t, func() bool { return srv.hub.SubscriberCount("room:"+roomA) == 1 })

	// Broadcasting to a different channel must not reach the subscriber.
	srv.hub.Broadcast("session:"+sessionX, Event{ID: "evt-x"})

	// A follow-up event to the subscribed channel proves the connection is
	// alive and that the previous one did not queue.
	srv.hub.Broadcast("room:"+roomA, Event{ID: "evt-1"})
	frame := readFrame(t, c)
	ev, _ := frame["event"].(map[string]any)
	if ev["id"] != "evt-1" {
		t.Errorf("received event id = %v, want evt-1 (no cross-channel delivery)", ev["id"])
	}
}

func TestWSDisconnectCleansUp(t *testing.T) {
	ts, srv := newWSEnv(t, Config{})

	c := dial(t, ts, "member-token")
	expectConnected(t, c)
	if frame := subscribe(t, c, "room:"+roomA); frame["type"] != serverAck {
		t.Fatalf("subscribe = %v", frame)
	}
	waitFor(t, func() bool { return srv.hub.SubscriberCount("room:"+roomA) == 1 })

	if err := c.Close(websocket.StatusNormalClosure, "bye"); err != nil {
		t.Fatalf("close: %v", err)
	}

	// The server must drop the connection and its subscription.
	waitFor(t, func() bool {
		return srv.hub.SubscriberCount("room:"+roomA) == 0 && srv.hub.ConnectionCount() == 0
	})
}

func TestWSSessionSubscribe(t *testing.T) {
	ts, _ := newWSEnv(t, Config{})
	c := dial(t, ts, "member-token")
	expectConnected(t, c)

	if frame := subscribe(t, c, "session:"+sessionX); frame["type"] != serverAck {
		t.Fatalf("session subscribe = %v, want ack", frame)
	}
}

func TestWSSessionSubscribeDenied(t *testing.T) {
	ts, _ := newWSEnv(t, Config{})
	c := dial(t, ts, "outsider-token")
	expectConnected(t, c)

	frame := subscribe(t, c, "session:"+sessionX)
	if frame["type"] != serverError || errorCode(frame) != codeNotFound {
		t.Fatalf("outsider session subscribe = %v, want %v", frame, codeNotFound)
	}
}

func TestWSConcurrentConnections(t *testing.T) {
	ts, srv := newWSEnv(t, Config{})

	const n = 10
	conns := make([]*websocket.Conn, n)
	for i := range conns {
		conns[i] = dial(t, ts, "member-token")
		expectConnected(t, conns[i])
		if frame := subscribe(t, conns[i], "room:"+roomA); frame["type"] != serverAck {
			t.Fatalf("conn %d subscribe = %v", i, frame)
		}
	}
	waitFor(t, func() bool { return srv.hub.SubscriberCount("room:"+roomA) == n })

	srv.hub.Broadcast("room:"+roomA, Event{ID: "evt-1", Type: "t", Channel: "room:" + roomA})

	for i, c := range conns {
		frame := readFrame(t, c)
		ev, _ := frame["event"].(map[string]any)
		if ev["id"] != "evt-1" {
			t.Errorf("conn %d got event %v, want evt-1", i, ev["id"])
		}
	}
}

// TestWSUnauthorizedBody confirms the server returns a JSON error body before
// upgrading an unauthenticated request.
func TestWSUnauthorizedBody(t *testing.T) {
	ts, _ := newWSEnv(t, Config{})

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/realtime", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if body.Error.Code != "unauthorized" {
		t.Errorf("error code = %q, want unauthorized", body.Error.Code)
	}
}

// waitFor polls cond until it is true or the deadline passes.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before deadline")
}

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

	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// fakeViewing is a controllable fake of the Viewing interface.
type fakeViewing struct {
	createFn  func(ctx context.Context, organizerID string, p viewing.CreateSessionParams) (viewing.SessionDetails, error)
	getFn     func(ctx context.Context, accountID, sessionID string) (viewing.SessionDetails, error)
	listFn    func(ctx context.Context, accountID, roomID string, filter viewing.ListFilter) ([]viewing.Session, viewing.Page, error)
	joinFn    func(ctx context.Context, accountID, sessionID string) (viewing.Participant, bool, error)
	leaveFn   func(ctx context.Context, accountID, sessionID string) error
	linkFn    func(ctx context.Context, accountID, sessionID, paymentID string) (viewing.Session, error)
	confirmFn func(ctx context.Context, accountID, sessionID string) (viewing.Session, error)
	startFn   func(ctx context.Context, accountID, sessionID string) (viewing.Session, error)
	endFn     func(ctx context.Context, accountID, sessionID string) (viewing.Session, error)
	cancelFn  func(ctx context.Context, accountID, sessionID string) (viewing.Session, error)
	snapFn    func(ctx context.Context, accountID, sessionID string) (viewing.PlaybackSnapshot, error)
	playFn    func(ctx context.Context, accountID, sessionID string, revision int64, key string) (viewing.PlaybackResult, error)
	pauseFn   func(ctx context.Context, accountID, sessionID string, revision int64, key string) (viewing.PlaybackResult, error)
	seekFn    func(ctx context.Context, accountID, sessionID string, revision, positionMS int64, key string) (viewing.PlaybackResult, error)
}

func (f fakeViewing) CreateSession(ctx context.Context, organizerID string, p viewing.CreateSessionParams) (viewing.SessionDetails, error) {
	return f.createFn(ctx, organizerID, p)
}
func (f fakeViewing) GetSession(ctx context.Context, accountID, sessionID string) (viewing.SessionDetails, error) {
	return f.getFn(ctx, accountID, sessionID)
}
func (f fakeViewing) ListRoomSessions(ctx context.Context, accountID, roomID string, filter viewing.ListFilter) ([]viewing.Session, viewing.Page, error) {
	return f.listFn(ctx, accountID, roomID, filter)
}
func (f fakeViewing) Join(ctx context.Context, accountID, sessionID string) (viewing.Participant, bool, error) {
	return f.joinFn(ctx, accountID, sessionID)
}
func (f fakeViewing) Leave(ctx context.Context, accountID, sessionID string) error {
	return f.leaveFn(ctx, accountID, sessionID)
}
func (f fakeViewing) LinkPayment(ctx context.Context, accountID, sessionID, paymentID string) (viewing.Session, error) {
	return f.linkFn(ctx, accountID, sessionID, paymentID)
}
func (f fakeViewing) ConfirmPayment(ctx context.Context, accountID, sessionID string) (viewing.Session, error) {
	return f.confirmFn(ctx, accountID, sessionID)
}
func (f fakeViewing) Start(ctx context.Context, accountID, sessionID string) (viewing.Session, error) {
	return f.startFn(ctx, accountID, sessionID)
}
func (f fakeViewing) End(ctx context.Context, accountID, sessionID string) (viewing.Session, error) {
	return f.endFn(ctx, accountID, sessionID)
}
func (f fakeViewing) Cancel(ctx context.Context, accountID, sessionID string) (viewing.Session, error) {
	return f.cancelFn(ctx, accountID, sessionID)
}
func (f fakeViewing) PlaybackSnapshot(ctx context.Context, accountID, sessionID string) (viewing.PlaybackSnapshot, error) {
	return f.snapFn(ctx, accountID, sessionID)
}
func (f fakeViewing) Play(ctx context.Context, accountID, sessionID string, revision int64, key string) (viewing.PlaybackResult, error) {
	return f.playFn(ctx, accountID, sessionID, revision, key)
}
func (f fakeViewing) Pause(ctx context.Context, accountID, sessionID string, revision int64, key string) (viewing.PlaybackResult, error) {
	return f.pauseFn(ctx, accountID, sessionID, revision, key)
}
func (f fakeViewing) Seek(ctx context.Context, accountID, sessionID string, revision, positionMS int64, key string) (viewing.PlaybackResult, error) {
	return f.seekFn(ctx, accountID, sessionID, revision, positionMS, key)
}

// fakeAuth accepts the token "token-abc" as account acc-1.
type fakeAuth struct {
	authenticateFn func(ctx context.Context, token string) (identity.Account, error)
}

func (f fakeAuth) Authenticate(ctx context.Context, token string) (identity.Account, error) {
	if f.authenticateFn != nil {
		return f.authenticateFn(ctx, token)
	}
	if token == "token-abc" {
		return identity.Account{ID: "acc-1", Email: "user@example.com"}, nil
	}
	return identity.Account{}, identity.ErrInvalidToken
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// noopViewing returns a fake whose methods fail the test if called; individual
// tests override just the method they exercise.
func noopViewing(t *testing.T) *fakeViewing {
	t.Helper()
	fail := func(name string) {
		t.Fatalf("unexpected call to %s", name)
	}
	return &fakeViewing{
		createFn: func(context.Context, string, viewing.CreateSessionParams) (viewing.SessionDetails, error) {
			fail("CreateSession")
			return viewing.SessionDetails{}, nil
		},
		getFn: func(context.Context, string, string) (viewing.SessionDetails, error) {
			fail("GetSession")
			return viewing.SessionDetails{}, nil
		},
		listFn: func(context.Context, string, string, viewing.ListFilter) ([]viewing.Session, viewing.Page, error) {
			fail("ListRoomSessions")
			return nil, viewing.Page{}, nil
		},
		joinFn: func(context.Context, string, string) (viewing.Participant, bool, error) {
			fail("Join")
			return viewing.Participant{}, false, nil
		},
		leaveFn: func(context.Context, string, string) error { fail("Leave"); return nil },
		linkFn: func(context.Context, string, string, string) (viewing.Session, error) {
			fail("LinkPayment")
			return viewing.Session{}, nil
		},
		confirmFn: func(context.Context, string, string) (viewing.Session, error) {
			fail("ConfirmPayment")
			return viewing.Session{}, nil
		},
		startFn: func(context.Context, string, string) (viewing.Session, error) {
			fail("Start")
			return viewing.Session{}, nil
		},
		endFn: func(context.Context, string, string) (viewing.Session, error) {
			fail("End")
			return viewing.Session{}, nil
		},
		cancelFn: func(context.Context, string, string) (viewing.Session, error) {
			fail("Cancel")
			return viewing.Session{}, nil
		},
		snapFn: func(context.Context, string, string) (viewing.PlaybackSnapshot, error) {
			fail("PlaybackSnapshot")
			return viewing.PlaybackSnapshot{}, nil
		},
		playFn: func(context.Context, string, string, int64, string) (viewing.PlaybackResult, error) {
			fail("Play")
			return viewing.PlaybackResult{}, nil
		},
		pauseFn: func(context.Context, string, string, int64, string) (viewing.PlaybackResult, error) {
			fail("Pause")
			return viewing.PlaybackResult{}, nil
		},
		seekFn: func(context.Context, string, string, int64, int64, string) (viewing.PlaybackResult, error) {
			fail("Seek")
			return viewing.PlaybackResult{}, nil
		},
	}
}

func newTestServer(service Viewing) *http.ServeMux {
	mux := http.NewServeMux()
	New(service, fakeAuth{}, discardLogger()).RegisterRoutes(mux)
	return mux
}

func do(t *testing.T, mux *http.ServeMux, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	return doWithHeaders(t, mux, method, path, body, token, nil)
}

// doWithHeaders is do with extra request headers, used to drive the optional
// Idempotency-Key header.
func doWithHeaders(t *testing.T, mux *http.ServeMux, method, path, body, token string, headers map[string]string) *httptest.ResponseRecorder {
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
	for k, v := range headers {
		req.Header.Set(k, v)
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

func sampleSession() viewing.Session {
	validUntil := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	return viewing.Session{
		ID:          "11111111-1111-1111-1111-111111111111",
		RoomID:      "22222222-2222-2222-2222-222222222222",
		ContentID:   "33333333-3333-3333-3333-333333333333",
		ContentType: "movie",
		OrganizerID: "acc-1",
		Status:      viewing.StatusPendingPayment,
		Territory:   "US",
		License: &licensing.TermsSnapshot{
			LicenseID:                 "44444444-4444-4444-4444-444444444444",
			TermsVersionID:            "55555555-5555-5555-5555-555555555555",
			Version:                   1,
			AllowsGroupViewing:        true,
			MaxViewers:                4,
			MaxSessionDurationSeconds: 7200,
			ValidFrom:                 time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			ValidUntil:                &validUntil,
			Territories:               []string{"US"},
			EffectiveAt:               time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		},
		CreatedAt: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		UpdatedAt: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestRequiresAuth(t *testing.T) {
	mux := newTestServer(noopViewing(t))

	rec := do(t, mux, http.MethodGet, "/viewing-sessions/11111111-1111-1111-1111-111111111111", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if code := errorCode(t, rec); code != "unauthorized" {
		t.Errorf("code = %q, want unauthorized", code)
	}

	rec = do(t, mux, http.MethodGet, "/viewing-sessions/11111111-1111-1111-1111-111111111111", "", "wrong")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestCreateSessionSuccess(t *testing.T) {
	fake := noopViewing(t)
	fake.createFn = func(_ context.Context, organizerID string, p viewing.CreateSessionParams) (viewing.SessionDetails, error) {
		if organizerID != "acc-1" {
			t.Errorf("organizerID = %q, want acc-1", organizerID)
		}
		if p.RoomID != "room-x" || p.ContentID != "content-y" || p.Territory != "US" {
			t.Errorf("params = %+v, want room-x/content-y/US", p)
		}
		return viewing.SessionDetails{Session: sampleSession()}, nil
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost, "/viewing-sessions",
		`{"roomId":"room-x","contentId":"content-y","territory":"US"}`, "token-abc")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp sessionDetailsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.ID != sampleSession().ID {
		t.Errorf("id = %q, want %q", resp.ID, sampleSession().ID)
	}
	if resp.License == nil || resp.License.MaxViewers != 4 {
		t.Errorf("license max viewers = %v, want 4", resp.License)
	}
}

func TestCreateSessionLicenseDenied(t *testing.T) {
	fake := noopViewing(t)
	fake.createFn = func(context.Context, string, viewing.CreateSessionParams) (viewing.SessionDetails, error) {
		return viewing.SessionDetails{}, viewing.ErrLicenseUnavailable
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost, "/viewing-sessions",
		`{"roomId":"room-x","contentId":"content-y","territory":"US"}`, "token-abc")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
	if code := errorCode(t, rec); code != "license_unavailable" {
		t.Errorf("code = %q, want license_unavailable", code)
	}
}

func TestCreateSessionBadJSON(t *testing.T) {
	mux := newTestServer(noopViewing(t))

	rec := do(t, mux, http.MethodPost, "/viewing-sessions", `{"roomId":`, "token-abc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestJoinFirstAndReplay(t *testing.T) {
	fake := noopViewing(t)
	calls := 0
	fake.joinFn = func(_ context.Context, accountID, sessionID string) (viewing.Participant, bool, error) {
		calls++
		if calls == 1 {
			return viewing.Participant{ID: "p1", SessionID: sessionID, AccountID: accountID, Role: viewing.RoleViewer, State: viewing.ParticipationActive}, true, nil
		}
		return viewing.Participant{ID: "p1", SessionID: sessionID, AccountID: accountID, Role: viewing.RoleViewer, State: viewing.ParticipationActive}, false, nil
	}
	mux := newTestServer(fake)

	path := "/viewing-sessions/11111111-1111-1111-1111-111111111111/participants"
	rec := do(t, mux, http.MethodPost, path, "", "token-abc")
	if rec.Code != http.StatusCreated {
		t.Fatalf("first join status = %d, want 201", rec.Code)
	}
	var first joinResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !first.Joined {
		t.Error("first join joined = false, want true")
	}

	rec = do(t, mux, http.MethodPost, path, "", "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("replay join status = %d, want 200", rec.Code)
	}
	var second joinResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if second.Joined {
		t.Error("replay join joined = true, want false")
	}
}

func TestJoinLimitConflict(t *testing.T) {
	fake := noopViewing(t)
	fake.joinFn = func(context.Context, string, string) (viewing.Participant, bool, error) {
		return viewing.Participant{}, false, viewing.ErrParticipantLimit
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/participants", "", "token-abc")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "participant_limit" {
		t.Errorf("code = %q, want participant_limit", code)
	}
}

func TestLeaveSuccess(t *testing.T) {
	fake := noopViewing(t)
	fake.leaveFn = func(_ context.Context, accountID, sessionID string) error {
		if accountID != "acc-1" {
			t.Errorf("accountID = %q, want acc-1", accountID)
		}
		return nil
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodDelete,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/participants/me", "", "token-abc")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
}

func TestOrganizerCannotLeaveConflict(t *testing.T) {
	fake := noopViewing(t)
	fake.leaveFn = func(context.Context, string, string) error {
		return viewing.ErrOrganizerCannotLeave
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodDelete,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/participants/me", "", "token-abc")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "organizer_cannot_leave" {
		t.Errorf("code = %q, want organizer_cannot_leave", code)
	}
}

func TestLinkPaymentRequiresPaymentID(t *testing.T) {
	mux := newTestServer(noopViewing(t))

	rec := do(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/payment", `{"paymentId":""}`, "token-abc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestLinkPaymentSuccess(t *testing.T) {
	fake := noopViewing(t)
	fake.linkFn = func(_ context.Context, accountID, sessionID, paymentID string) (viewing.Session, error) {
		if paymentID != "66666666-6666-6666-6666-666666666666" {
			t.Errorf("paymentID = %q", paymentID)
		}
		s := sampleSession()
		s.PaymentID = &paymentID
		return s, nil
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/payment",
		`{"paymentId":"66666666-6666-6666-6666-666666666666"}`, "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestConfirmPaymentNotPaidConflict(t *testing.T) {
	fake := noopViewing(t)
	fake.confirmFn = func(context.Context, string, string) (viewing.Session, error) {
		return viewing.Session{}, viewing.ErrPaymentNotPaid
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/payment/confirm", "", "token-abc")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "payment_not_paid" {
		t.Errorf("code = %q, want payment_not_paid", code)
	}
}

func TestTransitionConflicts(t *testing.T) {
	cases := []struct {
		name string
		path string
		fn   func(*fakeViewing)
	}{
		{"start", "/viewing-sessions/11111111-1111-1111-1111-111111111111/start",
			func(f *fakeViewing) {
				f.startFn = func(context.Context, string, string) (viewing.Session, error) {
					return viewing.Session{}, viewing.ErrInvalidTransition
				}
			}},
		{"end", "/viewing-sessions/11111111-1111-1111-1111-111111111111/end",
			func(f *fakeViewing) {
				f.endFn = func(context.Context, string, string) (viewing.Session, error) {
					return viewing.Session{}, viewing.ErrInvalidTransition
				}
			}},
		{"cancel", "/viewing-sessions/11111111-1111-1111-1111-111111111111/cancel",
			func(f *fakeViewing) {
				f.cancelFn = func(context.Context, string, string) (viewing.Session, error) {
					return viewing.Session{}, viewing.ErrInvalidTransition
				}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := noopViewing(t)
			tc.fn(fake)
			mux := newTestServer(fake)

			rec := do(t, mux, http.MethodPost, tc.path, "", "token-abc")
			if rec.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409", rec.Code)
			}
			if code := errorCode(t, rec); code != "invalid_transition" {
				t.Errorf("code = %q, want invalid_transition", code)
			}
		})
	}
}

func TestForbiddenMapsTo403(t *testing.T) {
	fake := noopViewing(t)
	fake.cancelFn = func(context.Context, string, string) (viewing.Session, error) {
		return viewing.Session{}, viewing.ErrForbidden
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/cancel", "", "token-abc")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestNotFoundMapsTo404(t *testing.T) {
	fake := noopViewing(t)
	fake.getFn = func(context.Context, string, string) (viewing.SessionDetails, error) {
		return viewing.SessionDetails{}, viewing.ErrNotFound
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodGet,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111", "", "token-abc")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestListRoomSessionsPassesPaging(t *testing.T) {
	fake := noopViewing(t)
	fake.listFn = func(_ context.Context, accountID, roomID string, filter viewing.ListFilter) ([]viewing.Session, viewing.Page, error) {
		if accountID != "acc-1" || roomID != "room-x" {
			t.Errorf("account/room = %q/%q, want acc-1/room-x", accountID, roomID)
		}
		if filter.Limit != 5 || filter.Offset != 10 {
			t.Errorf("filter = %+v, want limit 5 offset 10", filter)
		}
		return []viewing.Session{sampleSession()}, viewing.Page{Limit: 5, Offset: 10}, nil
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodGet, "/cinema-rooms/room-x/viewing-sessions?limit=5&offset=10", "", "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp sessionListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 1 || resp.Limit != 5 || resp.Offset != 10 {
		t.Errorf("resp = %+v, want 1 item limit 5 offset 10", resp)
	}
}

func TestListRoomSessionsBadPaging(t *testing.T) {
	mux := newTestServer(noopViewing(t))

	rec := do(t, mux, http.MethodGet, "/cinema-rooms/room-x/viewing-sessions?limit=-1", "", "token-abc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestInternalErrorHidesDetails(t *testing.T) {
	fake := noopViewing(t)
	fake.getFn = func(context.Context, string, string) (viewing.SessionDetails, error) {
		return viewing.SessionDetails{}, errors.New("boom: secret database detail")
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodGet,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111", "", "token-abc")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("response leaked internal detail: %s", rec.Body.String())
	}
}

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

	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// fakeRooms is a controllable fake of the CinemaRooms interface.
type fakeRooms struct {
	createRoomFn   func(ctx context.Context, ownerID, name string) (cinemaroom.Room, error)
	listRoomsFn    func(ctx context.Context, accountID string) ([]cinemaroom.RoomSummary, error)
	getRoomFn      func(ctx context.Context, accountID, roomID string) (cinemaroom.RoomDetails, error)
	createInviteFn func(ctx context.Context, accountID, roomID string) (cinemaroom.CreatedInvite, error)
	joinByInviteFn func(ctx context.Context, accountID, code string) (cinemaroom.Room, bool, error)
	leaveRoomFn    func(ctx context.Context, accountID, roomID string) error
	setSelectionFn func(ctx context.Context, accountID, roomID string, contentID *string) (cinemaroom.Room, error)
	setFilmMgrFn   func(ctx context.Context, actorID, roomID, accountID string) (cinemaroom.Member, error)
	revokeFilmMgr  func(ctx context.Context, actorID, roomID, accountID string) (cinemaroom.Member, error)
}

func (f fakeRooms) CreateRoom(ctx context.Context, ownerID, name string) (cinemaroom.Room, error) {
	return f.createRoomFn(ctx, ownerID, name)
}
func (f fakeRooms) ListRooms(ctx context.Context, accountID string) ([]cinemaroom.RoomSummary, error) {
	return f.listRoomsFn(ctx, accountID)
}
func (f fakeRooms) GetRoom(ctx context.Context, accountID, roomID string) (cinemaroom.RoomDetails, error) {
	return f.getRoomFn(ctx, accountID, roomID)
}
func (f fakeRooms) CreateInvite(ctx context.Context, accountID, roomID string) (cinemaroom.CreatedInvite, error) {
	return f.createInviteFn(ctx, accountID, roomID)
}
func (f fakeRooms) JoinByInvite(ctx context.Context, accountID, code string) (cinemaroom.Room, bool, error) {
	return f.joinByInviteFn(ctx, accountID, code)
}
func (f fakeRooms) LeaveRoom(ctx context.Context, accountID, roomID string) error {
	return f.leaveRoomFn(ctx, accountID, roomID)
}
func (f fakeRooms) SetSelection(ctx context.Context, accountID, roomID string, contentID *string) (cinemaroom.Room, error) {
	return f.setSelectionFn(ctx, accountID, roomID, contentID)
}
func (f fakeRooms) SetFilmManager(ctx context.Context, actorID, roomID, accountID string) (cinemaroom.Member, error) {
	if f.setFilmMgrFn == nil {
		return cinemaroom.Member{}, errors.New("unexpected SetFilmManager")
	}
	return f.setFilmMgrFn(ctx, actorID, roomID, accountID)
}
func (f fakeRooms) RevokeFilmManager(ctx context.Context, actorID, roomID, accountID string) (cinemaroom.Member, error) {
	if f.revokeFilmMgr == nil {
		return cinemaroom.Member{}, errors.New("unexpected RevokeFilmManager")
	}
	return f.revokeFilmMgr(ctx, actorID, roomID, accountID)
}

// fakeAuth is a controllable fake of the Authenticator interface. By default
// it accepts the token "token-abc".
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

func newTestServer(rooms CinemaRooms) *http.ServeMux {
	mux := http.NewServeMux()
	New(rooms, fakeAuth{}, discardLogger()).RegisterRoutes(mux)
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

func sampleRoom() cinemaroom.Room {
	return cinemaroom.Room{
		ID:        "room-1",
		Name:      "Cozy Cinema",
		OwnerID:   "acc-1",
		CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var resp errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode error envelope: %v (body: %s)", err, rec.Body.String())
	}
	return resp.Error.Code
}

func TestCreateRoomSuccess(t *testing.T) {
	mux := newTestServer(fakeRooms{
		createRoomFn: func(_ context.Context, ownerID, name string) (cinemaroom.Room, error) {
			if ownerID != "acc-1" {
				t.Errorf("ownerID = %q, want acc-1", ownerID)
			}
			return sampleRoom(), nil
		},
	})

	rec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"Cozy Cinema"}`, "token-abc")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp roomResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.ID != "room-1" || resp.Name != "Cozy Cinema" {
		t.Errorf("room = %+v", resp)
	}
}

func TestCreateRoomInvalidName(t *testing.T) {
	mux := newTestServer(fakeRooms{
		createRoomFn: func(context.Context, string, string) (cinemaroom.Room, error) {
			return cinemaroom.Room{}, cinemaroom.ErrInvalidName
		},
	})

	rec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"   "}`, "token-abc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_name" {
		t.Errorf("error code = %q, want invalid_name", code)
	}
}

func TestCreateRoomRequiresAuth(t *testing.T) {
	mux := newTestServer(fakeRooms{
		createRoomFn: func(context.Context, string, string) (cinemaroom.Room, error) {
			t.Error("service should not be called without a token")
			return cinemaroom.Room{}, nil
		},
	})

	rec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"Cozy"}`, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if code := errorCode(t, rec); code != "unauthorized" {
		t.Errorf("error code = %q, want unauthorized", code)
	}
}

func TestListRoomsSuccess(t *testing.T) {
	mux := newTestServer(fakeRooms{
		listRoomsFn: func(_ context.Context, accountID string) ([]cinemaroom.RoomSummary, error) {
			return []cinemaroom.RoomSummary{{Room: sampleRoom(), Role: cinemaroom.RoleOwner}}, nil
		},
	})

	rec := do(t, mux, http.MethodGet, "/cinema-rooms", "", "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp struct {
		Rooms []roomSummaryResponse `json:"rooms"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Rooms) != 1 || resp.Rooms[0].Role != "owner" {
		t.Errorf("rooms = %+v", resp.Rooms)
	}
}

func TestListRoomsEmptyIsJSONArray(t *testing.T) {
	mux := newTestServer(fakeRooms{
		listRoomsFn: func(context.Context, string) ([]cinemaroom.RoomSummary, error) {
			return []cinemaroom.RoomSummary{}, nil
		},
	})

	rec := do(t, mux, http.MethodGet, "/cinema-rooms", "", "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"rooms":[]`) {
		t.Errorf("empty list body = %s, want an empty JSON array", rec.Body.String())
	}
}

func TestGetRoomNotFoundForOutsider(t *testing.T) {
	mux := newTestServer(fakeRooms{
		getRoomFn: func(context.Context, string, string) (cinemaroom.RoomDetails, error) {
			return cinemaroom.RoomDetails{}, cinemaroom.ErrNotFound
		},
	})

	rec := do(t, mux, http.MethodGet, "/cinema-rooms/room-1", "", "token-abc")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "not_found" {
		t.Errorf("error code = %q, want not_found", code)
	}
}

func TestGetRoomIncludesMemberEmails(t *testing.T) {
	directory := fakeDirectory{
		emailsFn: func(_ context.Context, ids []string) (map[string]string, error) {
			if len(ids) != 1 || ids[0] != "acc-1" {
				t.Errorf("directory ids = %v, want [acc-1]", ids)
			}
			return map[string]string{"acc-1": "owner@example.com"}, nil
		},
	}
	mux := newTestServerWithDirectory(fakeRooms{
		getRoomFn: func(context.Context, string, string) (cinemaroom.RoomDetails, error) {
			return cinemaroom.RoomDetails{
				Room: sampleRoom(),
				Members: []cinemaroom.Member{
					{AccountID: "acc-1", Role: cinemaroom.RoleOwner, CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
				},
			}, nil
		},
	}, directory)

	rec := do(t, mux, http.MethodGet, "/cinema-rooms/room-1", "", "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp roomDetailsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Members) != 1 {
		t.Fatalf("members = %+v, want 1", resp.Members)
	}
	if resp.Members[0].Email != "owner@example.com" {
		t.Errorf("member email = %q, want owner@example.com", resp.Members[0].Email)
	}
}

func TestGetRoomSucceedsWhenDirectoryFails(t *testing.T) {
	directory := fakeDirectory{
		emailsFn: func(context.Context, []string) (map[string]string, error) {
			return nil, errors.New("directory unavailable")
		},
	}
	mux := newTestServerWithDirectory(fakeRooms{
		getRoomFn: func(context.Context, string, string) (cinemaroom.RoomDetails, error) {
			return cinemaroom.RoomDetails{
				Room: sampleRoom(),
				Members: []cinemaroom.Member{
					{AccountID: "acc-1", Role: cinemaroom.RoleOwner, CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
				},
			}, nil
		},
	}, directory)

	// A directory outage must not fail reading a room: members are still returned
	// (without email), so an enrichment problem never blocks the feature.
	rec := do(t, mux, http.MethodGet, "/cinema-rooms/room-1", "", "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp roomDetailsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Members) != 1 || resp.Members[0].AccountID != "acc-1" {
		t.Fatalf("members = %+v, want the member without email", resp.Members)
	}
	if resp.Members[0].Email != "" {
		t.Errorf("member email = %q, want empty when the directory fails", resp.Members[0].Email)
	}
}

func TestCreateInviteForbiddenForMember(t *testing.T) {
	mux := newTestServer(fakeRooms{
		createInviteFn: func(context.Context, string, string) (cinemaroom.CreatedInvite, error) {
			return cinemaroom.CreatedInvite{}, cinemaroom.ErrForbidden
		},
	})

	rec := do(t, mux, http.MethodPost, "/cinema-rooms/room-1/invites", "", "token-abc")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if code := errorCode(t, rec); code != "forbidden" {
		t.Errorf("error code = %q, want forbidden", code)
	}
}

func TestCreateInviteSuccessReturnsCode(t *testing.T) {
	mux := newTestServer(fakeRooms{
		createInviteFn: func(context.Context, string, string) (cinemaroom.CreatedInvite, error) {
			return cinemaroom.CreatedInvite{
				Invite: cinemaroom.Invite{
					ID: "inv-1", RoomID: "room-1",
					CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
					ExpiresAt: time.Date(2026, 1, 9, 3, 4, 5, 0, time.UTC),
				},
				Code: "secret-invite-code",
			}, nil
		},
	})

	rec := do(t, mux, http.MethodPost, "/cinema-rooms/room-1/invites", "", "token-abc")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp inviteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Code != "secret-invite-code" {
		t.Errorf("code = %q, want secret-invite-code", resp.Code)
	}
}

func TestJoinByInviteRejectsEmptyCode(t *testing.T) {
	mux := newTestServer(fakeRooms{
		joinByInviteFn: func(context.Context, string, string) (cinemaroom.Room, bool, error) {
			t.Error("service should not be called with an empty code")
			return cinemaroom.Room{}, false, nil
		},
	})

	rec := do(t, mux, http.MethodPost, "/cinema-room-invites/join", `{"code":""}`, "token-abc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_code" {
		t.Errorf("error code = %q, want invalid_code", code)
	}
}

func TestJoinByInviteInvalidInvite(t *testing.T) {
	mux := newTestServer(fakeRooms{
		joinByInviteFn: func(context.Context, string, string) (cinemaroom.Room, bool, error) {
			return cinemaroom.Room{}, false, cinemaroom.ErrInvalidInvite
		},
	})

	rec := do(t, mux, http.MethodPost, "/cinema-room-invites/join", `{"code":"nope"}`, "token-abc")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_invite" {
		t.Errorf("error code = %q, want invalid_invite", code)
	}
}

func TestLeaveRoomOwnerConflict(t *testing.T) {
	mux := newTestServer(fakeRooms{
		leaveRoomFn: func(context.Context, string, string) error {
			return cinemaroom.ErrOwnerCannotLeave
		},
	})

	rec := do(t, mux, http.MethodDelete, "/cinema-rooms/room-1/membership", "", "token-abc")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "owner_cannot_leave" {
		t.Errorf("error code = %q, want owner_cannot_leave", code)
	}
}

func TestLeaveRoomSuccess(t *testing.T) {
	mux := newTestServer(fakeRooms{
		leaveRoomFn: func(context.Context, string, string) error { return nil },
	})

	rec := do(t, mux, http.MethodDelete, "/cinema-rooms/room-1/membership", "", "token-abc")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
}

func TestInternalErrorIsNotLeaked(t *testing.T) {
	mux := newTestServer(fakeRooms{
		createRoomFn: func(context.Context, string, string) (cinemaroom.Room, error) {
			return cinemaroom.Room{}, errors.New("database exploded: secret:5432")
		},
	})

	rec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"Cozy"}`, "token-abc")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "database exploded") {
		t.Errorf("internal error leaked to client: %s", rec.Body.String())
	}
}

func TestInvalidTokenUnauthorized(t *testing.T) {
	mux := newTestServer(fakeRooms{})
	rec := do(t, mux, http.MethodGet, "/cinema-rooms", "", "bad-token")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// fakeDirectory is a controllable fake of the AccountDirectory interface.
type fakeDirectory struct {
	emailsFn func(ctx context.Context, ids []string) (map[string]string, error)
}

func (f fakeDirectory) EmailsByIDs(ctx context.Context, ids []string) (map[string]string, error) {
	return f.emailsFn(ctx, ids)
}

// newTestServerWithDirectory builds a server with the account directory wired,
// so the member-list email enrichment can be exercised.
func newTestServerWithDirectory(rooms CinemaRooms, directory AccountDirectory) *http.ServeMux {
	mux := http.NewServeMux()
	router := New(rooms, fakeAuth{}, discardLogger())
	router.SetAccountDirectory(directory)
	router.RegisterRoutes(mux)
	return mux
}

// Ensure the fakes satisfy the interfaces at compile time.
var (
	_ CinemaRooms      = fakeRooms{}
	_ Authenticator    = fakeAuth{}
	_ AccountDirectory = fakeDirectory{}
)

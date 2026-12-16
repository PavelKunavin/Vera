package httpapi_test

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

	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	cinemaroomhttp "github.com/PavelKunavin/Vera/backend/internal/cinemaroom/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	identityhttp "github.com/PavelKunavin/Vera/backend/internal/identity/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newServer builds the real identity and cinemaroom services over an isolated
// migrated schema and wires both routers into one mux, so the full HTTP stack
// runs against a real PostgreSQL with real authentication.
func newServer(t *testing.T) *http.ServeMux {
	t.Helper()
	mux, _ := newServerWithDB(t)
	return mux
}

// newServerWithDB is like newServer but also returns the isolated database, so
// a test can manipulate rows (for example to expire an invite) directly.
func newServerWithDB(t *testing.T) (*http.ServeMux, testdb.Database) {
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

	mux := http.NewServeMux()
	identityhttp.New(identitySvc, discardLogger()).RegisterRoutes(mux)
	router := cinemaroomhttp.New(roomsSvc, identitySvc, discardLogger())
	// Wire the identity directory so the member list carries emails, exactly as
	// the composition root does.
	router.SetAccountDirectory(identitySvc)
	router.RegisterRoutes(mux)
	return mux, db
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

// register creates an account and returns its session token.
func register(t *testing.T, mux *http.ServeMux, email string) string {
	t.Helper()
	rec := do(t, mux, http.MethodPost, "/auth/register",
		`{"email":"`+email+`","password":"secret-password"}`, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register %s status = %d (body: %s)", email, rec.Code, rec.Body.String())
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode register: %v", err)
	}
	return body.Token
}

type roomBody struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	OwnerID string `json:"ownerId"`
	Role    string `json:"role,omitempty"`
}

func TestHTTPCreateListGetRoomFlow(t *testing.T) {
	mux := newServer(t)
	token := register(t, mux, "owner@example.com")

	// Create.
	createRec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"Cozy Cinema"}`, token)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201 (body: %s)", createRec.Code, createRec.Body.String())
	}
	var room roomBody
	if err := json.Unmarshal(createRec.Body.Bytes(), &room); err != nil {
		t.Fatalf("decode create: %v", err)
	}

	// List.
	listRec := do(t, mux, http.MethodGet, "/cinema-rooms", "", token)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", listRec.Code)
	}
	var list struct {
		Rooms []roomBody `json:"rooms"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Rooms) != 1 || list.Rooms[0].Role != "owner" {
		t.Fatalf("list rooms = %+v, want one room with role owner", list.Rooms)
	}

	// Get.
	getRec := do(t, mux, http.MethodGet, "/cinema-rooms/"+room.ID, "", token)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200 (body: %s)", getRec.Code, getRec.Body.String())
	}
	var details struct {
		ID      string `json:"id"`
		Members []struct {
			AccountID string `json:"accountId"`
			Role      string `json:"role"`
			Email     string `json:"email"`
		} `json:"members"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &details); err != nil {
		t.Fatalf("decode details: %v", err)
	}
	if len(details.Members) != 1 || details.Members[0].Role != "owner" {
		t.Errorf("members = %+v, want one owner", details.Members)
	}
	// The member list carries the owner's email (the directory is wired here).
	if details.Members[0].Email != "owner@example.com" {
		t.Errorf("member email = %q, want owner@example.com", details.Members[0].Email)
	}
}

func TestHTTPInviteJoinLeaveFlow(t *testing.T) {
	mux := newServer(t)
	ownerToken := register(t, mux, "owner@example.com")
	joinerToken := register(t, mux, "joiner@example.com")

	createRec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"Shared"}`, ownerToken)
	var room roomBody
	if err := json.Unmarshal(createRec.Body.Bytes(), &room); err != nil {
		t.Fatalf("decode create: %v", err)
	}

	// Owner creates an invite.
	inviteRec := do(t, mux, http.MethodPost, "/cinema-rooms/"+room.ID+"/invites", "", ownerToken)
	if inviteRec.Code != http.StatusCreated {
		t.Fatalf("invite status = %d, want 201 (body: %s)", inviteRec.Code, inviteRec.Body.String())
	}
	var invite struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(inviteRec.Body.Bytes(), &invite); err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	if invite.Code == "" {
		t.Fatal("invite code is empty")
	}

	// A non-member cannot see the room.
	outsiderGet := do(t, mux, http.MethodGet, "/cinema-rooms/"+room.ID, "", joinerToken)
	if outsiderGet.Code != http.StatusNotFound {
		t.Fatalf("outsider get status = %d, want 404", outsiderGet.Code)
	}

	// Join by invite.
	joinRec := do(t, mux, http.MethodPost, "/cinema-room-invites/join", `{"code":"`+invite.Code+`"}`, joinerToken)
	if joinRec.Code != http.StatusOK {
		t.Fatalf("join status = %d, want 200 (body: %s)", joinRec.Code, joinRec.Body.String())
	}
	var joined struct {
		ID     string `json:"id"`
		Joined bool   `json:"joined"`
	}
	if err := json.Unmarshal(joinRec.Body.Bytes(), &joined); err != nil {
		t.Fatalf("decode join: %v", err)
	}
	if !joined.Joined || joined.ID != room.ID {
		t.Errorf("join = %+v, want joined room %s", joined, room.ID)
	}

	// The joiner can now see the room.
	joinerGet := do(t, mux, http.MethodGet, "/cinema-rooms/"+room.ID, "", joinerToken)
	if joinerGet.Code != http.StatusOK {
		t.Fatalf("joiner get status = %d, want 200", joinerGet.Code)
	}

	// The joiner leaves.
	leaveRec := do(t, mux, http.MethodDelete, "/cinema-rooms/"+room.ID+"/membership", "", joinerToken)
	if leaveRec.Code != http.StatusNoContent {
		t.Fatalf("leave status = %d, want 204 (body: %s)", leaveRec.Code, leaveRec.Body.String())
	}

	// And no longer sees it.
	afterLeave := do(t, mux, http.MethodGet, "/cinema-rooms/"+room.ID, "", joinerToken)
	if afterLeave.Code != http.StatusNotFound {
		t.Fatalf("get after leave status = %d, want 404", afterLeave.Code)
	}
}

func TestHTTPMemberCannotCreateInvite(t *testing.T) {
	mux := newServer(t)
	ownerToken := register(t, mux, "owner@example.com")
	memberToken := register(t, mux, "member@example.com")

	createRec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"Room"}`, ownerToken)
	var room roomBody
	_ = json.Unmarshal(createRec.Body.Bytes(), &room)

	inviteRec := do(t, mux, http.MethodPost, "/cinema-rooms/"+room.ID+"/invites", "", ownerToken)
	var invite struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(inviteRec.Body.Bytes(), &invite)

	if rec := do(t, mux, http.MethodPost, "/cinema-room-invites/join", `{"code":"`+invite.Code+`"}`, memberToken); rec.Code != http.StatusOK {
		t.Fatalf("member join status = %d, want 200", rec.Code)
	}

	// A regular member must not be able to create invites.
	forbidden := do(t, mux, http.MethodPost, "/cinema-rooms/"+room.ID+"/invites", "", memberToken)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("member invite status = %d, want 403", forbidden.Code)
	}
}

func TestHTTPOwnerCannotLeave(t *testing.T) {
	mux := newServer(t)
	token := register(t, mux, "owner@example.com")

	createRec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"Room"}`, token)
	var room roomBody
	_ = json.Unmarshal(createRec.Body.Bytes(), &room)

	rec := do(t, mux, http.MethodDelete, "/cinema-rooms/"+room.ID+"/membership", "", token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("owner leave status = %d, want 409 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestHTTPRejectsBadAndExpiredInvites(t *testing.T) {
	mux, db := newServerWithDB(t)
	ctx := context.Background()
	ownerToken := register(t, mux, "owner@example.com")
	joinerToken := register(t, mux, "joiner@example.com")

	createRec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"Room"}`, ownerToken)
	var room roomBody
	_ = json.Unmarshal(createRec.Body.Bytes(), &room)

	inviteRec := do(t, mux, http.MethodPost, "/cinema-rooms/"+room.ID+"/invites", "", ownerToken)
	var invite struct {
		InviteID string `json:"inviteId"`
		Code     string `json:"code"`
	}
	_ = json.Unmarshal(inviteRec.Body.Bytes(), &invite)

	// Wrong code.
	bad := do(t, mux, http.MethodPost, "/cinema-room-invites/join", `{"code":"not-a-real-code"}`, joinerToken)
	if bad.Code != http.StatusNotFound {
		t.Fatalf("bad code status = %d, want 404", bad.Code)
	}

	// A valid code succeeds, and joining again is idempotent.
	if rec := do(t, mux, http.MethodPost, "/cinema-room-invites/join", `{"code":"`+invite.Code+`"}`, joinerToken); rec.Code != http.StatusOK {
		t.Fatalf("valid code status = %d, want 200", rec.Code)
	}
	repeat := do(t, mux, http.MethodPost, "/cinema-room-invites/join", `{"code":"`+invite.Code+`"}`, joinerToken)
	if repeat.Code != http.StatusOK {
		t.Fatalf("repeat join status = %d, want 200 (idempotent)", repeat.Code)
	}

	// Expire the invite directly and confirm the API rejects it.
	if _, err := db.Pool.Exec(ctx,
		"UPDATE cinema_room_invites SET expires_at = now() - interval '1 hour' WHERE id = $1", invite.InviteID,
	); err != nil {
		t.Fatalf("expire invite: %v", err)
	}
	// A second joiner using the now-expired invite must be rejected.
	otherToken := register(t, mux, "other@example.com")
	expired := do(t, mux, http.MethodPost, "/cinema-room-invites/join", `{"code":"`+invite.Code+`"}`, otherToken)
	if expired.Code != http.StatusNotFound {
		t.Fatalf("expired code status = %d, want 404", expired.Code)
	}
}

func TestHTTPUnauthorizedAccess(t *testing.T) {
	mux := newServer(t)

	rec := do(t, mux, http.MethodGet, "/cinema-rooms", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no-token status = %d, want 401", rec.Code)
	}
	rec = do(t, mux, http.MethodGet, "/cinema-rooms", "", "invalid-token")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("invalid-token status = %d, want 401", rec.Code)
	}
}

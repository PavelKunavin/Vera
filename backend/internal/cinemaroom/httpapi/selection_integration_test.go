package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	cinemaroomhttp "github.com/PavelKunavin/Vera/backend/internal/cinemaroom/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	identityhttp "github.com/PavelKunavin/Vera/backend/internal/identity/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

// selectionServer builds the identity and cinemaroom routers over an isolated
// migrated schema and wires the room-selection collaborators (a stub catalog,
// licensing and session-activity) so the HTTP selection rules can be exercised
// end-to-end. The stub catalog exposes a single known published content id.
func selectionServer(t *testing.T) (mux *http.ServeMux, knownContentID string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	knownContentID = "11111111-1111-1111-1111-111111111111"

	identitySvc := identity.NewService(db.Pool, identity.Config{}, discardLogger())
	roomsSvc := cinemaroom.NewService(db.Pool, cinemaroom.Config{}, discardLogger())
	roomsSvc.SetSelectionCollaborators(
		stubCatalog{available: knownContentID},
		stubLicensing{allowed: map[string]bool{knownContentID: true}},
	)
	// No session activity wired: the active-session guard is off in this test.

	mux = http.NewServeMux()
	identityhttp.New(identitySvc, discardLogger()).RegisterRoutes(mux)
	cinemaroomhttp.New(roomsSvc, identitySvc, discardLogger()).RegisterRoutes(mux)
	return mux, knownContentID
}

type stubCatalog struct{ available string }

func (s stubCatalog) GetContent(_ context.Context, id string) (catalog.Content, error) {
	if id == s.available {
		return catalog.Content{ID: id, Type: catalog.ContentTypeMovie, Status: catalog.StatusAvailable}, nil
	}
	return catalog.Content{}, catalog.ErrNotFound
}

type stubLicensing struct{ allowed map[string]bool }

func (s stubLicensing) CheckAvailabilityAnyTerritory(_ context.Context, req licensing.CheckRequest) (licensing.Decision, error) {
	if s.allowed[req.ContentID] {
		return licensing.Decision{Allowed: true}, nil
	}
	return licensing.Decision{Allowed: false}, nil
}

type selectionBody struct {
	SelectedContentID *string `json:"selectedContentId"`
	SelectionVersion  int64   `json:"selectionVersion"`
}

func TestHTTPSelectionFlow(t *testing.T) {
	mux, contentID := selectionServer(t)
	ownerToken := register(t, mux, "owner@example.com")
	memberToken := register(t, mux, "member@example.com")
	outsiderToken := register(t, mux, "outsider@example.com")

	createRec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"Room"}`, ownerToken)
	var room roomBody
	if err := json.Unmarshal(createRec.Body.Bytes(), &room); err != nil {
		t.Fatalf("decode create: %v", err)
	}

	// The owner adds a member through an invite.
	inviteRec := do(t, mux, http.MethodPost, "/cinema-rooms/"+room.ID+"/invites", "", ownerToken)
	var invite struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(inviteRec.Body.Bytes(), &invite); err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	if rec := do(t, mux, http.MethodPost, "/cinema-room-invites/join", `{"code":"`+invite.Code+`"}`, memberToken); rec.Code != http.StatusOK {
		t.Fatalf("join status = %d (body: %s)", rec.Code, rec.Body.String())
	}

	// The owner sets the selection.
	rec := do(t, mux, http.MethodPut, "/cinema-rooms/"+room.ID+"/selection", `{"contentId":"`+contentID+`"}`, ownerToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner selection status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var sel selectionBody
	if err := json.Unmarshal(rec.Body.Bytes(), &sel); err != nil {
		t.Fatalf("decode selection: %v", err)
	}
	if sel.SelectedContentID == nil || *sel.SelectedContentID != contentID {
		t.Errorf("selectedContentId = %v, want %s", sel.SelectedContentID, contentID)
	}
	if sel.SelectionVersion != 1 {
		t.Errorf("selectionVersion = %d, want 1", sel.SelectionVersion)
	}

	// A member cannot change the selection.
	rec = do(t, mux, http.MethodPut, "/cinema-rooms/"+room.ID+"/selection", `{"contentId":"`+contentID+`"}`, memberToken)
	if rec.Code != http.StatusForbidden {
		t.Errorf("member selection status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
	}

	// An outsider sees "not found".
	rec = do(t, mux, http.MethodPut, "/cinema-rooms/"+room.ID+"/selection", `{"contentId":"`+contentID+`"}`, outsiderToken)
	if rec.Code != http.StatusNotFound {
		t.Errorf("outsider selection status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}

	// An unknown content id is refused as unavailable.
	rec = do(t, mux, http.MethodPut, "/cinema-rooms/"+room.ID+"/selection",
		`{"contentId":"99999999-9999-9999-9999-999999999999"}`, ownerToken)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown content status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}

	// The selection is visible in the room detail.
	getRec := do(t, mux, http.MethodGet, "/cinema-rooms/"+room.ID, "", memberToken)
	var details selectionBody
	if err := json.Unmarshal(getRec.Body.Bytes(), &details); err != nil {
		t.Fatalf("decode details: %v", err)
	}
	if details.SelectedContentID == nil || *details.SelectedContentID != contentID {
		t.Errorf("details selectedContentId = %v, want %s", details.SelectedContentID, contentID)
	}

	// The owner clears the selection.
	rec = do(t, mux, http.MethodPut, "/cinema-rooms/"+room.ID+"/selection", `{}`, ownerToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var cleared selectionBody
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("decode clear: %v", err)
	}
	if cleared.SelectedContentID != nil {
		t.Errorf("selectedContentId after clear = %v, want nil", cleared.SelectedContentID)
	}
	if cleared.SelectionVersion != 2 {
		t.Errorf("selectionVersion after clear = %d, want 2", cleared.SelectionVersion)
	}
}

func TestHTTPSelectionRequiresAuth(t *testing.T) {
	mux, contentID := selectionServer(t)
	ownerToken := register(t, mux, "owner@example.com")

	createRec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"Room"}`, ownerToken)
	var room roomBody
	if err := json.Unmarshal(createRec.Body.Bytes(), &room); err != nil {
		t.Fatalf("decode create: %v", err)
	}

	rec := do(t, mux, http.MethodPut, "/cinema-rooms/"+room.ID+"/selection", `{"contentId":"`+contentID+`"}`, "")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no-token status = %d, want 401", rec.Code)
	}
}

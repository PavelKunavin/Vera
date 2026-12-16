package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	cataloghttp "github.com/PavelKunavin/Vera/backend/internal/catalog/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	identityhttp "github.com/PavelKunavin/Vera/backend/internal/identity/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

// adminServer builds the real catalog, identity services over an isolated
// migrated schema and wires both routers into one mux, so the full HTTP stack —
// including admin authorization — runs against a real PostgreSQL.
func adminServer(t *testing.T) (*http.ServeMux, testdb.Database, *identity.Service) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	identitySvc := identity.NewService(db.Pool, identity.Config{}, discardLogger())
	catalogSvc := catalog.NewService(db.Pool, catalog.Config{}, discardLogger())

	mux := http.NewServeMux()
	identityhttp.New(identitySvc, discardLogger()).RegisterRoutes(mux)
	cataloghttp.New(catalogSvc, identitySvc, discardLogger()).RegisterRoutes(mux)
	return mux, db, identitySvc
}

// registerAdmin registers an account and promotes it to admin through the
// trusted bootstrap path, then returns its session token.
func registerAdmin(t *testing.T, mux *http.ServeMux, identitySvc *identity.Service, email string) string {
	t.Helper()
	// Register first (the account must exist before it can be promoted).
	_ = adminRegister(t, mux, email)
	if _, err := identitySvc.PromoteToAdmin(context.Background(), email); err != nil {
		t.Fatalf("promote %s: %v", email, err)
	}
	// Log in after promotion so the bearer token's account carries the admin role.
	return adminLogin(t, mux, email)
}

func adminRegister(t *testing.T, mux *http.ServeMux, email string) string {
	t.Helper()
	rec := adminDo(t, mux, http.MethodPost, "/auth/register",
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

func adminLogin(t *testing.T, mux *http.ServeMux, email string) string {
	t.Helper()
	rec := adminDo(t, mux, http.MethodPost, "/auth/login",
		`{"email":"`+email+`","password":"secret-password"}`, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s status = %d (body: %s)", email, rec.Code, rec.Body.String())
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	return body.Token
}

func adminDo(t *testing.T, mux *http.ServeMux, method, path, body, token string) *httptest.ResponseRecorder {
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

type adminFilmBody struct {
	ID                    string  `json:"id"`
	Title                 string  `json:"title"`
	Status                string  `json:"status"`
	Description           string  `json:"description"`
	Poster                string  `json:"poster"`
	DurationMS            *int64  `json:"durationMs"`
	VideoSource           *string `json:"videoSource"`
	LicenseTermsVersionID *string `json:"licenseTermsVersionId"`
}

type adminFilmListBody struct {
	Items  []adminFilmBody `json:"items"`
	Limit  int             `json:"limit"`
	Offset int             `json:"offset"`
}

func TestAdminFilmLifecycle(t *testing.T) {
	mux, _, identitySvc := adminServer(t)
	token := registerAdmin(t, mux, identitySvc, "admin@example.com")

	// Create.
	rec := adminDo(t, mux, http.MethodPost, "/admin/catalog/films",
		`{"title":"The Matrix","description":"A hacker learns the truth.","releaseYear":1999,"durationMs":7200000,"videoSource":"s3://bucket/matrix.mp4"}`,
		token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var created adminFilmBody
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.ID == "" || created.Status != "hidden" {
		t.Fatalf("created = %+v, want a hidden film with an id", created)
	}
	if created.VideoSource == nil || *created.VideoSource != "s3://bucket/matrix.mp4" {
		t.Errorf("videoSource = %v", created.VideoSource)
	}

	// It is not in the public catalog yet.
	if pub := adminDo(t, mux, http.MethodGet, "/catalog", "", ""); strings.Contains(pub.Body.String(), created.ID) {
		t.Errorf("hidden film appears in the public catalog: %s", pub.Body.String())
	}

	// Publish.
	rec = adminDo(t, mux, http.MethodPost, "/admin/catalog/films/"+created.ID+"/publish", "", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("publish status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var published adminFilmBody
	if err := json.Unmarshal(rec.Body.Bytes(), &published); err != nil {
		t.Fatalf("decode publish: %v", err)
	}
	if published.Status != "available" {
		t.Errorf("status = %q, want available", published.Status)
	}

	// Now it is visible publicly.
	pub := adminDo(t, mux, http.MethodGet, "/catalog/"+created.ID, "", "")
	if pub.Code != http.StatusOK {
		t.Fatalf("public get status = %d (body: %s)", pub.Code, pub.Body.String())
	}

	// Edit.
	rec = adminDo(t, mux, http.MethodPut, "/admin/catalog/films/"+created.ID,
		`{"title":"The Matrix (Remastered)","description":"updated","durationMs":7300000}`, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var edited adminFilmBody
	if err := json.Unmarshal(rec.Body.Bytes(), &edited); err != nil {
		t.Fatalf("decode edit: %v", err)
	}
	if edited.Title != "The Matrix (Remastered)" {
		t.Errorf("title = %q", edited.Title)
	}

	// Unpublish and confirm it disappears publicly.
	if rec := adminDo(t, mux, http.MethodPost, "/admin/catalog/films/"+created.ID+"/unpublish", "", token); rec.Code != http.StatusOK {
		t.Fatalf("unpublish status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	if pub := adminDo(t, mux, http.MethodGet, "/catalog/"+created.ID, "", ""); pub.Code != http.StatusNotFound {
		t.Errorf("public get after unpublish status = %d, want 404", pub.Code)
	}

	// The admin list includes hidden films.
	rec = adminDo(t, mux, http.MethodGet, "/admin/catalog/films", "", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin list status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var list adminFilmListBody
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode admin list: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].ID != created.ID {
		t.Errorf("admin list = %+v, want the hidden film", list.Items)
	}
}

func TestAdminEndpointsRequireAuthAndAdminRole(t *testing.T) {
	mux, _, identitySvc := adminServer(t)

	// No token at all.
	if rec := adminDo(t, mux, http.MethodPost, "/admin/catalog/films", `{"title":"x"}`, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token status = %d, want 401", rec.Code)
	}

	// A valid token belonging to an ordinary user.
	userToken := adminRegister(t, mux, "user@example.com")
	rec := adminDo(t, mux, http.MethodPost, "/admin/catalog/films", `{"title":"x"}`, userToken)
	if rec.Code != http.StatusForbidden {
		t.Errorf("non-admin create status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
	}
	rec = adminDo(t, mux, http.MethodGet, "/admin/catalog/films", "", userToken)
	if rec.Code != http.StatusForbidden {
		t.Errorf("non-admin list status = %d, want 403", rec.Code)
	}

	// An admin succeeds.
	adminToken := registerAdmin(t, mux, identitySvc, "admin@example.com")
	if rec := adminDo(t, mux, http.MethodGet, "/admin/catalog/films", "", adminToken); rec.Code != http.StatusOK {
		t.Errorf("admin list status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestAdminCreateFilmRejectsBadInput(t *testing.T) {
	mux, _, identitySvc := adminServer(t)
	token := registerAdmin(t, mux, identitySvc, "admin@example.com")

	cases := []struct {
		name string
		body string
	}{
		{"blank title", `{"title":"   "}`},
		{"negative duration", `{"title":"x","durationMs":-1}`},
		{"bad json", `{"title":`},
		{"unknown field", `{"title":"x","nope":1}`},
	}
	for _, tc := range cases {
		rec := adminDo(t, mux, http.MethodPost, "/admin/catalog/films", tc.body, token)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400 (body: %s)", tc.name, rec.Code, rec.Body.String())
		}
	}
}

func TestAdminPublishUnknownFilmIsNotFound(t *testing.T) {
	mux, _, identitySvc := adminServer(t)
	token := registerAdmin(t, mux, identitySvc, "admin@example.com")

	rec := adminDo(t, mux, http.MethodPost,
		"/admin/catalog/films/00000000-0000-0000-0000-000000000000/publish", "", token)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
}

// publicListIDs fetches the public catalog list (no auth) and returns the ids it
// contains, so a test can assert what an ordinary user would see.
func publicListIDs(t *testing.T, mux *http.ServeMux) []string {
	t.Helper()
	rec := adminDo(t, mux, http.MethodGet, "/catalog", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public list status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var list contentList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode public list: %v", err)
	}
	ids := make([]string, 0, len(list.Items))
	for _, it := range list.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// TestPublishedFilmIsConsistentAcrossAdminAndPublicCatalog proves the two
// reported halves of the catalog problem: a film created (hidden) is invisible
// to ordinary users until it is published, and once published it appears in the
// public catalog — matching the administrator's view — so the pinner an ordinary
// user picks from agrees with the backend that the admin edits. Unpublishing
// removes it again. Hidden films are never leaked.
func TestPublishedFilmIsConsistentAcrossAdminAndPublicCatalog(t *testing.T) {
	mux, _, identitySvc := adminServer(t)
	token := registerAdmin(t, mux, identitySvc, "admin@example.com")

	// Create a film carrying poster and video references; the backend stores it
	// hidden. The references model exactly what the admin form sends after it
	// has uploaded the two media files.
	const posterID = "11111111-aaaa-4aaa-8aaa-111111111111"
	const videoID = "22222222-bbbb-4bbb-8bbb-222222222222"
	rec := adminDo(t, mux, http.MethodPost, "/admin/catalog/films",
		`{"title":"Consistency Film","description":"desc","releaseYear":2021,"durationMs":5400000,"poster":"`+posterID+`","videoSource":"`+videoID+`"}`, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var created adminFilmBody
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.Status != "hidden" {
		t.Fatalf("created status = %q, want hidden", created.Status)
	}
	if created.Poster != posterID || created.VideoSource == nil || *created.VideoSource != videoID {
		t.Fatalf("created poster/video = %q/%v, want %q/%q", created.Poster, created.VideoSource, posterID, videoID)
	}

	// Reopening the card (GET one film) must return the stored references, so the
	// form can restore them instead of showing an empty slot.
	rec = adminDo(t, mux, http.MethodGet, "/admin/catalog/films/"+created.ID, "", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get film status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var reopened adminFilmBody
	if err := json.Unmarshal(rec.Body.Bytes(), &reopened); err != nil {
		t.Fatalf("decode get film: %v", err)
	}
	if reopened.Poster != posterID {
		t.Errorf("reopened poster = %q, want %q", reopened.Poster, posterID)
	}
	if reopened.VideoSource == nil || *reopened.VideoSource != videoID {
		t.Errorf("reopened videoSource = %v, want %q", reopened.VideoSource, videoID)
	}

	// While hidden it must not appear in the public catalog.
	if containsString(publicListIDs(t, mux), created.ID) {
		t.Fatalf("hidden film %s leaked into the public catalog", created.ID)
	}

	// The administrator sees it, hidden.
	rec = adminDo(t, mux, http.MethodGet, "/admin/catalog/films", "", token)
	var adminList adminFilmListBody
	if err := json.Unmarshal(rec.Body.Bytes(), &adminList); err != nil {
		t.Fatalf("decode admin list: %v", err)
	}
	if len(adminList.Items) != 1 || adminList.Items[0].ID != created.ID || adminList.Items[0].Status != "hidden" {
		t.Fatalf("admin list = %+v, want the one hidden film", adminList.Items)
	}

	// Publish it.
	if rec := adminDo(t, mux, http.MethodPost, "/admin/catalog/films/"+created.ID+"/publish", "", token); rec.Code != http.StatusOK {
		t.Fatalf("publish status = %d (body: %s)", rec.Code, rec.Body.String())
	}

	// The public catalog now contains it, and its public shape matches what the
	// administrator set.
	pubRec := adminDo(t, mux, http.MethodGet, "/catalog", "", "")
	var pub contentList
	if err := json.Unmarshal(pubRec.Body.Bytes(), &pub); err != nil {
		t.Fatalf("decode public list: %v", err)
	}
	var found *contentItem
	for i := range pub.Items {
		if pub.Items[i].ID == created.ID {
			found = &pub.Items[i]
		}
	}
	if found == nil {
		t.Fatalf("published film %s absent from the public catalog", created.ID)
	}
	if found.Title != "Consistency Film" {
		t.Errorf("public title = %q, want Consistency Film", found.Title)
	}
	if found.Status != "available" {
		t.Errorf("public status = %q, want available", found.Status)
	}
	if found.DurationMS == nil || *found.DurationMS != 5_400_000 {
		t.Errorf("public durationMs = %v, want 5400000", found.DurationMS)
	}

	// The administrator's view stays in agreement: same id, now available.
	rec = adminDo(t, mux, http.MethodGet, "/admin/catalog/films", "", token)
	if err := json.Unmarshal(rec.Body.Bytes(), &adminList); err != nil {
		t.Fatalf("decode admin list after publish: %v", err)
	}
	if len(adminList.Items) != 1 || adminList.Items[0].ID != created.ID ||
		adminList.Items[0].Status != "available" || adminList.Items[0].Title != "Consistency Film" {
		t.Fatalf("admin list after publish = %+v, want one available Consistency Film", adminList.Items)
	}

	// Unpublishing hides it from ordinary users again.
	if rec := adminDo(t, mux, http.MethodPost, "/admin/catalog/films/"+created.ID+"/unpublish", "", token); rec.Code != http.StatusOK {
		t.Fatalf("unpublish status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	if containsString(publicListIDs(t, mux), created.ID) {
		t.Fatalf("unpublished film %s still visible in the public catalog", created.ID)
	}
}

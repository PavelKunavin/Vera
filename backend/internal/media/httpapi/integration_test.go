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

	"github.com/PavelKunavin/Vera/backend/internal/billing"
	billinghttp "github.com/PavelKunavin/Vera/backend/internal/billing/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	cataloghttp "github.com/PavelKunavin/Vera/backend/internal/catalog/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	cinemaroomhttp "github.com/PavelKunavin/Vera/backend/internal/cinemaroom/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	identityhttp "github.com/PavelKunavin/Vera/backend/internal/identity/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
	"github.com/PavelKunavin/Vera/backend/internal/media"
	mediahttp "github.com/PavelKunavin/Vera/backend/internal/media/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/platform/blobstore"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
	viewinghttp "github.com/PavelKunavin/Vera/backend/internal/viewing/httpapi"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func mediaLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// mediaEnv bundles the HTTP mux with the services and storage tests need to seed
// data and inspect the blobstore.
type mediaEnv struct {
	mux       *http.ServeMux
	db        testdb.Database
	identity  *identity.Service
	licensing *licensing.Service
	rooms     *cinemaroom.Service
	storage   *blobstore.FileStore
}

// mediaOptions tunes a test server. The zero value gives a large upload limit,
// which suits every test except the too-large one.
type mediaOptions struct {
	maxUpload int64
	// deferLicensing mirrors the development/test prototype mode: with it on,
	// room selection and session creation skip the licence check and a session
	// captures no licence snapshot.
	deferLicensing bool
}

// newMediaServer wires the real identity, cinemaroom, catalog, licensing,
// viewing, billing and media HTTP adapters over one isolated, migrated schema,
// with a real filesystem blobstore rooted at a per-test temporary directory.
// The billing router is constructed with the simulator enabled so a session can
// be paid for in the test, exactly as development does.
func newMediaServer(t *testing.T, opts mediaOptions) mediaEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, mediaLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	store, err := blobstore.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("blobstore: %v", err)
	}

	logger := mediaLogger()
	identitySvc := identity.NewService(db.Pool, identity.Config{}, logger)
	roomsSvc := cinemaroom.NewService(db.Pool, cinemaroom.Config{
		DeferLicensingChecks: opts.deferLicensing,
	}, logger)
	licensingSvc := licensing.NewService(db.Pool, logger)
	catalogSvc := catalog.NewService(db.Pool, catalog.Config{}, logger)
	mediaSvc := media.NewService(db.Pool, store, media.Config{MaxUploadBytes: opts.maxUpload}, logger)
	billingSvc := billing.NewService(db.Pool, billing.Config{}, logger)
	viewingSvc := viewing.NewService(db.Pool, roomsSvc, catalogSvc, licensingSvc, billingSvc, viewing.Config{
		DeferLicensingChecks: opts.deferLicensing,
	}, logger)

	// Wire the room-selection collaborators exactly as the composition root does,
	// so the selection endpoint applies the real catalogue and licensing rules
	// (published-only content, territory-aware licence check) rather than a stub.
	roomsSvc.SetSelectionCollaborators(catalogSvc, licensingSvc)
	roomsSvc.SetSessionActivity(viewingSvc)

	mux := http.NewServeMux()
	identityhttp.New(identitySvc, logger).RegisterRoutes(mux)
	cinemaroomhttp.New(roomsSvc, identitySvc, logger).RegisterRoutes(mux)
	cataloghttp.New(catalogSvc, identitySvc, logger).RegisterRoutes(mux)
	viewinghttp.New(viewingSvc, identitySvc, logger).RegisterRoutes(mux)
	billinghttp.New(billingSvc, viewingSvc, identitySvc, logger).RegisterRoutes(mux)
	mediahttp.New(mediaSvc, catalogSvc, viewingSvc, identitySvc, logger).RegisterRoutes(mux)

	return mediaEnv{mux: mux, db: db, identity: identitySvc, licensing: licensingSvc, rooms: roomsSvc, storage: store}
}

// mediaDo issues a JSON request.
func mediaDo(t *testing.T, mux *http.ServeMux, method, path, body, token string) *httptest.ResponseRecorder {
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

// mediaDoIdem issues a JSON request with an Idempotency-Key header, which the
// payment endpoint requires.
func mediaDoIdem(t *testing.T, mux *http.ServeMux, method, path, body, token, key string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func mediaRegister(t *testing.T, mux *http.ServeMux, email string) string {
	t.Helper()
	rec := mediaDo(t, mux, http.MethodPost, "/auth/register",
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

// mediaRegisterAdmin registers an account, promotes it through the trusted
// bootstrap path and logs in again, so the token carries the admin role.
func mediaRegisterAdmin(t *testing.T, env mediaEnv, email string) string {
	t.Helper()
	_ = mediaRegister(t, env.mux, email)
	if _, err := env.identity.PromoteToAdmin(context.Background(), email); err != nil {
		t.Fatalf("promote %s: %v", email, err)
	}
	rec := mediaDo(t, env.mux, http.MethodPost, "/auth/login",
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

// uploadAsset performs an admin media upload: the body is raw bytes, the name is
// in a header, and kind/contentId/replace are query parameters, matching the
// media HTTP adapter's contract.
func uploadAsset(t *testing.T, mux *http.ServeMux, token, kind, contentID, filename, contentType string, replace bool, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	path := "/admin/catalog/media?kind=" + kind
	if contentID != "" {
		path += "&contentId=" + contentID
	}
	if replace {
		path += "&replace=true"
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-Vera-Filename", filename)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

type mediaUploadBody struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	ContentID        string `json:"contentId"`
	OriginalFilename string `json:"originalFilename"`
	ContentType      string `json:"contentType"`
	SizeBytes        int64  `json:"sizeBytes"`
}

// seedPublishedFilm inserts a published movie with a known duration directly.
func seedPublishedFilm(t *testing.T, env mediaEnv) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_contents (content_type, title, status, duration_ms)
		 VALUES ('movie', 'Film', 'available', 7200000) RETURNING id`,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert film: %v", err)
	}
	return id
}

// seedLicensedFilm inserts a published movie and gives it an active licence
// whose terms allow group viewing in US/CA, so a viewing session can be created.
func seedLicensedFilm(t *testing.T, env mediaEnv) string {
	t.Helper()
	contentID := seedPublishedFilm(t, env)
	ctx := context.Background()
	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{
		ContentID: contentID, Licensor: "Studio", ContractRef: "CTR-1",
	})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	validFrom := time.Now().UTC().Add(-24 * time.Hour)
	groupViewing := true
	maxViewers := 8
	maxDuration := 7200
	tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, licensing.TermsParams{
		AllowsGroupViewing:        &groupViewing,
		MaxViewers:                &maxViewers,
		MaxSessionDurationSeconds: &maxDuration,
		ValidFrom:                 &validFrom,
		Territories:               []string{"US", "CA"},
	})
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}
	if _, err := env.licensing.ActivateTermsVersion(ctx, tv.ID); err != nil {
		t.Fatalf("ActivateTermsVersion: %v", err)
	}
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusActive); err != nil {
		t.Fatalf("SetStatus active: %v", err)
	}
	return contentID
}

// bindVideo stores an asset id as the content's video reference, which is what
// the Android admin form does after an upload.
func bindVideo(t *testing.T, env mediaEnv, contentID, assetID string) {
	t.Helper()
	if _, err := env.db.Pool.Exec(context.Background(),
		`UPDATE catalog_contents SET video_source = $2 WHERE id = $1`, contentID, assetID); err != nil {
		t.Fatalf("bind video: %v", err)
	}
}

// seedHiddenFilm inserts an unpublished (hidden) movie, so a test can prove such
// a film is invisible to ordinary users.
func seedHiddenFilm(t *testing.T, env mediaEnv) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_contents (content_type, title, status, duration_ms)
		 VALUES ('movie', 'Hidden Film', 'hidden', 7200000) RETURNING id`).Scan(&id)
	if err != nil {
		t.Fatalf("insert hidden film: %v", err)
	}
	return id
}

// --- Room selection: publication and licence gating --------------------------------

// TestRoomSelectionPublicationAndLicenceGating proves, through the full HTTP
// stack with the real catalogue and licensing modules wired (exactly as the
// composition root wires them), that a room owner's film selection obeys the
// backend's rules in the enforced (production) mode: a published film with an
// active licence can be selected, a published film without a suitable licence is
// refused rather than quietly becoming available, and an unpublished film is
// indistinguishable from an unknown one. This is the availability rule an
// ordinary user hits when the app picks the room's film from the public catalog.
func TestRoomSelectionPublicationAndLicenceGating(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})

	licensed := seedLicensedFilm(t, env)    // published, active licence (US/CA)
	unlicensed := seedPublishedFilm(t, env) // published, no licence
	hidden := seedHiddenFilm(t, env)        // not published

	owner := mediaRegister(t, env.mux, "owner@example.com")
	roomRec := mediaDo(t, env.mux, http.MethodPost, "/cinema-rooms", `{"name":"Room"}`, owner)
	if roomRec.Code != http.StatusCreated {
		t.Fatalf("create room status = %d (body: %s)", roomRec.Code, roomRec.Body.String())
	}
	var room struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(roomRec.Body.Bytes(), &room); err != nil {
		t.Fatalf("decode room: %v", err)
	}

	selectContent := func(contentID string) *httptest.ResponseRecorder {
		return mediaDo(t, env.mux, http.MethodPut, "/cinema-rooms/"+room.ID+"/selection",
			`{"contentId":"`+contentID+`"}`, owner)
	}

	// A published, licensed film can be selected.
	if rec := selectContent(licensed); rec.Code != http.StatusOK {
		t.Errorf("licensed selection status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	// A published film without a suitable licence must not become available: the
	// licence check denies it (422 license_unavailable), it is not silently
	// accepted.
	if rec := selectContent(unlicensed); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("unlicensed selection status = %d, want 422 (body: %s)", rec.Code, rec.Body.String())
	}

	// An unpublished film is not selectable at all, exactly like an unknown id.
	if rec := selectContent(hidden); rec.Code != http.StatusNotFound {
		t.Errorf("hidden selection status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
}

// TestRoomSelectionAndSessionWithoutLicenceInPrototypeMode proves that, with the
// permissive prototype mode on (development/test), a published film that has no
// licence can be selected and watched end to end: the selection succeeds, a
// session is created with no licence snapshot, it reaches active through the
// demo payment, and the video is served to the participant. The publication
// check still survives: a hidden film stays unselectable.
func TestRoomSelectionAndSessionWithoutLicenceInPrototypeMode(t *testing.T) {
	env := newMediaServer(t, mediaOptions{deferLicensing: true})

	published := seedPublishedFilm(t, env) // published, no licence
	hidden := seedHiddenFilm(t, env)       // not published

	admin := mediaRegisterAdmin(t, env, "admin@example.com")
	owner := mediaRegister(t, env.mux, "owner@example.com")

	// Upload and bind the film's video (the admin flow).
	payload := []byte("prototype-film-bytes")
	upRec := uploadAsset(t, env.mux, admin, "video", published, "film.mp4", "video/mp4", false, payload)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("upload video status = %d (body: %s)", upRec.Code, upRec.Body.String())
	}
	var asset mediaUploadBody
	if err := json.Unmarshal(upRec.Body.Bytes(), &asset); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	bindVideo(t, env, published, asset.ID)

	roomRec := mediaDo(t, env.mux, http.MethodPost, "/cinema-rooms", `{"name":"Room"}`, owner)
	if roomRec.Code != http.StatusCreated {
		t.Fatalf("create room status = %d (body: %s)", roomRec.Code, roomRec.Body.String())
	}
	var room struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(roomRec.Body.Bytes(), &room); err != nil {
		t.Fatalf("decode room: %v", err)
	}

	// The licence-less selection succeeds in the prototype mode.
	if rec := mediaDo(t, env.mux, http.MethodPut, "/cinema-rooms/"+room.ID+"/selection",
		`{"contentId":"`+published+`"}`, owner); rec.Code != http.StatusOK {
		t.Fatalf("prototype selection status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	// Hidden content remains unselectable even in the prototype mode.
	if rec := mediaDo(t, env.mux, http.MethodPut, "/cinema-rooms/"+room.ID+"/selection",
		`{"contentId":"`+hidden+`"}`, owner); rec.Code != http.StatusNotFound {
		t.Errorf("hidden selection status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}

	// Create the session: it must have no licence snapshot.
	sessionID := createSessionOverHTTP(t, env, owner, room.ID, published)
	// Pay and start it through the demo simulator.
	advanceToActiveOverHTTP(t, env, owner, sessionID)

	// The video is served to the organiser for the active, licence-less session.
	vidRec := mediaDo(t, env.mux, http.MethodGet, "/viewing-sessions/"+sessionID+"/video", "", owner)
	if vidRec.Code != http.StatusOK {
		t.Fatalf("video status = %d, want 200 (body: %s)", vidRec.Code, vidRec.Body.String())
	}
	if got := vidRec.Body.Bytes(); string(got) != string(payload) {
		t.Errorf("video body = %q, want %q", got, payload)
	}
	if ct := vidRec.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Errorf("Content-Type = %q, want video/mp4", ct)
	}
}

// --- Upload authorization ---------------------------------------------------------

func TestMediaUploadRequiresAuthentication(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	rec := uploadAsset(t, env.mux, "", "poster", "", "p.png", "image/png", false, []byte("png"))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestMediaUploadRequiresAdmin(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	token := mediaRegister(t, env.mux, "user@example.com")
	rec := uploadAsset(t, env.mux, token, "poster", "", "p.png", "image/png", false, []byte("png"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
	}
}

// --- Upload validation ------------------------------------------------------------

func TestMediaUploadRejectsUnknownKind(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	token := mediaRegisterAdmin(t, env, "admin@example.com")
	rec := uploadAsset(t, env.mux, token, "audio", "", "a.mp3", "audio/mpeg", false, []byte("x"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestMediaUploadRejectsUnsupportedType(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	token := mediaRegisterAdmin(t, env, "admin@example.com")
	// A video type is not allowed for a poster.
	rec := uploadAsset(t, env.mux, token, "poster", "", "p.mp4", "video/mp4", false, []byte("x"))
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d, want 415 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestMediaUploadRejectsOversize(t *testing.T) {
	// A 16-byte limit; a 64-byte body must be refused with 413.
	env := newMediaServer(t, mediaOptions{maxUpload: 16})
	token := mediaRegisterAdmin(t, env, "admin@example.com")
	big := strings.Repeat("x", 64)
	rec := uploadAsset(t, env.mux, token, "video", "", "film.mp4", "video/mp4", false, []byte(big))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestMediaUploadSanitizesFilename(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	token := mediaRegisterAdmin(t, env, "admin@example.com")
	rec := uploadAsset(t, env.mux, token, "poster", "", "../../etc/passwd.png", "image/png", false, []byte("png-bytes"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var body mediaUploadBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	if body.OriginalFilename != "passwd.png" {
		t.Fatalf("stored filename = %q, want %q", body.OriginalFilename, "passwd.png")
	}
}

// --- Poster delivery (public) -----------------------------------------------------

func TestMediaPosterIsPubliclyServed(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	token := mediaRegisterAdmin(t, env, "admin@example.com")
	payload := []byte("the-poster-bytes")
	rec := uploadAsset(t, env.mux, token, "poster", "", "p.png", "image/png", false, payload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var body mediaUploadBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode upload: %v", err)
	}

	// No token: a poster is public catalog data.
	getRec := mediaDo(t, env.mux, http.MethodGet, "/media/posters/"+body.ID, "", "")
	if getRec.Code != http.StatusOK {
		t.Fatalf("get poster status = %d (body: %s)", getRec.Code, getRec.Body.String())
	}
	if getRec.Body.String() != string(payload) {
		t.Fatalf("poster body = %q, want %q", getRec.Body.String(), payload)
	}
	if ct := getRec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", ct)
	}
}

func TestMediaPosterRouteDoesNotServeVideo(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	token := mediaRegisterAdmin(t, env, "admin@example.com")
	rec := uploadAsset(t, env.mux, token, "video", "", "film.mp4", "video/mp4", false, []byte("video-bytes"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var body mediaUploadBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	// A video must not be servable from the public poster route.
	getRec := mediaDo(t, env.mux, http.MethodGet, "/media/posters/"+body.ID, "", "")
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body: %s)", getRec.Code, getRec.Body.String())
	}
}

// --- Conflict and replace ---------------------------------------------------------

func TestMediaUploadConflictThenReplace(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	token := mediaRegisterAdmin(t, env, "admin@example.com")
	contentID := seedPublishedFilm(t, env)

	first := uploadAsset(t, env.mux, token, "video", contentID, "a.mp4", "video/mp4", false, []byte("first"))
	if first.Code != http.StatusCreated {
		t.Fatalf("first upload status = %d (body: %s)", first.Code, first.Body.String())
	}
	var firstBody mediaUploadBody
	_ = json.Unmarshal(first.Body.Bytes(), &firstBody)

	// A second upload for the same content+kind without replace is a conflict.
	second := uploadAsset(t, env.mux, token, "video", contentID, "b.mp4", "video/mp4", false, []byte("second"))
	if second.Code != http.StatusConflict {
		t.Fatalf("second upload status = %d, want 409 (body: %s)", second.Code, second.Body.String())
	}

	// With replace, the new asset takes over and the old one is gone.
	third := uploadAsset(t, env.mux, token, "video", contentID, "c.mp4", "video/mp4", true, []byte("third"))
	if third.Code != http.StatusCreated {
		t.Fatalf("replace status = %d, want 201 (body: %s)", third.Code, third.Body.String())
	}
	var thirdBody mediaUploadBody
	_ = json.Unmarshal(third.Body.Bytes(), &thirdBody)
	if thirdBody.ID == firstBody.ID {
		t.Fatal("replace returned the same asset id")
	}
	// The replaced asset's metadata is gone from the table.
	var count int
	if err := env.db.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM media_assets WHERE id = $1`, firstBody.ID).Scan(&count); err != nil {
		t.Fatalf("count old asset: %v", err)
	}
	if count != 0 {
		t.Fatalf("replaced asset still present (%d rows)", count)
	}
	// The replacement resolves for the content.
	var current string
	if err := env.db.Pool.QueryRow(context.Background(),
		`SELECT id FROM media_assets WHERE content_id = $1 AND kind = 'video'`, contentID).Scan(&current); err != nil {
		t.Fatalf("resolve current video: %v", err)
	}
	if current != thirdBody.ID {
		t.Fatalf("current video = %q, want %q", current, thirdBody.ID)
	}
}

// --- Session video delivery -------------------------------------------------------

// startActiveSession runs the full happy path up to an active session with a
// video bound to its content: register the organiser, create a room, create the
// session, pay, simulate success, link, confirm and start.
func startActiveSession(t *testing.T, env mediaEnv) (organizerToken, sessionID string) {
	t.Helper()
	contentID := seedLicensedFilm(t, env)
	videoBody := []byte(strings.Repeat("V", 4096))
	up := uploadAsset(t, env.mux, mediaRegisterAdmin(t, env, "film-admin@example.com"),
		"video", contentID, "film.mp4", "video/mp4", false, videoBody)
	if up.Code != http.StatusCreated {
		t.Fatalf("upload video status = %d (body: %s)", up.Code, up.Body.String())
	}
	var upload mediaUploadBody
	if err := json.Unmarshal(up.Body.Bytes(), &upload); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	bindVideo(t, env, contentID, upload.ID)

	organizerToken = mediaRegister(t, env.mux, "organizer@example.com")

	roomRec := mediaDo(t, env.mux, http.MethodPost, "/cinema-rooms", `{"name":"Room"}`, organizerToken)
	if roomRec.Code != http.StatusCreated {
		t.Fatalf("create room status = %d (body: %s)", roomRec.Code, roomRec.Body.String())
	}
	var room struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(roomRec.Body.Bytes(), &room)

	sessionID = createSessionOverHTTP(t, env, organizerToken, room.ID, contentID)
	advanceToActiveOverHTTP(t, env, organizerToken, sessionID)
	return organizerToken, sessionID
}

// createSessionOverHTTP creates a viewing session for the given room and
// content as the caller and returns the new session id.
func createSessionOverHTTP(t *testing.T, env mediaEnv, token, roomID, contentID string) string {
	t.Helper()
	sessionRec := mediaDo(t, env.mux, http.MethodPost, "/viewing-sessions",
		`{"roomId":"`+roomID+`","contentId":"`+contentID+`","territory":"US"}`, token)
	if sessionRec.Code != http.StatusCreated {
		t.Fatalf("create session status = %d (body: %s)", sessionRec.Code, sessionRec.Body.String())
	}
	var session struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(sessionRec.Body.Bytes(), &session)
	return session.ID
}

// advanceToActiveOverHTTP pays for a session through the demo simulator, links
// and confirms the payment, then starts the session, so it reaches active.
func advanceToActiveOverHTTP(t *testing.T, env mediaEnv, token, sessionID string) {
	t.Helper()
	payRec := mediaDoIdem(t, env.mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"`+sessionID+`","amountMinor":599,"currency":"USD"}`, token, "pay-"+sessionID)
	if payRec.Code != http.StatusCreated {
		t.Fatalf("create payment status = %d (body: %s)", payRec.Code, payRec.Body.String())
	}
	var payment struct {
		Payment struct {
			ID string `json:"id"`
		} `json:"payment"`
	}
	_ = json.Unmarshal(payRec.Body.Bytes(), &payment)

	simRec := mediaDoIdem(t, env.mux, http.MethodPost, "/payments/"+payment.Payment.ID+"/simulate/success", "", token, "sim-"+sessionID)
	if simRec.Code != http.StatusOK {
		t.Fatalf("simulate status = %d (body: %s)", simRec.Code, simRec.Body.String())
	}
	linkRec := mediaDo(t, env.mux, http.MethodPost, "/viewing-sessions/"+sessionID+"/payment",
		`{"paymentId":"`+payment.Payment.ID+`"}`, token)
	if linkRec.Code != http.StatusOK {
		t.Fatalf("link status = %d (body: %s)", linkRec.Code, linkRec.Body.String())
	}
	confirmRec := mediaDo(t, env.mux, http.MethodPost, "/viewing-sessions/"+sessionID+"/payment/confirm", "", token)
	if confirmRec.Code != http.StatusOK {
		t.Fatalf("confirm status = %d (body: %s)", confirmRec.Code, confirmRec.Body.String())
	}
	startRec := mediaDo(t, env.mux, http.MethodPost, "/viewing-sessions/"+sessionID+"/start", "", token)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start status = %d (body: %s)", startRec.Code, startRec.Body.String())
	}
}

func TestSessionVideoBeforeActiveIsUnavailable(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	contentID := seedLicensedFilm(t, env)
	up := uploadAsset(t, env.mux, mediaRegisterAdmin(t, env, "film-admin@example.com"),
		"video", contentID, "film.mp4", "video/mp4", false, []byte("video"))
	if up.Code != http.StatusCreated {
		t.Fatalf("upload status = %d (body: %s)", up.Code, up.Body.String())
	}
	var upload mediaUploadBody
	_ = json.Unmarshal(up.Body.Bytes(), &upload)
	bindVideo(t, env, contentID, upload.ID)

	token := mediaRegister(t, env.mux, "organizer@example.com")
	roomRec := mediaDo(t, env.mux, http.MethodPost, "/cinema-rooms", `{"name":"Room"}`, token)
	var room struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(roomRec.Body.Bytes(), &room)
	sessionRec := mediaDo(t, env.mux, http.MethodPost, "/viewing-sessions",
		`{"roomId":"`+room.ID+`","contentId":"`+contentID+`","territory":"US"}`, token)
	var session struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(sessionRec.Body.Bytes(), &session)

	// The session is pending_payment; the video must not be delivered.
	rec := mediaDo(t, env.mux, http.MethodGet, "/viewing-sessions/"+session.ID+"/video", "", token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestSessionVideoRequiresAuthentication(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	_, sessionID := startActiveSession(t, env)
	rec := mediaDo(t, env.mux, http.MethodGet, "/viewing-sessions/"+sessionID+"/video", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestSessionVideoFullDeliveryAndRange(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	token, sessionID := startActiveSession(t, env)

	// A full GET returns the whole video.
	full := mediaDo(t, env.mux, http.MethodGet, "/viewing-sessions/"+sessionID+"/video", "", token)
	if full.Code != http.StatusOK {
		t.Fatalf("full GET status = %d (body: %s)", full.Code, full.Body.String())
	}
	if full.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("Accept-Ranges = %q, want bytes", full.Header().Get("Accept-Ranges"))
	}
	if full.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("Content-Type = %q, want video/mp4", full.Header().Get("Content-Type"))
	}
	if got := int64(full.Body.Len()); got != 4096 {
		t.Fatalf("full body length = %d, want 4096", got)
	}

	// A Range request returns exactly the requested slice with 206.
	req := httptest.NewRequest(http.MethodGet, "/viewing-sessions/"+sessionID+"/video", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Range", "bytes=0-9")
	rangeRec := httptest.NewRecorder()
	env.mux.ServeHTTP(rangeRec, req)
	if rangeRec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206 (body: %s)", rangeRec.Code, rangeRec.Body.String())
	}
	if rangeRec.Body.Len() != 10 {
		t.Fatalf("range body length = %d, want 10", rangeRec.Body.Len())
	}
	cr := rangeRec.Header().Get("Content-Range")
	if !strings.HasPrefix(cr, "bytes 0-9/") {
		t.Fatalf("Content-Range = %q, want bytes 0-9/...", cr)
	}
}

func TestSessionVideoDeniedToOutsider(t *testing.T) {
	env := newMediaServer(t, mediaOptions{})
	_, sessionID := startActiveSession(t, env)

	outsider := mediaRegister(t, env.mux, "outsider@example.com")
	rec := mediaDo(t, env.mux, http.MethodGet, "/viewing-sessions/"+sessionID+"/video", "", outsider)
	// viewing.GetSession reports an inaccessible session as not found, so an
	// outsider never learns the session exists.
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
}

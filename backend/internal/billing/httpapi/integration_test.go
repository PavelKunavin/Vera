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
	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	cinemaroomhttp "github.com/PavelKunavin/Vera/backend/internal/cinemaroom/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	identityhttp "github.com/PavelKunavin/Vera/backend/internal/identity/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
	viewinghttp "github.com/PavelKunavin/Vera/backend/internal/viewing/httpapi"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// testEnv bundles the HTTP mux together with the services and database the
// tests use to seed data.
type testEnv struct {
	mux       *http.ServeMux
	db        testdb.Database
	licensing *licensing.Service
}

// newServer wires the real identity, cinemaroom, viewing and billing HTTP
// adapters over one isolated, migrated schema, so the full HTTP stack runs
// against a real PostgreSQL with real authentication.
func newServer(t *testing.T) testEnv {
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
	catalogSvc := catalog.NewService(db.Pool, catalog.Config{}, discardLogger())
	licensingSvc := licensing.NewService(db.Pool, discardLogger())
	billingSvc := billing.NewService(db.Pool, billing.Config{}, discardLogger())
	viewingSvc := viewing.NewService(db.Pool, roomsSvc, catalogSvc, licensingSvc, billingSvc, viewing.Config{}, discardLogger())

	mux := http.NewServeMux()
	identityhttp.New(identitySvc, discardLogger()).RegisterRoutes(mux)
	cinemaroomhttp.New(roomsSvc, identitySvc, discardLogger()).RegisterRoutes(mux)
	viewinghttp.New(viewingSvc, identitySvc, discardLogger()).RegisterRoutes(mux)
	billinghttp.New(billingSvc, viewingSvc, identitySvc, discardLogger()).RegisterRoutes(mux)

	return testEnv{mux: mux, db: db, licensing: licensingSvc}
}

func do(t *testing.T, mux *http.ServeMux, method, path, body, token, idempotencyKey string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func register(t *testing.T, mux *http.ServeMux, email string) string {
	t.Helper()
	rec := do(t, mux, http.MethodPost, "/auth/register",
		`{"email":"`+email+`","password":"secret-password"}`, "", "")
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

// seedPlayableContent inserts a published movie with a known duration and an
// active licence through the real licensing service, so a viewing session can
// be created for it through the API.
func seedPlayableContent(t *testing.T, env testEnv) string {
	t.Helper()
	ctx := context.Background()

	var contentID string
	err := env.db.Pool.QueryRow(ctx,
		`INSERT INTO catalog_contents (content_type, title, status, duration_ms)
		 VALUES ('movie', 'Film', 'available', 7200000) RETURNING id`,
	).Scan(&contentID)
	if err != nil {
		t.Fatalf("insert content: %v", err)
	}

	// The catalog is read-only over HTTP and licensing has no HTTP API, so the
	// licence is seeded through the licensing service, exactly as the viewing
	// integration tests do.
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

func createRoom(t *testing.T, mux *http.ServeMux, token, name string) string {
	t.Helper()
	rec := do(t, mux, http.MethodPost, "/cinema-rooms", `{"name":"`+name+`"}`, token, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create room status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var room struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &room); err != nil {
		t.Fatalf("decode room: %v", err)
	}
	return room.ID
}

func createSession(t *testing.T, mux *http.ServeMux, token, roomID, contentID string) string {
	t.Helper()
	rec := do(t, mux, http.MethodPost, "/viewing-sessions",
		`{"roomId":"`+roomID+`","contentId":"`+contentID+`","territory":"US"}`, token, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create session status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var session struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	return session.ID
}

// --- The full success flow --------------------------------------------------------

// TestHTTPFullPaymentAndStartFlow walks the scenario an Android client needs:
// create a payment for a session, simulate a successful payment, read the
// payment and its history, confirm through viewing, and start the session.
func TestHTTPFullPaymentAndStartFlow(t *testing.T) {
	env := newServer(t)
	mux := env.mux
	token := register(t, mux, "organizer@example.com")
	contentID := seedPlayableContent(t, env)
	roomID := createRoom(t, mux, token, "Room")
	sessionID := createSession(t, mux, token, roomID, contentID)

	// Create a payment for the session. The payer is the authenticated account.
	createRec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"`+sessionID+`","amountMinor":599,"currency":"USD"}`, token, "pay-create-1")
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create payment status = %d (body: %s)", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Payment struct {
			ID               string `json:"id"`
			PayerID          string `json:"payerId"`
			ViewingSessionID string `json:"viewingSessionId"`
			Status           string `json:"status"`
		} `json:"payment"`
		Replayed bool `json:"replayed"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.Payment.ID == "" || created.Payment.Status != "pending" || created.Payment.ViewingSessionID != sessionID {
		t.Fatalf("created payment = %+v", created.Payment)
	}
	paymentID := created.Payment.ID

	// Read the payment.
	getRec := do(t, mux, http.MethodGet, "/payments/"+paymentID, "", token, "")
	if getRec.Code != http.StatusOK {
		t.Fatalf("get payment status = %d (body: %s)", getRec.Code, getRec.Body.String())
	}

	// Simulate a successful payment.
	simRec := do(t, mux, http.MethodPost, "/payments/"+paymentID+"/simulate/success", "", token, "pay-sim-1")
	if simRec.Code != http.StatusOK {
		t.Fatalf("simulate success status = %d (body: %s)", simRec.Code, simRec.Body.String())
	}
	var sim struct {
		Payment struct {
			Status string `json:"status"`
		} `json:"payment"`
		Attempt *struct {
			Result string `json:"result"`
		} `json:"attempt"`
	}
	if err := json.Unmarshal(simRec.Body.Bytes(), &sim); err != nil {
		t.Fatalf("decode simulate: %v", err)
	}
	if sim.Payment.Status != "paid" || sim.Attempt == nil || sim.Attempt.Result != "succeeded" {
		t.Fatalf("simulate result = %+v", sim)
	}

	// The attempt history is visible to the payer.
	histRec := do(t, mux, http.MethodGet, "/payments/"+paymentID+"/attempts", "", token, "")
	if histRec.Code != http.StatusOK {
		t.Fatalf("attempts status = %d (body: %s)", histRec.Code, histRec.Body.String())
	}
	var hist struct {
		Attempts []struct {
			Result string `json:"result"`
		} `json:"attempts"`
	}
	if err := json.Unmarshal(histRec.Body.Bytes(), &hist); err != nil {
		t.Fatalf("decode attempts: %v", err)
	}
	if len(hist.Attempts) != 1 || hist.Attempts[0].Result != "succeeded" {
		t.Fatalf("attempts = %+v", hist.Attempts)
	}

	// Link the payment to the session through the existing viewing route.
	linkRec := do(t, mux, http.MethodPost, "/viewing-sessions/"+sessionID+"/payment",
		`{"paymentId":"`+paymentID+`"}`, token, "")
	if linkRec.Code != http.StatusOK {
		t.Fatalf("link payment status = %d (body: %s)", linkRec.Code, linkRec.Body.String())
	}

	// Confirm the payment; the session becomes ready.
	confirmRec := do(t, mux, http.MethodPost, "/viewing-sessions/"+sessionID+"/payment/confirm", "", token, "")
	if confirmRec.Code != http.StatusOK {
		t.Fatalf("confirm payment status = %d (body: %s)", confirmRec.Code, confirmRec.Body.String())
	}
	var confirmed struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(confirmRec.Body.Bytes(), &confirmed); err != nil {
		t.Fatalf("decode confirm: %v", err)
	}
	if confirmed.Status != "ready" {
		t.Fatalf("confirmed status = %q, want ready", confirmed.Status)
	}

	// Start the session.
	startRec := do(t, mux, http.MethodPost, "/viewing-sessions/"+sessionID+"/start", "", token, "")
	if startRec.Code != http.StatusOK {
		t.Fatalf("start status = %d (body: %s)", startRec.Code, startRec.Body.String())
	}
	var started struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(startRec.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	if started.Status != "active" {
		t.Fatalf("started status = %q, want active", started.Status)
	}

	// The playback snapshot is available on the now-active session.
	playRec := do(t, mux, http.MethodGet, "/viewing-sessions/"+sessionID+"/playback", "", token, "")
	if playRec.Code != http.StatusOK {
		t.Fatalf("playback status = %d (body: %s)", playRec.Code, playRec.Body.String())
	}
}

// --- Failure path -----------------------------------------------------------------

// TestHTTPUnpaidPaymentCannotStart shows a created-but-unpaid payment does not
// let the session start: confirming it is refused with payment_not_paid.
func TestHTTPUnpaidPaymentCannotStart(t *testing.T) {
	env := newServer(t)
	mux := env.mux
	token := register(t, mux, "organizer@example.com")
	contentID := seedPlayableContent(t, env)
	roomID := createRoom(t, mux, token, "Room")
	sessionID := createSession(t, mux, token, roomID, contentID)

	createRec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"`+sessionID+`","amountMinor":599,"currency":"USD"}`, token, "k1")
	var created struct {
		Payment struct {
			ID string `json:"id"`
		} `json:"payment"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)

	if rec := do(t, mux, http.MethodPost, "/viewing-sessions/"+sessionID+"/payment",
		`{"paymentId":"`+created.Payment.ID+`"}`, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("link status = %d (body: %s)", rec.Code, rec.Body.String())
	}

	confirmRec := do(t, mux, http.MethodPost, "/viewing-sessions/"+sessionID+"/payment/confirm", "", token, "")
	if confirmRec.Code != http.StatusConflict {
		t.Fatalf("confirm status = %d, want 409 (body: %s)", confirmRec.Code, confirmRec.Body.String())
	}
	if !strings.Contains(confirmRec.Body.String(), "payment_not_paid") {
		t.Errorf("confirm body = %s, want payment_not_paid", confirmRec.Body.String())
	}
}

// --- Access control ---------------------------------------------------------------

// TestHTTPPaymentOfAnotherPayerHidden shows a payer's payment is not visible to
// another account: reading it and simulating it both report not_found.
func TestHTTPPaymentOfAnotherPayerHidden(t *testing.T) {
	env := newServer(t)
	mux := env.mux
	organizerToken := register(t, mux, "organizer@example.com")
	otherToken := register(t, mux, "other@example.com")
	contentID := seedPlayableContent(t, env)
	roomID := createRoom(t, mux, organizerToken, "Room")
	sessionID := createSession(t, mux, organizerToken, roomID, contentID)

	createRec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"`+sessionID+`","amountMinor":599,"currency":"USD"}`, organizerToken, "k1")
	var created struct {
		Payment struct {
			ID string `json:"id"`
		} `json:"payment"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)

	// Another account cannot read it.
	getRec := do(t, mux, http.MethodGet, "/payments/"+created.Payment.ID, "", otherToken, "")
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("other payer get status = %d, want 404 (body: %s)", getRec.Code, getRec.Body.String())
	}
	// Nor simulate it.
	simRec := do(t, mux, http.MethodPost, "/payments/"+created.Payment.ID+"/simulate/success", "", otherToken, "k2")
	if simRec.Code != http.StatusNotFound {
		t.Fatalf("other payer simulate status = %d, want 404 (body: %s)", simRec.Code, simRec.Body.String())
	}
}

// TestHTTPNonOrganizerCannotCreatePayment shows a room member who is not the
// session organiser cannot create a payment for the session.
func TestHTTPNonOrganizerCannotCreatePayment(t *testing.T) {
	env := newServer(t)
	mux := env.mux
	organizerToken := register(t, mux, "organizer@example.com")
	memberToken := register(t, mux, "member@example.com")
	contentID := seedPlayableContent(t, env)
	roomID := createRoom(t, mux, organizerToken, "Room")

	// Invite the member into the room.
	inviteRec := do(t, mux, http.MethodPost, "/cinema-rooms/"+roomID+"/invites", "", organizerToken, "")
	var invite struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(inviteRec.Body.Bytes(), &invite)
	if rec := do(t, mux, http.MethodPost, "/cinema-room-invites/join", `{"code":"`+invite.Code+`"}`, memberToken, ""); rec.Code != http.StatusOK {
		t.Fatalf("join status = %d (body: %s)", rec.Code, rec.Body.String())
	}

	sessionID := createSession(t, mux, organizerToken, roomID, contentID)

	// The member can see the session but is not its organiser.
	createRec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"`+sessionID+`","amountMinor":599,"currency":"USD"}`, memberToken, "k1")
	if createRec.Code != http.StatusForbidden {
		t.Fatalf("member create payment status = %d, want 403 (body: %s)", createRec.Code, createRec.Body.String())
	}
}

// TestHTTPPaymentCreationIdempotent shows a repeated create with the same key
// returns the original payment and does not duplicate it.
func TestHTTPPaymentCreationIdempotent(t *testing.T) {
	env := newServer(t)
	mux := env.mux
	token := register(t, mux, "organizer@example.com")
	contentID := seedPlayableContent(t, env)
	roomID := createRoom(t, mux, token, "Room")
	sessionID := createSession(t, mux, token, roomID, contentID)

	body := `{"viewingSessionId":"` + sessionID + `","amountMinor":599,"currency":"USD"}`
	first := do(t, mux, http.MethodPost, "/payments", body, token, "same-key")
	if first.Code != http.StatusCreated {
		t.Fatalf("first create status = %d (body: %s)", first.Code, first.Body.String())
	}
	second := do(t, mux, http.MethodPost, "/payments", body, token, "same-key")
	if second.Code != http.StatusOK {
		t.Fatalf("repeat create status = %d, want 200 (body: %s)", second.Code, second.Body.String())
	}
	var r1, r2 struct {
		Payment struct {
			ID string `json:"id"`
		} `json:"payment"`
		Replayed bool `json:"replayed"`
	}
	_ = json.Unmarshal(first.Body.Bytes(), &r1)
	_ = json.Unmarshal(second.Body.Bytes(), &r2)
	if r1.Payment.ID != r2.Payment.ID {
		t.Errorf("idempotent create returned different ids: %q vs %q", r1.Payment.ID, r2.Payment.ID)
	}
	if !r2.Replayed {
		t.Error("repeat create not reported as a replay")
	}

	var count int
	if err := env.db.Pool.QueryRow(context.Background(), `SELECT count(*) FROM payments`).Scan(&count); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	if count != 1 {
		t.Errorf("payments = %d, want 1", count)
	}

	// The same key with different parameters is a conflict.
	conflict := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"`+sessionID+`","amountMinor":600,"currency":"USD"}`, token, "same-key")
	if conflict.Code != http.StatusConflict {
		t.Fatalf("conflicting create status = %d, want 409 (body: %s)", conflict.Code, conflict.Body.String())
	}
}

// TestHTTPRefundFlow covers a payment refunded after being paid.
func TestHTTPRefundFlow(t *testing.T) {
	env := newServer(t)
	mux := env.mux
	token := register(t, mux, "organizer@example.com")
	contentID := seedPlayableContent(t, env)
	roomID := createRoom(t, mux, token, "Room")
	sessionID := createSession(t, mux, token, roomID, contentID)

	createRec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"`+sessionID+`","amountMinor":599,"currency":"USD"}`, token, "k1")
	var created struct {
		Payment struct {
			ID string `json:"id"`
		} `json:"payment"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)
	paymentID := created.Payment.ID

	if rec := do(t, mux, http.MethodPost, "/payments/"+paymentID+"/simulate/success", "", token, "k2"); rec.Code != http.StatusOK {
		t.Fatalf("success status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	refundRec := do(t, mux, http.MethodPost, "/payments/"+paymentID+"/simulate/refund", "", token, "k3")
	if refundRec.Code != http.StatusOK {
		t.Fatalf("refund status = %d (body: %s)", refundRec.Code, refundRec.Body.String())
	}
	var refunded struct {
		Payment struct {
			Status string  `json:"status"`
			PaidAt *string `json:"paidAt"`
		} `json:"payment"`
	}
	if err := json.Unmarshal(refundRec.Body.Bytes(), &refunded); err != nil {
		t.Fatalf("decode refund: %v", err)
	}
	if refunded.Payment.Status != "refunded" || refunded.Payment.PaidAt == nil {
		t.Errorf("refunded payment = %+v, want refunded with paidAt preserved", refunded.Payment)
	}

	// A refunded payment can no longer be paid.
	again := do(t, mux, http.MethodPost, "/payments/"+paymentID+"/simulate/success", "", token, "k4")
	if again.Code != http.StatusConflict {
		t.Fatalf("pay-after-refund status = %d, want 409 (body: %s)", again.Code, again.Body.String())
	}
}

// TestHTTPPaymentRequiresAuth ensures every billing route requires a token.
func TestHTTPPaymentRequiresAuth(t *testing.T) {
	env := newServer(t)
	mux := env.mux

	cases := []struct {
		method, path string
	}{
		{http.MethodPost, "/payments"},
		{http.MethodGet, "/payments/11111111-1111-1111-1111-111111111111"},
		{http.MethodGet, "/payments/11111111-1111-1111-1111-111111111111/attempts"},
		{http.MethodPost, "/payments/11111111-1111-1111-1111-111111111111/simulate/success"},
		{http.MethodPost, "/payments/11111111-1111-1111-1111-111111111111/simulate/failure"},
		{http.MethodPost, "/payments/11111111-1111-1111-1111-111111111111/simulate/cancel"},
		{http.MethodPost, "/payments/11111111-1111-1111-1111-111111111111/simulate/refund"},
	}
	for _, tc := range cases {
		rec := do(t, mux, tc.method, tc.path, "", "", "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s status = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}
}

// TestHTTPConcurrentPaymentCreation shows concurrent creates with the same key
// yield one payment.
func TestHTTPConcurrentPaymentCreation(t *testing.T) {
	env := newServer(t)
	mux := env.mux
	token := register(t, mux, "organizer@example.com")
	contentID := seedPlayableContent(t, env)
	roomID := createRoom(t, mux, token, "Room")
	sessionID := createSession(t, mux, token, roomID, contentID)

	body := `{"viewingSessionId":"` + sessionID + `","amountMinor":599,"currency":"USD"}`
	const workers = 6
	results := make(chan *httptest.ResponseRecorder, workers)
	for i := 0; i < workers; i++ {
		go func() {
			results <- do(t, mux, http.MethodPost, "/payments", body, token, "race-key")
		}()
	}
	for i := 0; i < workers; i++ {
		rec := <-results
		if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
			t.Errorf("concurrent create status = %d (body: %s)", rec.Code, rec.Body.String())
		}
	}

	var count int
	if err := env.db.Pool.QueryRow(context.Background(), `SELECT count(*) FROM payments`).Scan(&count); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	if count != 1 {
		t.Errorf("payments = %d, want 1 (idempotent under a race)", count)
	}
}

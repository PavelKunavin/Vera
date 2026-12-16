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

	"github.com/PavelKunavin/Vera/backend/internal/billing"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// fakeBilling is a controllable fake of the Billing interface.
type fakeBilling struct {
	createPaymentFn   func(ctx context.Context, p billing.CreatePaymentParams) (billing.CreatePaymentResult, error)
	getPaymentFn      func(ctx context.Context, id string) (billing.Payment, error)
	listAttemptsFn    func(ctx context.Context, paymentID string) ([]billing.PaymentAttempt, error)
	simulateSuccessFn func(ctx context.Context, p billing.SimulateSuccessParams) (billing.SimulateResult, error)
	simulateFailureFn func(ctx context.Context, p billing.SimulateFailureParams) (billing.SimulateResult, error)
	cancelFn          func(ctx context.Context, p billing.CancelParams) (billing.SimulateResult, error)
	refundFn          func(ctx context.Context, p billing.RefundParams) (billing.SimulateResult, error)
}

func (f fakeBilling) CreatePayment(ctx context.Context, p billing.CreatePaymentParams) (billing.CreatePaymentResult, error) {
	return f.createPaymentFn(ctx, p)
}
func (f fakeBilling) GetPayment(ctx context.Context, id string) (billing.Payment, error) {
	return f.getPaymentFn(ctx, id)
}
func (f fakeBilling) ListAttempts(ctx context.Context, paymentID string) ([]billing.PaymentAttempt, error) {
	return f.listAttemptsFn(ctx, paymentID)
}
func (f fakeBilling) SimulateSuccess(ctx context.Context, p billing.SimulateSuccessParams) (billing.SimulateResult, error) {
	return f.simulateSuccessFn(ctx, p)
}
func (f fakeBilling) SimulateFailure(ctx context.Context, p billing.SimulateFailureParams) (billing.SimulateResult, error) {
	return f.simulateFailureFn(ctx, p)
}
func (f fakeBilling) Cancel(ctx context.Context, p billing.CancelParams) (billing.SimulateResult, error) {
	return f.cancelFn(ctx, p)
}
func (f fakeBilling) Refund(ctx context.Context, p billing.RefundParams) (billing.SimulateResult, error) {
	return f.refundFn(ctx, p)
}

// fakeViewingAccess is a controllable fake of the ViewingSessions interface.
type fakeViewingAccess struct {
	getSessionFn func(ctx context.Context, accountID, sessionID string) (viewing.SessionDetails, error)
}

func (f fakeViewingAccess) GetSession(ctx context.Context, accountID, sessionID string) (viewing.SessionDetails, error) {
	return f.getSessionFn(ctx, accountID, sessionID)
}

// fakeAuth is a controllable fake of the Authenticator interface. By default it
// accepts the token "token-abc" for account "acc-1".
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

// organizerSession returns session details whose organiser is accountID.
func organizerSession(accountID string) viewing.SessionDetails {
	return viewing.SessionDetails{Session: viewing.Session{OrganizerID: accountID}}
}

func newTestServer(b Billing, v ViewingSessions) *http.ServeMux {
	mux := http.NewServeMux()
	New(b, v, fakeAuth{}, discardLogger()).RegisterRoutes(mux)
	return mux
}

// allowOrganizer is a ViewingSessions fake that accepts the session as
// organised by "acc-1".
func allowOrganizer() fakeViewingAccess {
	return fakeViewingAccess{
		getSessionFn: func(_ context.Context, accountID, _ string) (viewing.SessionDetails, error) {
			return organizerSession(accountID), nil
		},
	}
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

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var resp errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode error envelope: %v (body: %s)", err, rec.Body.String())
	}
	return resp.Error.Code
}

func samplePayment() billing.Payment {
	return billing.Payment{
		ID:               "pay-1",
		PayerID:          "acc-1",
		ViewingSessionID: "sess-1",
		AmountMinor:      599,
		Currency:         "USD",
		Status:           billing.StatusPending,
		CreatedAt:        time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		UpdatedAt:        time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

// --- Creation ---------------------------------------------------------------------

func TestCreatePaymentSuccess(t *testing.T) {
	mux := newTestServer(fakeBilling{
		createPaymentFn: func(_ context.Context, p billing.CreatePaymentParams) (billing.CreatePaymentResult, error) {
			if p.PayerID != "acc-1" {
				t.Errorf("payer = %q, want the authenticated acc-1", p.PayerID)
			}
			if p.ViewingSessionID != "sess-1" || p.AmountMinor != 599 || p.Currency != "USD" {
				t.Errorf("params = %+v", p)
			}
			return billing.CreatePaymentResult{Payment: samplePayment()}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"sess-1","amountMinor":599,"currency":"USD"}`, "token-abc", "key-1")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp createPaymentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Payment.ID != "pay-1" || resp.Payment.PayerID != "acc-1" {
		t.Errorf("payment = %+v", resp.Payment)
	}
	if resp.Replayed {
		t.Error("first create reported as replay")
	}
}

func TestCreatePaymentReplayReturnsOK(t *testing.T) {
	mux := newTestServer(fakeBilling{
		createPaymentFn: func(context.Context, billing.CreatePaymentParams) (billing.CreatePaymentResult, error) {
			return billing.CreatePaymentResult{Payment: samplePayment(), Replayed: true}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"sess-1","amountMinor":599,"currency":"USD"}`, "token-abc", "key-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for a replay (body: %s)", rec.Code, rec.Body.String())
	}
	var resp createPaymentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Replayed {
		t.Error("replay not reported")
	}
}

func TestCreatePaymentRequiresAuth(t *testing.T) {
	mux := newTestServer(fakeBilling{
		createPaymentFn: func(context.Context, billing.CreatePaymentParams) (billing.CreatePaymentResult, error) {
			t.Error("service should not be called without a token")
			return billing.CreatePaymentResult{}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"sess-1","amountMinor":599,"currency":"USD"}`, "", "key-1")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if code := errorCode(t, rec); code != "unauthorized" {
		t.Errorf("error code = %q, want unauthorized", code)
	}
}

func TestCreatePaymentRequiresIdempotencyKey(t *testing.T) {
	mux := newTestServer(fakeBilling{
		createPaymentFn: func(context.Context, billing.CreatePaymentParams) (billing.CreatePaymentResult, error) {
			t.Error("service should not be called without an idempotency key")
			return billing.CreatePaymentResult{}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"sess-1","amountMinor":599,"currency":"USD"}`, "token-abc", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_idempotency_key" {
		t.Errorf("error code = %q, want invalid_idempotency_key", code)
	}
}

func TestCreatePaymentForbiddenForNonOrganizer(t *testing.T) {
	mux := newTestServer(fakeBilling{
		createPaymentFn: func(context.Context, billing.CreatePaymentParams) (billing.CreatePaymentResult, error) {
			t.Error("service should not be called for a non-organizer")
			return billing.CreatePaymentResult{}, nil
		},
	}, fakeViewingAccess{
		getSessionFn: func(context.Context, string, string) (viewing.SessionDetails, error) {
			// The caller may see the session, but is not its organiser.
			return viewing.SessionDetails{Session: viewing.Session{OrganizerID: "someone-else"}}, nil
		},
	})

	rec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"sess-1","amountMinor":599,"currency":"USD"}`, "token-abc", "key-1")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "forbidden" {
		t.Errorf("error code = %q, want forbidden", code)
	}
}

func TestCreatePaymentSessionNotFound(t *testing.T) {
	mux := newTestServer(fakeBilling{
		createPaymentFn: func(context.Context, billing.CreatePaymentParams) (billing.CreatePaymentResult, error) {
			t.Error("service should not be called when the session is not visible")
			return billing.CreatePaymentResult{}, nil
		},
	}, fakeViewingAccess{
		getSessionFn: func(context.Context, string, string) (viewing.SessionDetails, error) {
			return viewing.SessionDetails{}, viewing.ErrNotFound
		},
	})

	rec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"sess-1","amountMinor":599,"currency":"USD"}`, "token-abc", "key-1")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "not_found" {
		t.Errorf("error code = %q, want not_found", code)
	}
}

func TestCreatePaymentInvalidInput(t *testing.T) {
	mux := newTestServer(fakeBilling{
		createPaymentFn: func(context.Context, billing.CreatePaymentParams) (billing.CreatePaymentResult, error) {
			return billing.CreatePaymentResult{}, billing.ErrInvalidInput
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"sess-1","amountMinor":0,"currency":"USD"}`, "token-abc", "key-1")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_input" {
		t.Errorf("error code = %q, want invalid_input", code)
	}
}

func TestCreatePaymentIdempotencyConflict(t *testing.T) {
	mux := newTestServer(fakeBilling{
		createPaymentFn: func(context.Context, billing.CreatePaymentParams) (billing.CreatePaymentResult, error) {
			return billing.CreatePaymentResult{}, billing.ErrIdempotencyConflict
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments",
		`{"viewingSessionId":"sess-1","amountMinor":599,"currency":"USD"}`, "token-abc", "key-1")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "idempotency_conflict" {
		t.Errorf("error code = %q, want idempotency_conflict", code)
	}
}

// --- Reading ----------------------------------------------------------------------

func TestGetPaymentSuccess(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(_ context.Context, id string) (billing.Payment, error) {
			if id != "pay-1" {
				t.Errorf("id = %q, want pay-1", id)
			}
			return samplePayment(), nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodGet, "/payments/pay-1", "", "token-abc", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp paymentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.ID != "pay-1" || resp.Status != "pending" {
		t.Errorf("payment = %+v", resp)
	}
}

func TestGetPaymentOfAnotherPayerIsNotFound(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			p := samplePayment()
			p.PayerID = "someone-else"
			return p, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodGet, "/payments/pay-1", "", "token-abc", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "not_found" {
		t.Errorf("error code = %q, want not_found", code)
	}
}

func TestGetPaymentNotFound(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return billing.Payment{}, billing.ErrNotFound
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodGet, "/payments/pay-1", "", "token-abc", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestListAttemptsSuccess(t *testing.T) {
	reason := "insufficient funds"
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return samplePayment(), nil
		},
		listAttemptsFn: func(_ context.Context, paymentID string) ([]billing.PaymentAttempt, error) {
			if paymentID != "pay-1" {
				t.Errorf("payment id = %q, want pay-1", paymentID)
			}
			return []billing.PaymentAttempt{
				{ID: "att-1", PaymentID: "pay-1", AttemptNumber: 1, Result: billing.AttemptFailed, FailureReason: &reason,
					CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
			}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodGet, "/payments/pay-1/attempts", "", "token-abc", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp attemptsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Attempts) != 1 || resp.Attempts[0].Result != "failed" || resp.Attempts[0].FailureReason != reason {
		t.Errorf("attempts = %+v", resp.Attempts)
	}
}

func TestListAttemptsEmptyIsJSONArray(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return samplePayment(), nil
		},
		listAttemptsFn: func(context.Context, string) ([]billing.PaymentAttempt, error) {
			return []billing.PaymentAttempt{}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodGet, "/payments/pay-1/attempts", "", "token-abc", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"attempts":[]`) {
		t.Errorf("empty history body = %s, want an empty JSON array", rec.Body.String())
	}
}

func TestListAttemptsOfAnotherPayerIsNotFound(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			p := samplePayment()
			p.PayerID = "someone-else"
			return p, nil
		},
		listAttemptsFn: func(context.Context, string) ([]billing.PaymentAttempt, error) {
			t.Error("attempts of another payer's payment must not be listed")
			return nil, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodGet, "/payments/pay-1/attempts", "", "token-abc", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// --- Simulation -------------------------------------------------------------------

func paidPayment() billing.Payment {
	p := samplePayment()
	p.Status = billing.StatusPaid
	at := time.Date(2026, 1, 2, 3, 5, 0, 0, time.UTC)
	p.PaidAt = &at
	return p
}

func TestSimulateSuccess(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return samplePayment(), nil
		},
		simulateSuccessFn: func(_ context.Context, p billing.SimulateSuccessParams) (billing.SimulateResult, error) {
			if p.PaymentID != "pay-1" || p.IdempotencyKey != "sim-1" {
				t.Errorf("params = %+v", p)
			}
			return billing.SimulateResult{
				Payment: paidPayment(),
				Attempt: &billing.PaymentAttempt{ID: "att-1", PaymentID: "pay-1", AttemptNumber: 1,
					Result: billing.AttemptSucceeded, CreatedAt: time.Now().UTC()},
			}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments/pay-1/simulate/success", "", "token-abc", "sim-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp simulateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Payment.Status != "paid" || resp.Attempt == nil || resp.Attempt.Result != "succeeded" {
		t.Errorf("result = %+v", resp)
	}
}

func TestSimulateFailureWithReason(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return samplePayment(), nil
		},
		simulateFailureFn: func(_ context.Context, p billing.SimulateFailureParams) (billing.SimulateResult, error) {
			if p.FailureReason != "declined" {
				t.Errorf("reason = %q, want declined", p.FailureReason)
			}
			reason := "declined"
			return billing.SimulateResult{
				Payment: func() billing.Payment { x := samplePayment(); x.Status = billing.StatusFailed; return x }(),
				Attempt: &billing.PaymentAttempt{ID: "att-1", PaymentID: "pay-1", AttemptNumber: 1,
					Result: billing.AttemptFailed, FailureReason: &reason, CreatedAt: time.Now().UTC()},
			}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments/pay-1/simulate/failure", `{"failureReason":"declined"}`, "token-abc", "sim-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp simulateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Payment.Status != "failed" || resp.Attempt == nil || resp.Attempt.FailureReason != "declined" {
		t.Errorf("result = %+v", resp)
	}
}

func TestSimulateCancel(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return samplePayment(), nil
		},
		cancelFn: func(_ context.Context, p billing.CancelParams) (billing.SimulateResult, error) {
			x := samplePayment()
			x.Status = billing.StatusCancelled
			return billing.SimulateResult{
				Payment: x,
				Attempt: &billing.PaymentAttempt{ID: "att-1", PaymentID: "pay-1", AttemptNumber: 1,
					Result: billing.AttemptCancelled, CreatedAt: time.Now().UTC()},
			}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments/pay-1/simulate/cancel", "", "token-abc", "sim-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestSimulateRefund(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return paidPayment(), nil
		},
		refundFn: func(_ context.Context, p billing.RefundParams) (billing.SimulateResult, error) {
			x := paidPayment()
			x.Status = billing.StatusRefunded
			return billing.SimulateResult{
				Payment: x,
				Attempt: &billing.PaymentAttempt{ID: "att-1", PaymentID: "pay-1", AttemptNumber: 1,
					Result: billing.AttemptRefunded, CreatedAt: time.Now().UTC()},
			}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments/pay-1/simulate/refund", "", "token-abc", "sim-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestSimulateInvalidTransitionConflict(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return paidPayment(), nil
		},
		simulateSuccessFn: func(context.Context, billing.SimulateSuccessParams) (billing.SimulateResult, error) {
			return billing.SimulateResult{}, billing.ErrInvalidTransition
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments/pay-1/simulate/success", "", "token-abc", "sim-1")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_transition" {
		t.Errorf("error code = %q, want invalid_transition", code)
	}
}

func TestSimulateReplayHasNoAttempt(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return paidPayment(), nil
		},
		simulateSuccessFn: func(context.Context, billing.SimulateSuccessParams) (billing.SimulateResult, error) {
			return billing.SimulateResult{Payment: paidPayment(), Replayed: true}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments/pay-1/simulate/success", "", "token-abc", "sim-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp simulateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Replayed || resp.Attempt != nil {
		t.Errorf("replay result = %+v, want replayed with no attempt", resp)
	}
}

func TestSimulateRequiresIdempotencyKey(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return samplePayment(), nil
		},
		simulateSuccessFn: func(context.Context, billing.SimulateSuccessParams) (billing.SimulateResult, error) {
			t.Error("service should not be called without an idempotency key")
			return billing.SimulateResult{}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments/pay-1/simulate/success", "", "token-abc", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_idempotency_key" {
		t.Errorf("error code = %q, want invalid_idempotency_key", code)
	}
}

func TestSimulateAnotherPayerIsNotFound(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			p := samplePayment()
			p.PayerID = "someone-else"
			return p, nil
		},
		simulateSuccessFn: func(context.Context, billing.SimulateSuccessParams) (billing.SimulateResult, error) {
			t.Error("another payer's payment must not be simulated")
			return billing.SimulateResult{}, nil
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodPost, "/payments/pay-1/simulate/success", "", "token-abc", "sim-1")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// --- Error hygiene ----------------------------------------------------------------

func TestInternalErrorIsNotLeaked(t *testing.T) {
	mux := newTestServer(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return billing.Payment{}, errors.New("db exploded: secret:5432")
		},
	}, allowOrganizer())

	rec := do(t, mux, http.MethodGet, "/payments/pay-1", "", "token-abc", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "exploded") {
		t.Errorf("internal error leaked to client: %s", rec.Body.String())
	}
}

func TestInvalidTokenUnauthorized(t *testing.T) {
	mux := newTestServer(fakeBilling{}, allowOrganizer())
	rec := do(t, mux, http.MethodGet, "/payments/pay-1", "", "bad-token", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// --- Simulator gate ---------------------------------------------------------------

// TestSimulatorDisabledUnexposesEndpoints proves that when the simulator is
// disabled (as production wiring does), the four simulate routes are not
// registered at all: a request answers 404, so the capability does not exist
// rather than being merely forbidden. This is the guarantee that a deployed
// server can never let a client mark a payment as paid.
func TestSimulatorDisabledUnexposesEndpoints(t *testing.T) {
	mux := http.NewServeMux()
	// Every simulate method must be unreachable when the simulator is disabled;
	// GET, by contrast, must still work, so getPaymentFn answers normally.
	New(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return samplePayment(), nil
		},
		simulateSuccessFn: func(context.Context, billing.SimulateSuccessParams) (billing.SimulateResult, error) {
			t.Error("simulate success must not be reached when the simulator is disabled")
			return billing.SimulateResult{}, nil
		},
		simulateFailureFn: func(context.Context, billing.SimulateFailureParams) (billing.SimulateResult, error) {
			t.Error("simulate failure must not be reached when the simulator is disabled")
			return billing.SimulateResult{}, nil
		},
		cancelFn: func(context.Context, billing.CancelParams) (billing.SimulateResult, error) {
			t.Error("simulate cancel must not be reached when the simulator is disabled")
			return billing.SimulateResult{}, nil
		},
		refundFn: func(context.Context, billing.RefundParams) (billing.SimulateResult, error) {
			t.Error("simulate refund must not be reached when the simulator is disabled")
			return billing.SimulateResult{}, nil
		},
	}, allowOrganizer(), fakeAuth{}, discardLogger(), WithSimulatorEnabled(false)).RegisterRoutes(mux)

	for _, suffix := range []string{"success", "failure", "cancel", "refund"} {
		rec := do(t, mux, http.MethodPost, "/payments/pay-1/simulate/"+suffix, "", "token-abc", "sim-1")
		if rec.Code != http.StatusNotFound {
			t.Errorf("simulate/%s status = %d, want 404", suffix, rec.Code)
		}
	}

	// The non-simulator routes remain available.
	getRec := do(t, mux, http.MethodGet, "/payments/pay-1", "", "token-abc", "")
	if getRec.Code == http.StatusNotFound {
		t.Errorf("GET /payments/{id} returned 404 with the simulator disabled; it must stay available")
	}
}

// TestSimulatorEnabledExposesEndpoints is the positive counterpart: with the
// simulator on (the development default), the routes exist.
func TestSimulatorEnabledExposesEndpoints(t *testing.T) {
	mux := http.NewServeMux()
	New(fakeBilling{
		getPaymentFn: func(context.Context, string) (billing.Payment, error) {
			return samplePayment(), nil
		},
		simulateSuccessFn: func(context.Context, billing.SimulateSuccessParams) (billing.SimulateResult, error) {
			return billing.SimulateResult{Payment: samplePayment()}, nil
		},
	}, allowOrganizer(), fakeAuth{}, discardLogger(), WithSimulatorEnabled(true)).RegisterRoutes(mux)

	rec := do(t, mux, http.MethodPost, "/payments/pay-1/simulate/success", "", "token-abc", "sim-1")
	if rec.Code == http.StatusNotFound {
		t.Fatalf("simulate/success status = 404 with the simulator enabled (body: %s)", rec.Body.String())
	}
}

// Ensure the fakes satisfy the interfaces at compile time.
var (
	_ Billing         = fakeBilling{}
	_ ViewingSessions = fakeViewingAccess{}
	_ Authenticator   = fakeAuth{}
)

package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/billing"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// createPaymentRequest is the body of POST /payments. The payer is taken from
// the authenticated account, never from the body.
type createPaymentRequest struct {
	ViewingSessionID string `json:"viewingSessionId"`
	AmountMinor      int64  `json:"amountMinor"`
	Currency         string `json:"currency"`
}

// simulateFailureRequest is the optional body of the failure simulation. The
// reason is a non-secret, caller-supplied explanation and is never required.
type simulateFailureRequest struct {
	FailureReason string `json:"failureReason"`
}

// paymentResponse is the public view of a payment. It never carries card data,
// provider details or any other secret; the simulator stores none.
type paymentResponse struct {
	ID               string  `json:"id"`
	PayerID          string  `json:"payerId"`
	ViewingSessionID string  `json:"viewingSessionId"`
	AmountMinor      int64   `json:"amountMinor"`
	Currency         string  `json:"currency"`
	Status           string  `json:"status"`
	CreatedAt        string  `json:"createdAt"`
	UpdatedAt        string  `json:"updatedAt"`
	PaidAt           *string `json:"paidAt,omitempty"`
}

// attemptResponse is the public view of one recorded attempt.
type attemptResponse struct {
	ID            string `json:"id"`
	PaymentID     string `json:"paymentId"`
	AttemptNumber int    `json:"attemptNumber"`
	Result        string `json:"result"`
	FailureReason string `json:"failureReason,omitempty"`
	CreatedAt     string `json:"createdAt"`
}

// createPaymentResponse is returned when a payment is created. "replayed" is
// true when the idempotency key matched an earlier creation, so the client
// knows the returned payment is the original and not a new duplicate.
type createPaymentResponse struct {
	Payment  paymentResponse `json:"payment"`
	Replayed bool            `json:"replayed"`
}

// simulateResponse is returned by every simulated outcome. "attempt" is absent
// when the call was a replay of an earlier operation, in which case no new
// attempt was recorded.
type simulateResponse struct {
	Payment  paymentResponse  `json:"payment"`
	Attempt  *attemptResponse `json:"attempt,omitempty"`
	Replayed bool             `json:"replayed"`
}

// attemptsResponse is the body of GET /payments/{payment_id}/attempts. Attempts
// are returned in order, oldest first.
type attemptsResponse struct {
	Attempts []attemptResponse `json:"attempts"`
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func paymentToResponse(p billing.Payment) paymentResponse {
	resp := paymentResponse{
		ID:               p.ID,
		PayerID:          p.PayerID,
		ViewingSessionID: p.ViewingSessionID,
		AmountMinor:      p.AmountMinor,
		Currency:         p.Currency,
		Status:           string(p.Status),
		CreatedAt:        formatTime(p.CreatedAt),
		UpdatedAt:        formatTime(p.UpdatedAt),
	}
	if p.PaidAt != nil {
		s := formatTime(*p.PaidAt)
		resp.PaidAt = &s
	}
	return resp
}

func attemptToResponse(a billing.PaymentAttempt) attemptResponse {
	resp := attemptResponse{
		ID:            a.ID,
		PaymentID:     a.PaymentID,
		AttemptNumber: a.AttemptNumber,
		Result:        string(a.Result),
		CreatedAt:     formatTime(a.CreatedAt),
	}
	if a.FailureReason != nil {
		resp.FailureReason = *a.FailureReason
	}
	return resp
}

// handleCreatePayment creates a simulated payment for a viewing session. The
// payer is the authenticated account. The session must exist and be visible to
// the caller, and the caller must be its organiser: viewing only accepts a
// payment whose payer is the organiser, so an outsider or a plain member is
// refused here rather than allowed to create a payment that could never be
// linked. Creation is idempotent through the Idempotency-Key header.
func (r *Router) handleCreatePayment(w http.ResponseWriter, req *http.Request, accountID string) {
	var body createPaymentRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}

	sessionID := body.ViewingSessionID
	session, err := r.viewing.GetSession(req.Context(), accountID, sessionID)
	if err != nil {
		if errors.Is(err, viewing.ErrNotFound) {
			// A missing session and one the caller may not see are reported
			// identically, so session existence is not disclosed.
			writeError(w, r.logger, http.StatusNotFound, "not_found", "viewing session not found")
			return
		}
		r.logger.ErrorContext(req.Context(), "get session for payment failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if session.OrganizerID != accountID {
		writeError(w, r.logger, http.StatusForbidden, "forbidden", "only the session organiser can pay for it")
		return
	}

	key := idempotencyKey(req)
	if key == "" {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key header is required")
		return
	}

	result, err := r.service.CreatePayment(req.Context(), billing.CreatePaymentParams{
		PayerID:          accountID,
		ViewingSessionID: sessionID,
		AmountMinor:      body.AmountMinor,
		Currency:         body.Currency,
		IdempotencyKey:   key,
	})
	if err != nil {
		r.writeServiceError(w, req, "create payment", err)
		return
	}

	status := http.StatusCreated
	if result.Replayed {
		status = http.StatusOK
	}
	writeJSON(w, r.logger, status, createPaymentResponse{
		Payment:  paymentToResponse(result.Payment),
		Replayed: result.Replayed,
	})
}

// handleGetPayment returns one payment, but only to its own payer. A caller who
// is not the payer receives 404, so a payment's existence is not disclosed to
// other accounts.
func (r *Router) handleGetPayment(w http.ResponseWriter, req *http.Request, accountID string) {
	payment, ok := r.loadOwnPayment(w, req, accountID)
	if !ok {
		return
	}
	writeJSON(w, r.logger, http.StatusOK, paymentToResponse(payment))
}

// handleListAttempts returns a payment's attempt history, restricted to the
// payment's payer exactly like reading the payment itself.
func (r *Router) handleListAttempts(w http.ResponseWriter, req *http.Request, accountID string) {
	payment, ok := r.loadOwnPayment(w, req, accountID)
	if !ok {
		return
	}

	attempts, err := r.service.ListAttempts(req.Context(), payment.ID)
	if err != nil {
		r.writeServiceError(w, req, "list payment attempts", err)
		return
	}

	out := make([]attemptResponse, 0, len(attempts))
	for _, a := range attempts {
		out = append(out, attemptToResponse(a))
	}
	writeJSON(w, r.logger, http.StatusOK, attemptsResponse{Attempts: out})
}

// handleSimulateSuccess records a successful simulated payment.
func (r *Router) handleSimulateSuccess(w http.ResponseWriter, req *http.Request, accountID string) {
	payment, ok := r.loadOwnPayment(w, req, accountID)
	if !ok {
		return
	}
	key := idempotencyKey(req)
	if key == "" {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key header is required")
		return
	}

	result, err := r.service.SimulateSuccess(req.Context(), billing.SimulateSuccessParams{
		PaymentID:      payment.ID,
		IdempotencyKey: key,
	})
	if err != nil {
		r.writeServiceError(w, req, "simulate success", err)
		return
	}
	r.writeSimulateResult(w, result)
}

// handleSimulateFailure records a declined simulated payment, with an optional
// non-secret reason.
func (r *Router) handleSimulateFailure(w http.ResponseWriter, req *http.Request, accountID string) {
	payment, ok := r.loadOwnPayment(w, req, accountID)
	if !ok {
		return
	}
	key := idempotencyKey(req)
	if key == "" {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key header is required")
		return
	}

	var body simulateFailureRequest
	if !decodeOptionalJSON(w, req, r.logger, &body) {
		return
	}

	result, err := r.service.SimulateFailure(req.Context(), billing.SimulateFailureParams{
		PaymentID:      payment.ID,
		FailureReason:  body.FailureReason,
		IdempotencyKey: key,
	})
	if err != nil {
		r.writeServiceError(w, req, "simulate failure", err)
		return
	}
	r.writeSimulateResult(w, result)
}

// handleSimulateCancel cancels a payment.
func (r *Router) handleSimulateCancel(w http.ResponseWriter, req *http.Request, accountID string) {
	payment, ok := r.loadOwnPayment(w, req, accountID)
	if !ok {
		return
	}
	key := idempotencyKey(req)
	if key == "" {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key header is required")
		return
	}

	result, err := r.service.Cancel(req.Context(), billing.CancelParams{
		PaymentID:      payment.ID,
		IdempotencyKey: key,
	})
	if err != nil {
		r.writeServiceError(w, req, "cancel payment", err)
		return
	}
	r.writeSimulateResult(w, result)
}

// handleSimulateRefund records a simulated refund of a paid payment.
func (r *Router) handleSimulateRefund(w http.ResponseWriter, req *http.Request, accountID string) {
	payment, ok := r.loadOwnPayment(w, req, accountID)
	if !ok {
		return
	}
	key := idempotencyKey(req)
	if key == "" {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key header is required")
		return
	}

	result, err := r.service.Refund(req.Context(), billing.RefundParams{
		PaymentID:      payment.ID,
		IdempotencyKey: key,
	})
	if err != nil {
		r.writeServiceError(w, req, "refund payment", err)
		return
	}
	r.writeSimulateResult(w, result)
}

// loadOwnPayment reads the payment named in the path and confirms the caller is
// its payer. It writes an error response and reports false on any failure. A
// missing payment and one owned by another account are both reported as 404, so
// a payment's existence is not disclosed.
func (r *Router) loadOwnPayment(w http.ResponseWriter, req *http.Request, accountID string) (billing.Payment, bool) {
	paymentID := req.PathValue("payment_id")

	payment, err := r.service.GetPayment(req.Context(), paymentID)
	if err != nil {
		if errors.Is(err, billing.ErrNotFound) {
			writeError(w, r.logger, http.StatusNotFound, "not_found", "payment not found")
			return billing.Payment{}, false
		}
		r.logger.ErrorContext(req.Context(), "get payment failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return billing.Payment{}, false
	}
	if payment.PayerID != accountID {
		writeError(w, r.logger, http.StatusNotFound, "not_found", "payment not found")
		return billing.Payment{}, false
	}
	return payment, true
}

// writeSimulateResult renders a simulated operation's outcome. A replay carries
// no new attempt.
func (r *Router) writeSimulateResult(w http.ResponseWriter, result billing.SimulateResult) {
	resp := simulateResponse{
		Payment:  paymentToResponse(result.Payment),
		Replayed: result.Replayed,
	}
	if result.Attempt != nil {
		a := attemptToResponse(*result.Attempt)
		resp.Attempt = &a
	}
	writeJSON(w, r.logger, http.StatusOK, resp)
}

// writeServiceError maps the billing service's sentinel errors to stable HTTP
// status codes and the uniform error envelope.
func (r *Router) writeServiceError(w http.ResponseWriter, req *http.Request, op string, err error) {
	switch {
	case errors.Is(err, billing.ErrNotFound):
		writeError(w, r.logger, http.StatusNotFound, "not_found", "payment not found")
	case errors.Is(err, billing.ErrInvalidInput):
		writeError(w, r.logger, http.StatusBadRequest, "invalid_input", "request is not valid")
	case errors.Is(err, billing.ErrInvalidTransition):
		writeError(w, r.logger, http.StatusConflict, "invalid_transition",
			"the payment cannot move to that state")
	case errors.Is(err, billing.ErrIdempotencyConflict):
		writeError(w, r.logger, http.StatusConflict, "idempotency_conflict",
			"the idempotency key was reused with different parameters")
	default:
		r.logger.ErrorContext(req.Context(), op+" failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

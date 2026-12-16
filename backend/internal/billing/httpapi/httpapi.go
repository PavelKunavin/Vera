// Package httpapi is the HTTP transport adapter for the billing module.
//
// Billing is a payment *simulator*: no real money moves, no payment provider is
// contacted and no card data is accepted or stored. This adapter exposes the
// simulator's own operations over HTTP so a client (for example the Android
// app) can create a payment for a viewing session, read it and its attempt
// history, and record a simulated outcome (success, failure, cancellation or
// refund). It authenticates requests through the existing identity module (it
// never implements its own session handling), translates JSON requests into
// billing.Service calls and maps the service's sentinel errors to stable HTTP
// status codes and the uniform JSON error envelope used across the API. It
// contains no business rules: those live in the billing package.
//
// The payer of a payment is always the authenticated account, never a field the
// client controls. Before a payment is created the adapter confirms, through
// the viewing module's public interface, that the session exists and that the
// authenticated account is allowed to pay for it (its organiser, which is the
// payer rule viewing enforces when a payment is linked). Reading a payment and
// recording a simulated outcome are restricted to that payment's own payer.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/PavelKunavin/Vera/backend/internal/billing"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// maxBodyBytes bounds the size of an incoming JSON request body. Requests
// larger than this are rejected before being decoded.
const maxBodyBytes = 4 * 1024

// Billing is the subset of the billing module the HTTP layer needs. It is
// defined here (at the consumer) so handlers can be tested with a fake without
// a database.
type Billing interface {
	CreatePayment(ctx context.Context, p billing.CreatePaymentParams) (billing.CreatePaymentResult, error)
	GetPayment(ctx context.Context, id string) (billing.Payment, error)
	ListAttempts(ctx context.Context, paymentID string) ([]billing.PaymentAttempt, error)
	SimulateSuccess(ctx context.Context, p billing.SimulateSuccessParams) (billing.SimulateResult, error)
	SimulateFailure(ctx context.Context, p billing.SimulateFailureParams) (billing.SimulateResult, error)
	Cancel(ctx context.Context, p billing.CancelParams) (billing.SimulateResult, error)
	Refund(ctx context.Context, p billing.RefundParams) (billing.SimulateResult, error)
}

// ViewingSessions lets the adapter confirm, through the viewing module's public
// interface, that a payment's session exists and that the authenticated payer
// is its organiser. It is defined here (at the consumer), so the billing
// package itself stays independent of viewing; the adapter composes the two.
// GetSession returns viewing.ErrNotFound for a missing session or a caller
// without access, so the adapter never discloses a session to an outsider.
type ViewingSessions interface {
	GetSession(ctx context.Context, accountID, sessionID string) (viewing.SessionDetails, error)
}

// Authenticator validates a bearer token and returns the authenticated
// account. It is satisfied by the identity module's Service, so there is a
// single source of truth for authentication.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (identity.Account, error)
}

// Router serves the billing HTTP API. It is registered on the server mux.
type Router struct {
	service Billing
	viewing ViewingSessions
	auth    Authenticator
	logger  *slog.Logger

	// simulatorEnabled gates the simulator outcome endpoints (simulate
	// success/failure/cancel/refund). When false the routes are not registered
	// at all, so a deployed production server cannot let a client mark a
	// payment as paid. See New.
	simulatorEnabled bool
}

// Option configures a Router at construction.
type Option func(*Router)

// WithSimulatorEnabled controls whether the payment simulator's outcome
// endpoints are exposed. It must be false in production. When false, the four
// simulate routes are not registered, so they answer 404 rather than 403: the
// capability does not exist, it is not merely forbidden.
func WithSimulatorEnabled(enabled bool) Option {
	return func(r *Router) { r.simulatorEnabled = enabled }
}

// New builds the billing HTTP router on top of the billing service, the viewing
// module (used only to authorise a payer against a session) and the identity
// authenticator.
//
// By default the simulator endpoints are enabled, which suits unit tests and
// local development. Production wiring must pass WithSimulatorEnabled(false);
// the server's composition root does so from configuration, so the simulator is
// never exposed outside development/test.
func New(service Billing, viewingAccess ViewingSessions, auth Authenticator, logger *slog.Logger, opts ...Option) *Router {
	r := &Router{service: service, viewing: viewingAccess, auth: auth, logger: logger, simulatorEnabled: true}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// RegisterRoutes attaches the billing routes to the mux. Every route requires
// authentication. The simulator is exposed through explicit outcome
// sub-resources rather than a client-settable status, so a client can never
// assign an arbitrary state. The simulator's outcome endpoints are registered
// only when the simulator is enabled.
func (r *Router) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /payments", r.requireAuth(r.handleCreatePayment))
	mux.HandleFunc("GET /payments/{payment_id}", r.requireAuth(r.handleGetPayment))
	mux.HandleFunc("GET /payments/{payment_id}/attempts", r.requireAuth(r.handleListAttempts))
	if r.simulatorEnabled {
		mux.HandleFunc("POST /payments/{payment_id}/simulate/success", r.requireAuth(r.handleSimulateSuccess))
		mux.HandleFunc("POST /payments/{payment_id}/simulate/failure", r.requireAuth(r.handleSimulateFailure))
		mux.HandleFunc("POST /payments/{payment_id}/simulate/cancel", r.requireAuth(r.handleSimulateCancel))
		mux.HandleFunc("POST /payments/{payment_id}/simulate/refund", r.requireAuth(r.handleSimulateRefund))
	}
}

// authedHandler is a handler that runs only after successful authentication,
// receiving the authenticated account id.
type authedHandler func(w http.ResponseWriter, req *http.Request, accountID string)

// requireAuth wraps a handler, enforcing a valid bearer token before it runs.
// Missing, malformed or invalid tokens yield 401 and never reach the handler.
func (r *Router) requireAuth(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		token, ok := bearerToken(req)
		if !ok {
			writeError(w, r.logger, http.StatusUnauthorized, "unauthorized", "missing or malformed bearer token")
			return
		}

		account, err := r.auth.Authenticate(req.Context(), token)
		if err != nil {
			if errors.Is(err, identity.ErrInvalidToken) {
				writeError(w, r.logger, http.StatusUnauthorized, "unauthorized", "invalid or expired session")
				return
			}
			r.logger.ErrorContext(req.Context(), "authenticate failed", "error", err)
			writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}

		next(w, req, account.ID)
	}
}

// errorResponse is the uniform JSON error envelope for the API.
type errorResponse struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeError sends a stable error envelope with the given HTTP status.
func writeError(w http.ResponseWriter, logger *slog.Logger, status int, code, message string) {
	writeJSON(w, logger, status, errorResponse{Error: errorBody{Code: code, Message: message}})
}

// writeJSON encodes body as JSON with the given status. The response has
// already started if encoding fails, so the failure is only logged.
func writeJSON(w http.ResponseWriter, logger *slog.Logger, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(body); err != nil {
		logger.Error("write json response", "error", err)
	}
}

// decodeJSON reads and decodes a JSON request body into dst, rejecting bodies
// that are too large, malformed or contain unknown trailing data. It reports
// whether the decode succeeded; on failure it writes a 400 or 413 response.
func decodeJSON(w http.ResponseWriter, req *http.Request, logger *slog.Logger, dst any) bool {
	req.Body = http.MaxBytesReader(w, req.Body, maxBodyBytes)

	dec := json.NewDecoder(req.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, logger, http.StatusRequestEntityTooLarge, "request_too_large", "request body is too large")
			return false
		}
		writeError(w, logger, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
		return false
	}

	// Reject a second JSON value in the same body.
	if err := dec.Decode(new(struct{})); err != io.EOF {
		writeError(w, logger, http.StatusBadRequest, "invalid_json", "request body must contain a single JSON object")
		return false
	}

	return true
}

// decodeOptionalJSON decodes an optional JSON request body into dst. An absent
// or empty body is accepted and leaves dst at its zero value; a malformed or
// oversized body is rejected the same way as decodeJSON. It reports whether the
// request may proceed.
func decodeOptionalJSON(w http.ResponseWriter, req *http.Request, logger *slog.Logger, dst any) bool {
	req.Body = http.MaxBytesReader(w, req.Body, maxBodyBytes)

	dec := json.NewDecoder(req.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			// No body at all: nothing to decode.
			return true
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, logger, http.StatusRequestEntityTooLarge, "request_too_large", "request body is too large")
			return false
		}
		writeError(w, logger, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
		return false
	}

	if err := dec.Decode(new(struct{})); err != io.EOF {
		writeError(w, logger, http.StatusBadRequest, "invalid_json", "request body must contain a single JSON object")
		return false
	}

	return true
}

// bearerToken extracts the token from an "Authorization: Bearer <token>"
// header. It never logs the token. This mirrors the other adapters' parsing so
// every module accepts the same header shape.
func bearerToken(req *http.Request) (string, bool) {
	header := req.Header.Get("Authorization")
	if header == "" {
		return "", false
	}
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	if token == "" {
		return "", false
	}
	return token, true
}

// idempotencyKey reads the optional Idempotency-Key request header, trimmed.
// Billing's writing operations require a key; an empty result means the client
// did not supply one.
func idempotencyKey(req *http.Request) string {
	return strings.TrimSpace(req.Header.Get("Idempotency-Key"))
}

// Package httpapi is the HTTP transport adapter for the identity module.
//
// It translates JSON requests into identity.Service calls and maps the
// service's sentinel errors to stable HTTP status codes and a uniform JSON
// error envelope. It contains no business rules: those live in the identity
// package.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// maxBodyBytes bounds the size of an incoming JSON request body. Requests
// larger than this are rejected before being decoded.
const maxBodyBytes = 4 * 1024

// Identity is the subset of the identity module the HTTP layer needs. It is
// defined here (at the consumer) so handlers can be tested with a fake without
// a database, and so the transport layer depends on behaviour rather than a
// concrete type.
type Identity interface {
	Register(ctx context.Context, email, password string) (identity.AuthenticatedSession, error)
	Login(ctx context.Context, email, password string) (identity.AuthenticatedSession, error)
	Authenticate(ctx context.Context, token string) (identity.Account, error)
	Logout(ctx context.Context, token string) error
}

// Router serves the identity HTTP API. It is registered on the server mux.
type Router struct {
	service Identity
	logger  *slog.Logger
}

// New builds the identity HTTP router.
func New(service Identity, logger *slog.Logger) *Router {
	return &Router{service: service, logger: logger}
}

// RegisterRoutes attaches the identity routes to the mux.
func (r *Router) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /auth/register", r.handleRegister)
	mux.HandleFunc("POST /auth/login", r.handleLogin)
	mux.HandleFunc("POST /auth/logout", r.handleLogout)
	mux.HandleFunc("GET /me", r.handleMe)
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
// whether the decode succeeded; on failure it writes a 400 response.
func decodeJSON(w http.ResponseWriter, r *http.Request, logger *slog.Logger, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	dec := json.NewDecoder(r.Body)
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

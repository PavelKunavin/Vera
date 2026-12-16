// Package httpapi is the HTTP transport adapter for the chat module.
//
// It authenticates requests through the existing identity module (it never
// implements its own session handling), translates JSON requests into
// chat.Service calls and maps the service's sentinel errors to stable HTTP
// status codes and the uniform JSON error envelope used across the API. It
// contains no business rules: those live in the chat package.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/PavelKunavin/Vera/backend/internal/chat"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// maxBodyBytes bounds the size of an incoming JSON request body. It is
// generous enough for a maximum-length message once JSON escaping is applied.
const maxBodyBytes = 16 * 1024

// Chat is the subset of the chat module the HTTP layer needs. It is defined
// here (at the consumer) so handlers can be tested with a fake without a
// database.
type Chat interface {
	Send(ctx context.Context, senderID string, p chat.SendParams) (chat.SendResult, error)
	History(ctx context.Context, accountID string, p chat.HistoryParams) (chat.HistoryPage, error)
}

// Authenticator validates a bearer token and returns the authenticated
// account. It is satisfied by the identity module's Service, so there is a
// single source of truth for authentication.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (identity.Account, error)
}

// Router serves the chat HTTP API. It is registered on the server mux.
type Router struct {
	service Chat
	auth    Authenticator
	logger  *slog.Logger
}

// New builds the chat HTTP router on top of the chat service and the identity
// authenticator.
func New(service Chat, auth Authenticator, logger *slog.Logger) *Router {
	return &Router{service: service, auth: auth, logger: logger}
}

// RegisterRoutes attaches the chat routes to the mux. Every route requires
// authentication; membership of the room is enforced at the business operation
// level, not only here.
func (r *Router) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /cinema-rooms/{room_id}/messages", r.requireAuth(r.handleSend))
	mux.HandleFunc("GET /cinema-rooms/{room_id}/messages", r.requireAuth(r.handleHistory))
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

// parseLimit reads the optional "limit" query parameter as a non-negative
// integer. An absent parameter yields 0 (meaning "use the default"). A
// non-integer, negative or overflowing value yields a 400 and reports false.
func parseLimit(w http.ResponseWriter, req *http.Request, logger *slog.Logger) (int, bool) {
	raw := strings.TrimSpace(req.URL.Query().Get("limit"))
	if raw == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n < 0 {
		writeError(w, logger, http.StatusBadRequest, "invalid_query", "limit must be a non-negative integer")
		return 0, false
	}
	return int(n), true
}

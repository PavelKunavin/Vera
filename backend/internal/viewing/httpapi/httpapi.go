// Package httpapi is the HTTP transport adapter for the viewing module.
//
// It authenticates requests through the existing identity module (it never
// implements its own session handling), translates JSON requests into
// viewing.Service calls and maps the service's sentinel errors to stable HTTP
// status codes and the uniform JSON error envelope used across the API. It
// contains no business rules: those live in the viewing package.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// maxBodyBytes bounds the size of an incoming JSON request body. Requests
// larger than this are rejected before being decoded.
const maxBodyBytes = 4 * 1024

// Viewing is the subset of the viewing module the HTTP layer needs. It is
// defined here (at the consumer) so handlers can be tested with a fake without
// a database.
type Viewing interface {
	CreateSession(ctx context.Context, organizerID string, p viewing.CreateSessionParams) (viewing.SessionDetails, error)
	GetSession(ctx context.Context, accountID, sessionID string) (viewing.SessionDetails, error)
	ListRoomSessions(ctx context.Context, accountID, roomID string, filter viewing.ListFilter) ([]viewing.Session, viewing.Page, error)
	Join(ctx context.Context, accountID, sessionID string) (viewing.Participant, bool, error)
	Leave(ctx context.Context, accountID, sessionID string) error
	LinkPayment(ctx context.Context, accountID, sessionID, paymentID string) (viewing.Session, error)
	ConfirmPayment(ctx context.Context, accountID, sessionID string) (viewing.Session, error)
	Start(ctx context.Context, accountID, sessionID string) (viewing.Session, error)
	End(ctx context.Context, accountID, sessionID string) (viewing.Session, error)
	Cancel(ctx context.Context, accountID, sessionID string) (viewing.Session, error)

	// Playback operations.
	PlaybackSnapshot(ctx context.Context, accountID, sessionID string) (viewing.PlaybackSnapshot, error)
	Play(ctx context.Context, accountID, sessionID string, expectedRevision int64, idempotencyKey string) (viewing.PlaybackResult, error)
	Pause(ctx context.Context, accountID, sessionID string, expectedRevision int64, idempotencyKey string) (viewing.PlaybackResult, error)
	Seek(ctx context.Context, accountID, sessionID string, expectedRevision, positionMS int64, idempotencyKey string) (viewing.PlaybackResult, error)
}

// Authenticator validates a bearer token and returns the authenticated
// account. It is satisfied by the identity module's Service, so there is a
// single source of truth for authentication.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (identity.Account, error)
}

// Router serves the viewing HTTP API. It is registered on the server mux.
type Router struct {
	service Viewing
	auth    Authenticator
	logger  *slog.Logger
}

// New builds the viewing HTTP router on top of the viewing service and the
// identity authenticator.
func New(service Viewing, auth Authenticator, logger *slog.Logger) *Router {
	return &Router{service: service, auth: auth, logger: logger}
}

// RegisterRoutes attaches the viewing routes to the mux. Every route requires
// authentication; access rights are additionally enforced at the business
// operation level, not only here.
func (r *Router) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /viewing-sessions", r.requireAuth(r.handleCreateSession))
	mux.HandleFunc("GET /viewing-sessions/{session_id}", r.requireAuth(r.handleGetSession))
	mux.HandleFunc("GET /cinema-rooms/{room_id}/viewing-sessions", r.requireAuth(r.handleListRoomSessions))
	mux.HandleFunc("POST /viewing-sessions/{session_id}/participants", r.requireAuth(r.handleJoin))
	mux.HandleFunc("DELETE /viewing-sessions/{session_id}/participants/me", r.requireAuth(r.handleLeave))
	mux.HandleFunc("POST /viewing-sessions/{session_id}/payment", r.requireAuth(r.handleLinkPayment))
	mux.HandleFunc("POST /viewing-sessions/{session_id}/payment/confirm", r.requireAuth(r.handleConfirmPayment))
	mux.HandleFunc("POST /viewing-sessions/{session_id}/start", r.requireAuth(r.handleStart))
	mux.HandleFunc("POST /viewing-sessions/{session_id}/end", r.requireAuth(r.handleEnd))
	mux.HandleFunc("POST /viewing-sessions/{session_id}/cancel", r.requireAuth(r.handleCancel))

	// Playback state and commands. The snapshot is the source of truth for a
	// client connecting or reconnecting; the commands change the authoritative
	// state and publish an event through the outbox.
	mux.HandleFunc("GET /viewing-sessions/{session_id}/playback", r.requireAuth(r.handleGetPlayback))
	mux.HandleFunc("POST /viewing-sessions/{session_id}/playback/play", r.requireAuth(r.handlePlay))
	mux.HandleFunc("POST /viewing-sessions/{session_id}/playback/pause", r.requireAuth(r.handlePause))
	mux.HandleFunc("POST /viewing-sessions/{session_id}/playback/seek", r.requireAuth(r.handleSeek))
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
// header. It never logs the token. This mirrors the identity adapter's parsing
// so both modules accept the same header shape.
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

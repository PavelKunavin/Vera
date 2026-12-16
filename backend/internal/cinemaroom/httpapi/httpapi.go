// Package httpapi is the HTTP transport adapter for the cinemaroom module.
//
// It authenticates requests through the existing identity module (it never
// implements its own session handling), translates JSON requests into
// cinemaroom.Service calls and maps the service's sentinel errors to stable
// HTTP status codes and the uniform JSON error envelope used across the API.
// It contains no business rules: those live in the cinemaroom package.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// maxBodyBytes bounds the size of an incoming JSON request body. Requests
// larger than this are rejected before being decoded.
const maxBodyBytes = 4 * 1024

// CinemaRooms is the subset of the cinemaroom module the HTTP layer needs. It
// is defined here (at the consumer) so handlers can be tested with a fake
// without a database.
type CinemaRooms interface {
	CreateRoom(ctx context.Context, ownerID, name string) (cinemaroom.Room, error)
	ListRooms(ctx context.Context, accountID string) ([]cinemaroom.RoomSummary, error)
	GetRoom(ctx context.Context, accountID, roomID string) (cinemaroom.RoomDetails, error)
	CreateInvite(ctx context.Context, accountID, roomID string) (cinemaroom.CreatedInvite, error)
	JoinByInvite(ctx context.Context, accountID, code string) (cinemaroom.Room, bool, error)
	LeaveRoom(ctx context.Context, accountID, roomID string) error
	SetSelection(ctx context.Context, accountID, roomID string, contentID *string) (cinemaroom.Room, error)
	SetFilmManager(ctx context.Context, actorID, roomID, accountID string) (cinemaroom.Member, error)
	RevokeFilmManager(ctx context.Context, actorID, roomID, accountID string) (cinemaroom.Member, error)
}

// Authenticator validates a bearer token and returns the authenticated
// account. It is satisfied by the identity module's Service, so there is a
// single source of truth for authentication.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (identity.Account, error)
}

// AccountDirectory resolves account ids to their email address. It is defined
// here (at the consumer) so cinemaroom depends on behaviour, not on the
// identity module's concrete type, and can be faked in tests. It is satisfied
// by the identity module's Service. It is optional: when it is not wired, room
// members are returned without their email, and the rest of the response is
// unaffected.
//
// Exposing an email here is deliberate and bounded: it is only used for the
// member list of a room the caller is already a member of, so it never leaks an
// account's address to an outsider.
type AccountDirectory interface {
	EmailsByIDs(ctx context.Context, ids []string) (map[string]string, error)
}

// Router serves the cinemaroom HTTP API. It is registered on the server mux.
type Router struct {
	service CinemaRooms
	auth    Authenticator
	logger  *slog.Logger

	// directory resolves member emails for the room-details response. It is
	// optional; nil means emails are omitted.
	directory AccountDirectory
}

// New builds the cinemaroom HTTP router on top of the cinemaroom service and
// the identity authenticator.
func New(service CinemaRooms, auth Authenticator, logger *slog.Logger) *Router {
	return &Router{service: service, auth: auth, logger: logger}
}

// SetAccountDirectory wires the account directory used to enrich the room
// member list with emails. It is a setter rather than a constructor parameter
// to keep the existing New signature (and its callers) unchanged, and because
// the capability is optional. The composition root calls it once at startup.
func (r *Router) SetAccountDirectory(directory AccountDirectory) {
	r.directory = directory
}

// RegisterRoutes attaches the cinemaroom routes to the mux.
func (r *Router) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /cinema-rooms", r.requireAuth(r.handleCreateRoom))
	mux.HandleFunc("GET /cinema-rooms", r.requireAuth(r.handleListRooms))
	mux.HandleFunc("GET /cinema-rooms/{room_id}", r.requireAuth(r.handleGetRoom))
	mux.HandleFunc("POST /cinema-rooms/{room_id}/invites", r.requireAuth(r.handleCreateInvite))
	mux.HandleFunc("POST /cinema-room-invites/join", r.requireAuth(r.handleJoinByInvite))
	mux.HandleFunc("DELETE /cinema-rooms/{room_id}/membership", r.requireAuth(r.handleLeaveRoom))
	mux.HandleFunc("PUT /cinema-rooms/{room_id}/selection", r.requireAuth(r.handleSetSelection))
	// Film-manager delegation: the owner assigns or revokes the right to choose
	// the room's film. Both are owner-only and enforced by the service.
	mux.HandleFunc("PUT /cinema-rooms/{room_id}/film-manager", r.requireAuth(r.handleSetFilmManager))
	mux.HandleFunc("DELETE /cinema-rooms/{room_id}/film-manager/{account_id}", r.requireAuth(r.handleRevokeFilmManager))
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

package realtime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// Authenticator validates a bearer token and returns the authenticated account.
// It is satisfied by the identity module's Service, so there is a single source
// of truth for authentication and realtime never implements its own.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (identity.Account, error)
}

// Server is the realtime transport: it accepts WebSocket connections,
// authenticates them, records subscriptions and delivers outbox events to them.
// It owns the hub and the delivery loop.
type Server struct {
	hub       *Hub
	access    AccessChecker
	auth      Authenticator
	cfg       Config
	logger    *slog.Logger
	deliverer *Deliverer
}

// NewServer builds the realtime server on top of the identity authenticator and
// the module access checker.
func NewServer(auth Authenticator, access AccessChecker, cfg Config, logger *slog.Logger) *Server {
	cfg = cfg.normalize()
	return &Server{
		hub:    NewHub(cfg, logger),
		access: access,
		auth:   auth,
		cfg:    cfg,
		logger: logger,
	}
}

// SetDeliverer configures the delivery loop with the outbox reader and an
// optional listener. Passing a nil listener leaves the loop driven by its
// reconcile timer only.
func (s *Server) SetDeliverer(store OutboxReader, listener OutboxListener) {
	s.deliverer = NewDeliverer(store, listener, s.hub, s.cfg, s.logger)
}

// Run drives the delivery loop until ctx ends. It is meant to be called in its
// own goroutine from the server's startup. It is a no-op when no deliverer was
// configured.
func (s *Server) Run(ctx context.Context) {
	if s.deliverer == nil {
		return
	}
	s.deliverer.Run(ctx)
}

// CloseAll closes every live connection. It is called on shutdown so no
// WebSocket outlives the process, and so the delivery loop stops delivering to
// dead sockets.
func (s *Server) CloseAll() {
	s.hub.CloseAll()
}

// RegisterRoutes attaches the realtime WebSocket endpoint to the mux. It
// implements the httpserver.Router contract.
func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /realtime", s.handleWS)
}

// handleWS authenticates the upgrade request and, on success, upgrades it to a
// WebSocket and serves it until the peer disconnects. Authentication uses the
// same bearer token and the same identity Service as the REST API; the token is
// read from the Authorization header, never from the URL, so it does not leak
// into logs or intermediaries.
func (s *Server) handleWS(w http.ResponseWriter, req *http.Request) {
	token, ok := bearerToken(req)
	if !ok {
		writeError(w, s.logger, http.StatusUnauthorized, "unauthorized", "missing or malformed bearer token")
		return
	}

	account, err := s.auth.Authenticate(req.Context(), token)
	if err != nil {
		if errors.Is(err, identity.ErrInvalidToken) {
			writeError(w, s.logger, http.StatusUnauthorized, "unauthorized", "invalid or expired session")
			return
		}
		s.logger.ErrorContext(req.Context(), "realtime authenticate failed", "error", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	// Origin verification is disabled deliberately. Authentication is by a
	// bearer token in the Authorization header, which a browser cannot set on a
	// cross-site WebSocket handshake, so the CSRF scenario that origin checking
	// defends against does not apply. Native clients, the primary consumers,
	// send no Origin. This decision is documented in the README.
	ws, err := websocket.Accept(w, req, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		// Accept already wrote an HTTP error response.
		s.logger.WarnContext(req.Context(), "realtime upgrade failed", "error", err)
		return
	}

	c := newConn(newConnectionID(), account.ID, ws, s.hub, s.access, s.cfg, s.logger)
	c.serve()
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

// errorResponse is the uniform JSON error envelope used for pre-upgrade HTTP
// failures, matching the rest of the API.
type errorResponse struct {
	Error errorBodyHTTP `json:"error"`
}

type errorBodyHTTP struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, logger *slog.Logger, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(errorResponse{Error: errorBodyHTTP{Code: code, Message: message}}); err != nil {
		logger.Error("write realtime error response", "error", err)
	}
}

// newConnectionID returns a random RFC 4122 version 4 UUID string, used to
// identify a connection in logs and in the connected frame. It is generated
// locally; ids are not business identifiers.
func newConnectionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand is the only source; a failure is unrecoverable and
		// practically impossible, so fall back to a fixed sentinel rather than
		// panic in a request path.
		return "00000000-0000-4000-8000-000000000000"
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10

	var sb strings.Builder
	sb.Grow(36)
	const hexDigits = "0123456789abcdef"
	for i, c := range b {
		switch i {
		case 4, 6, 8, 10:
			sb.WriteByte('-')
		}
		sb.WriteByte(hexDigits[c>>4])
		sb.WriteByte(hexDigits[c&0x0f])
	}
	return sb.String()
}

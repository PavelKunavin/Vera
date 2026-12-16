// Package httpserver builds and runs the Vera HTTP server.
//
// It registers the built-in health endpoints, lets modules contribute their
// own routes through a Router, applies sensible timeouts and exposes a
// blocking Serve method plus a graceful Shutdown.
package httpserver

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/health"
)

// Router is implemented by modules that contribute HTTP routes. RegisterRoutes
// is called once when the server is built, with the server's mux.
type Router interface {
	RegisterRoutes(mux *http.ServeMux)
}

// Server owns the HTTP listener and the underlying net/http server.
type Server struct {
	http   *http.Server
	logger *slog.Logger
}

// New builds the HTTP server for the given address and timeouts. It registers
// the health endpoints and then every provided Router, so modules attach their
// routes without httpserver knowing their details.
func New(
	addr string,
	readTimeout, writeTimeout, idleTimeout time.Duration,
	handlers *health.Handlers,
	logger *slog.Logger,
	routers ...Router,
) *Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", handlers.Live)
	mux.HandleFunc("GET /health/ready", handlers.Ready)
	for _, r := range routers {
		r.RegisterRoutes(mux)
	}

	// Temporary, read-only access diagnostics for the Android auth timeouts:
	// log receipt and completion (status + duration) for POST /auth/register and
	// POST /auth/login only. All other routes (including the hijackable WebSocket
	// route) pass through this wrapper untouched.
	handler := withAuthAccessLog(logger, mux)

	return &Server{
		http: &http.Server{
			Addr:              addr,
			Handler:           handler,
			ReadHeaderTimeout: readTimeout,
			ReadTimeout:       readTimeout,
			WriteTimeout:      writeTimeout,
			IdleTimeout:       idleTimeout,
			ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
		},
		logger: logger,
	}
}

// Serve listens on the configured address and blocks until the server stops.
// It returns nil when the server is shut down cleanly, and an error for any
// other outcome.
func (s *Server) Serve() error {
	s.logger.Info("http server listening", "addr", s.http.Addr)

	ln, err := net.Listen("tcp", s.http.Addr)
	if err != nil {
		return err
	}
	defer ln.Close()

	err = s.http.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown gracefully stops the server, waiting up to timeout for in-flight
// requests to finish.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.http.Shutdown(ctx)
}

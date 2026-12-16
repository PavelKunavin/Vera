package httpserver

import (
	"log/slog"
	"net/http"
	"time"
)

// Diagnostic auth paths. Access logging is deliberately limited to these two
// endpoints while investigating the Android register/login timeouts; every
// other route is passed through with no wrapper and no logging.
const (
	authRegisterPath = "/auth/register"
	authLoginPath    = "/auth/login"
)

// isDiagnosticAuthRequest reports whether r targets one of the endpoints whose
// access is logged. It matches the method as well as the path, because the
// identity routes are registered as "POST /auth/register" and "POST /auth/login".
func isDiagnosticAuthRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	switch r.URL.Path {
	case authRegisterPath, authLoginPath:
		return true
	default:
		return false
	}
}

// withAuthAccessLog wraps next so that a request to a diagnostic auth path logs
// receipt (before handling) and completion (final status and total duration)
// after handling. Requests to any other path are forwarded untouched.
//
// It logs only the method, path, status and duration. It never logs request or
// response bodies, the email, the password, tokens, the Authorization header,
// cookies or any other credential, because none of those values are passed to
// the logger.
func withAuthAccessLog(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isDiagnosticAuthRequest(r) {
			next.ServeHTTP(w, r)
			return
		}

		start := time.Now()
		logger.InfoContext(r.Context(), "auth request received",
			"method", r.Method,
			"path", r.URL.Path,
		)

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		logger.InfoContext(r.Context(), "auth request completed",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

// statusRecorder captures the status code written by the wrapped handler so the
// access log can report the final status without the handler cooperating.
//
// The default status is 200: net/http sends "200 OK" implicitly when a handler
// writes a body without calling WriteHeader.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

// WriteHeader records the status and delegates to the underlying writer. Only
// the first call is honoured, matching net/http semantics.
func (s *statusRecorder) WriteHeader(status int) {
	if s.wroteHeader {
		return
	}
	s.status = status
	s.wroteHeader = true
	s.ResponseWriter.WriteHeader(status)
}

// Write records the implicit 200 if the handler never called WriteHeader, then
// delegates.
func (s *statusRecorder) Write(b []byte) (int, error) {
	if !s.wroteHeader {
		s.status = http.StatusOK
		s.wroteHeader = true
	}
	return s.ResponseWriter.Write(b)
}

// Unwrap exposes the underlying writer so http.ResponseController (Flush,
// Hijack, deadlines) keeps working through the wrapper.
func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

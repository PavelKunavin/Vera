// Package httpapi is the HTTP transport adapter for the catalog module.
//
// It exposes the read-only catalog API: listing content, reading one entry and
// reading a series' seasons and a season's episodes. It translates query
// parameters into catalog.Service calls and maps the service's sentinel errors
// to stable HTTP status codes and the uniform JSON error envelope used across
// the API. It contains no business rules: those live in the catalog package.
//
// The catalog read API is public: browsing the catalog does not require a
// session, and in particular does not require any cinema room ownership. That
// is why this adapter, unlike the cinemaroom one, has no authenticator
// dependency. Hidden or unpublished content is never returned, so making the
// endpoint public does not disclose anything the catalog does not intend to
// publish.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// Catalog is the subset of the catalog module the HTTP layer needs. It is
// defined here (at the consumer) so handlers can be tested with a fake without
// a database, and so the transport layer depends on behaviour rather than a
// concrete type.
type Catalog interface {
	ListContents(ctx context.Context, filter catalog.ListFilter) ([]catalog.Content, catalog.Page, error)
	GetContent(ctx context.Context, id string) (catalog.Content, error)
	ListSeasons(ctx context.Context, contentID string, limit, offset int) ([]catalog.Season, catalog.Page, error)
	ListEpisodes(ctx context.Context, seasonID string, limit, offset int) ([]catalog.Episode, catalog.Page, error)

	// Administrative film operations. They are only reachable through the
	// admin authorization wrapper below.
	CreateFilm(ctx context.Context, p catalog.FilmParams) (catalog.FilmBinding, error)
	EditFilm(ctx context.Context, id string, p catalog.FilmParams) (catalog.FilmBinding, error)
	PublishFilm(ctx context.Context, id string) (catalog.FilmBinding, error)
	UnpublishFilm(ctx context.Context, id string) (catalog.FilmBinding, error)
	GetFilm(ctx context.Context, id string) (catalog.FilmBinding, error)
	ListFilms(ctx context.Context, filter catalog.AdminFilter) ([]catalog.FilmBinding, catalog.Page, error)
}

// Authenticator validates a bearer token and returns the authenticated account.
// It is satisfied by the identity module's Service, so there is a single source
// of truth for authentication (and for the account's role).
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (identity.Account, error)
}

// Router serves the catalog HTTP API. It is registered on the server mux.
type Router struct {
	service Catalog
	auth    Authenticator
	logger  *slog.Logger
}

// New builds the catalog HTTP router. The authenticator is used only by the
// administrative routes; the public read routes do not require it.
func New(service Catalog, auth Authenticator, logger *slog.Logger) *Router {
	return &Router{service: service, auth: auth, logger: logger}
}

// RegisterRoutes attaches the catalog routes to the mux. The public read routes
// are unprefixed; the administrative routes live under /admin and are wrapped
// with requireAdmin, so an ordinary account can never reach them.
func (r *Router) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /catalog", r.handleListContent)
	mux.HandleFunc("GET /catalog/{content_id}", r.handleGetContent)
	mux.HandleFunc("GET /catalog/{content_id}/seasons", r.handleListSeasons)
	mux.HandleFunc("GET /catalog/seasons/{season_id}/episodes", r.handleListEpisodes)

	// Administrative film management. Go's ServeMux routes the more specific
	// "/admin/..." patterns distinctly from the public "/catalog..." ones.
	mux.HandleFunc("GET /admin/catalog/films", r.requireAdmin(r.handleAdminListFilms))
	mux.HandleFunc("POST /admin/catalog/films", r.requireAdmin(r.handleAdminCreateFilm))
	mux.HandleFunc("GET /admin/catalog/films/{film_id}", r.requireAdmin(r.handleAdminGetFilm))
	mux.HandleFunc("PUT /admin/catalog/films/{film_id}", r.requireAdmin(r.handleAdminEditFilm))
	mux.HandleFunc("POST /admin/catalog/films/{film_id}/publish", r.requireAdmin(r.handleAdminPublishFilm))
	mux.HandleFunc("POST /admin/catalog/films/{film_id}/unpublish", r.requireAdmin(r.handleAdminUnpublishFilm))
}

// authedHandler is a handler that runs only after successful authentication,
// receiving the authenticated account.
type authedHandler func(w http.ResponseWriter, req *http.Request, account identity.Account)

// requireAdmin wraps a handler, enforcing a valid bearer token belonging to an
// administrator before it runs. A missing, malformed or invalid token yields
// 401; a valid token whose account is not an administrator yields 403. The
// check is server-side and never trusts a value from the client.
func (r *Router) requireAdmin(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if r.auth == nil {
			// No authenticator configured: the administrative API is disabled
			// rather than accidentally open.
			writeError(w, r.logger, http.StatusForbidden, "forbidden", "administrative catalog API is disabled")
			return
		}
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
		if !account.IsAdmin() {
			writeError(w, r.logger, http.StatusForbidden, "forbidden", "administrator role required")
			return
		}
		next(w, req, account)
	}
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

// pageParams holds the validated pagination parameters of a request.
type pageParams struct {
	limit  int
	offset int
}

// parsePageParams reads the optional "limit" and "offset" query parameters and
// parses the optional "type" filter. A malformed or out-of-range value yields a
// 400 with the given error and reports false, so the handler returns without
// calling the service. The page-size bounds themselves are enforced by the
// service, so a value that is syntactically valid but too large is rejected
// there and mapped to the same 400.
func parsePageParams(w http.ResponseWriter, req *http.Request, logger *slog.Logger) (pageParams, catalog.ContentType, bool) {
	limit, ok := parseNonNegativeInt(w, req, logger, "limit")
	if !ok {
		return pageParams{}, "", false
	}
	offset, ok := parseNonNegativeInt(w, req, logger, "offset")
	if !ok {
		return pageParams{}, "", false
	}

	rawType := strings.TrimSpace(req.URL.Query().Get("type"))
	contentType := catalog.ContentType(rawType)
	if rawType != "" && !contentType.Valid() {
		writeError(w, logger, http.StatusBadRequest, "invalid_query",
			"type must be one of movie, series")
		return pageParams{}, "", false
	}

	return pageParams{limit: limit, offset: offset}, contentType, true
}

// parseNonNegativeInt reads an optional query parameter as a non-negative
// integer. An absent parameter yields 0 (meaning "use the default"). A
// non-integer, negative or overflowing value yields a 400 and reports false.
func parseNonNegativeInt(w http.ResponseWriter, req *http.Request, logger *slog.Logger, name string) (int, bool) {
	raw := strings.TrimSpace(req.URL.Query().Get(name))
	if raw == "" {
		return 0, true
	}
	// ParseInt with a bit size of 32 keeps the value in a sane range and
	// rejects absurd inputs; any negative value is rejected explicitly.
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n < 0 {
		writeError(w, logger, http.StatusBadRequest, "invalid_query",
			name+" must be a non-negative integer")
		return 0, false
	}
	return int(n), true
}

// isNotFoundErr reports whether err is the catalog's public not-found sentinel.
func isNotFoundErr(err error) bool {
	return errors.Is(err, catalog.ErrNotFound)
}

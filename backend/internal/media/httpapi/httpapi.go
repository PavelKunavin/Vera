// Package httpapi is the HTTP transport adapter for the media module.
//
// It authenticates requests through the existing identity module (it never
// implements its own session handling), translates uploads and reads into
// media.Service calls and maps the service's sentinel errors to stable HTTP
// status codes and the uniform JSON error envelope used across the API. It
// contains no storage rules: those live in the media package.
//
// Authorization is enforced here, because the media module itself has no notion
// of accounts or roles:
//
//   - uploading an asset requires an administrator account (the same rule the
//     catalog's administrative write API uses);
//   - delivering the video of a viewing session is allowed only to an account
//     that may see that session (its organiser or a member of its room), which
//     viewing already enforces, and only while the session is active. A
//     session cannot be active without a valid, non-expired licence for the
//     content, so this is where the licence and territory conditions are
//     honoured for delivery: the video is never served outside a licensed,
//     running session, and never to an outsider;
//   - poster images are part of the public catalog, so serving a poster by its
//     id is public, exactly like the catalog read API.
//
// Uploads stream: the request body is written to the blobstore as it arrives,
// so a large film is never buffered in memory and never stored in PostgreSQL.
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
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/media"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// Media is the subset of the media module the HTTP layer needs. It is defined
// here (at the consumer) so handlers can be tested with a fake without a
// database or a filesystem.
type Media interface {
	Upload(ctx context.Context, p media.UploadParams, r io.Reader, replace bool) (media.Asset, error)
	Get(ctx context.Context, id string) (media.Asset, error)
	ListByContent(ctx context.Context, contentID string) ([]media.Asset, error)
	Open(ctx context.Context, assetID string) (io.ReadSeekCloser, media.Asset, error)
	Delete(ctx context.Context, id string) (media.Asset, error)
}

// Authenticator validates a bearer token and returns the authenticated account.
// It is satisfied by the identity module's Service.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (identity.Account, error)
}

// Catalog resolves a content entry and its media reference. The media adapter
// uses it to verify that a content exists before binding an asset and to find
// the asset id a content's video points at. The catalog remains the single
// source of truth for which asset a film uses; the media module owns the bytes.
type Catalog interface {
	GetContent(ctx context.Context, id string) (catalog.Content, error)
}

// ViewingSessions resolves a session and authorizes the caller. GetSession
// already encodes the access rule (organiser or member of the session's room)
// and returns viewing.ErrNotFound for a caller without access, so the adapter
// never discloses a session to an outsider.
type ViewingSessions interface {
	GetSession(ctx context.Context, accountID, sessionID string) (viewing.SessionDetails, error)
}

// Router serves the media HTTP API. It is registered on the server mux.
type Router struct {
	service Media
	catalog Catalog
	viewing ViewingSessions
	auth    Authenticator
	logger  *slog.Logger
}

// New builds the media HTTP router.
func New(service Media, catalogAccess Catalog, viewingAccess ViewingSessions, auth Authenticator, logger *slog.Logger) *Router {
	return &Router{service: service, catalog: catalogAccess, viewing: viewingAccess, auth: auth, logger: logger}
}

// RegisterRoutes attaches the media routes to the mux.
//
//   - POST /admin/catalog/media      upload an asset (administrator only)
//   - GET  /media/posters/{asset_id} serve a poster image (public)
//   - GET  /viewing-sessions/{session_id}/video  serve a session's video
//
// Go's ServeMux routes "/viewing-sessions/..." patterns registered here and in
// the viewing adapter distinctly by method+path, so the two coexist.
func (r *Router) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /admin/catalog/media", r.requireAdmin(r.handleUpload))
	mux.HandleFunc("GET /media/posters/{asset_id}", r.handlePoster)
	mux.HandleFunc("GET /viewing-sessions/{session_id}/video", r.requireAuth(r.handleSessionVideo))
}

// authedHandler is a handler that runs only after successful authentication,
// receiving the authenticated account.
type authedHandler func(w http.ResponseWriter, req *http.Request, account identity.Account)

// requireAuth wraps a handler, enforcing a valid bearer token before it runs.
func (r *Router) requireAuth(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		account, ok := r.authenticate(w, req)
		if !ok {
			return
		}
		next(w, req, account)
	}
}

// requireAdmin wraps a handler, additionally requiring the authenticated account
// to be an administrator. The check is server-side and never trusts a value
// from the client.
func (r *Router) requireAdmin(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		account, ok := r.authenticate(w, req)
		if !ok {
			return
		}
		if !account.IsAdmin() {
			writeError(w, r.logger, http.StatusForbidden, "forbidden", "administrator role required")
			return
		}
		next(w, req, account)
	}
}

// authenticate resolves the bearer token to an account, writing the appropriate
// error and reporting false on failure.
func (r *Router) authenticate(w http.ResponseWriter, req *http.Request) (identity.Account, bool) {
	if r.auth == nil {
		writeError(w, r.logger, http.StatusUnauthorized, "unauthorized", "authentication is not configured")
		return identity.Account{}, false
	}
	token, ok := bearerToken(req)
	if !ok {
		writeError(w, r.logger, http.StatusUnauthorized, "unauthorized", "missing or malformed bearer token")
		return identity.Account{}, false
	}
	account, err := r.auth.Authenticate(req.Context(), token)
	if err != nil {
		if errors.Is(err, identity.ErrInvalidToken) {
			writeError(w, r.logger, http.StatusUnauthorized, "unauthorized", "invalid or expired session")
			return identity.Account{}, false
		}
		r.logger.ErrorContext(req.Context(), "authenticate failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return identity.Account{}, false
	}
	return account, true
}

// assetResponse is the public view of an asset. It never carries the storage
// key or any internal path: only the id a caller needs to reference the asset
// and its descriptive metadata.
type assetResponse struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	ContentID        string `json:"contentId,omitempty"`
	OriginalFilename string `json:"originalFilename"`
	ContentType      string `json:"contentType"`
	SizeBytes        int64  `json:"sizeBytes"`
	CreatedAt        string `json:"createdAt"`
}

func assetToResponse(a media.Asset) assetResponse {
	resp := assetResponse{
		ID:               a.ID,
		Kind:             string(a.Kind),
		OriginalFilename: a.OriginalFilename,
		ContentType:      a.ContentType,
		SizeBytes:        a.SizeBytes,
		CreatedAt:        a.CreatedAt.UTC().Format(time.RFC3339),
	}
	if a.ContentID != nil {
		resp.ContentID = *a.ContentID
	}
	return resp
}

// handleUpload stores one asset. It is administrator-only. The metadata travels
// in the query string ("kind", optional "contentId", "replace") and the file
// name in the "X-Vera-Filename" header; the body is the raw file bytes, streamed
// straight to the blobstore. Declared type comes from the request's
// Content-Type.
func (r *Router) handleUpload(w http.ResponseWriter, req *http.Request, account identity.Account) {
	query := req.URL.Query()
	kind := media.Kind(strings.TrimSpace(query.Get("kind")))
	if !kind.Valid() {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_kind", "kind must be one of poster, video")
		return
	}

	replace, err := parseBoolQuery(query.Get("replace"))
	if err != nil {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_query", "replace must be true or false")
		return
	}

	var contentID *string
	if raw := strings.TrimSpace(query.Get("contentId")); raw != "" {
		contentID = &raw
	}

	// The declared type is the request body's Content-Type. The media service
	// validates it against the allowlist for the kind; it never trusts the
	// value blindly.
	contentType := strings.TrimSpace(req.Header.Get("Content-Type"))

	filename := strings.TrimSpace(req.Header.Get("X-Vera-Filename"))
	if filename == "" {
		filename = strings.TrimSpace(query.Get("filename"))
	}

	// Bound the stream so an over-size upload is refused while it is still
	// being read, before it is fully stored. The limit is one byte over the
	// service maximum so the service can distinguish "exactly at limit" from
	// "over limit".
	body := http.MaxBytesReader(w, req.Body, r.maxUpload()+1)

	asset, err := r.service.Upload(req.Context(), media.UploadParams{
		Kind:             kind,
		ContentID:        contentID,
		OriginalFilename: filename,
		ContentType:      contentType,
		CreatedBy:        account.ID,
	}, body, replace)
	if err != nil {
		r.writeUploadError(w, req, err)
		return
	}
	writeJSON(w, r.logger, http.StatusCreated, assetToResponse(asset))
}

// writeUploadError maps an upload failure to a stable status code.
func (r *Router) writeUploadError(w http.ResponseWriter, req *http.Request, err error) {
	var maxErr *http.MaxBytesError
	switch {
	case errors.As(err, &maxErr), errors.Is(err, media.ErrTooLarge):
		writeError(w, r.logger, http.StatusRequestEntityTooLarge, "request_too_large", "the uploaded file is too large")
	case errors.Is(err, media.ErrUnsupportedType):
		writeError(w, r.logger, http.StatusUnsupportedMediaType, "unsupported_type", "the file type is not allowed for this media kind")
	case errors.Is(err, media.ErrConflict):
		writeError(w, r.logger, http.StatusConflict, "asset_exists", "an asset of this kind already exists for the content")
	case errors.Is(err, media.ErrInvalidInput):
		writeError(w, r.logger, http.StatusBadRequest, "invalid_input", "the upload is not valid")
	case errors.Is(err, media.ErrNotFound):
		writeError(w, r.logger, http.StatusNotFound, "not_found", "content not found")
	default:
		r.logger.ErrorContext(req.Context(), "upload media failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

// handlePoster serves a poster image by asset id. Posters are public catalog
// data, so this route needs no authentication; a non-poster asset is not
// disclosed and yields 404.
func (r *Router) handlePoster(w http.ResponseWriter, req *http.Request) {
	assetID := req.PathValue("asset_id")
	asset, err := r.service.Get(req.Context(), assetID)
	if err != nil {
		r.writeDeliveryError(w, req, err)
		return
	}
	if asset.Kind != media.KindPoster {
		// Do not serve videos from the public poster route.
		writeError(w, r.logger, http.StatusNotFound, "not_found", "poster not found")
		return
	}
	r.serveAsset(w, req, asset)
}

// handleSessionVideo serves the video of a viewing session. The caller must be
// able to see the session (organiser or room member) and the session must be
// active; the solution is licence- and territory-gated by construction, because
// a session only becomes active after an availability check allowed it. The
// response supports HTTP Range so a player can seek and resume without
// downloading the whole film.
func (r *Router) handleSessionVideo(w http.ResponseWriter, req *http.Request, account identity.Account) {
	sessionID := req.PathValue("session_id")

	details, err := r.viewing.GetSession(req.Context(), account.ID, sessionID)
	if err != nil {
		if errors.Is(err, viewing.ErrNotFound) {
			writeError(w, r.logger, http.StatusNotFound, "not_found", "viewing session not found")
			return
		}
		r.logger.ErrorContext(req.Context(), "get session for video failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	// Only a running session has a playable video. A pending/ready/finished
	// session has nothing to deliver.
	if details.Status != viewing.StatusActive {
		writeError(w, r.logger, http.StatusConflict, "playback_unavailable", "the session is not active")
		return
	}
	// This first version delivers movie sessions. An episode session selects a
	// single episode whose media is a separate concern; it is refused rather
	// than serving the wrong file.
	if details.EpisodeID != nil {
		writeError(w, r.logger, http.StatusNotFound, "not_found", "no video is available for this session")
		return
	}

	asset, err := r.resolveContentVideo(req.Context(), details.ContentID)
	if err != nil {
		r.writeDeliveryError(w, req, err)
		return
	}
	r.serveAsset(w, req, asset)
}

// resolveContentVideo finds the media asset a content's video points at, through
// the catalog (which owns the reference) and the media module (which owns the
// bytes). A content without a bound video is ErrNotFound.
func (r *Router) resolveContentVideo(ctx context.Context, contentID string) (media.Asset, error) {
	content, err := r.catalog.GetContent(ctx, contentID)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			return media.Asset{}, media.ErrNotFound
		}
		return media.Asset{}, err
	}
	if content.VideoSource == nil || strings.TrimSpace(*content.VideoSource) == "" {
		return media.Asset{}, media.ErrNotFound
	}
	asset, err := r.service.Get(ctx, strings.TrimSpace(*content.VideoSource))
	if err != nil {
		return media.Asset{}, err
	}
	if asset.Kind != media.KindVideo {
		return media.Asset{}, media.ErrNotFound
	}
	return asset, nil
}

// serveAsset streams an asset's bytes with full HTTP Range support. The reader
// is a seekable stream, so http.ServeContent serves a Range request by reading
// only the requested slice; the whole file is never loaded into memory. The
// Content-Type is the validated one stored with the asset, and answers are
// marked non-cacheable to avoid a stale asset after a replacement.
func (r *Router) serveAsset(w http.ResponseWriter, req *http.Request, asset media.Asset) {
	reader, _, err := r.service.Open(req.Context(), asset.ID)
	if err != nil {
		r.writeDeliveryError(w, req, err)
		return
	}
	defer reader.Close()

	// The stored size is authoritative for the response length; ServeContent
	// derives ranges from it. An unset Last-Modified keeps a replaced asset
	// from being served from a stale cache.
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Disposition", "inline")

	http.ServeContent(w, req, asset.OriginalFilename, asset.CreatedAt, reader)
}

// writeDeliveryError maps a delivery failure to a stable status code.
func (r *Router) writeDeliveryError(w http.ResponseWriter, req *http.Request, err error) {
	if errors.Is(err, media.ErrNotFound) {
		writeError(w, r.logger, http.StatusNotFound, "not_found", "media not found")
		return
	}
	r.logger.ErrorContext(req.Context(), "serve media failed", "error", err)
	writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
}

// maxUpload is the configured upload limit, read back from the service. The
// service exposes it as a method so the adapter and the service agree on one
// value.
func (r *Router) maxUpload() int64 {
	if lister, ok := r.service.(interface{ MaxUploadBytes() int64 }); ok {
		if v := lister.MaxUploadBytes(); v > 0 {
			return v
		}
	}
	return media.DefaultMaxUploadBytes
}

// parseBoolQuery parses an optional boolean query parameter. An absent value is
// false.
func parseBoolQuery(raw string) (bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, nil
	}
	return strconv.ParseBool(raw)
}

// bearerToken extracts the token from an "Authorization: Bearer <token>"
// header. It never logs the token.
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

func writeError(w http.ResponseWriter, logger *slog.Logger, status int, code, message string) {
	writeJSON(w, logger, status, errorResponse{Error: errorBody{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, logger *slog.Logger, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		logger.Error("write json response", "error", err)
	}
}

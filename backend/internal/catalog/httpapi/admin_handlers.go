package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// maxAdminBodyBytes bounds the size of an administrative JSON request body.
// Film metadata is small, so this is deliberately generous but finite.
const maxAdminBodyBytes = 16 * 1024

// filmRequest is the body of the administrative create/edit film endpoints.
// Every optional field is a pointer so "absent" is distinguishable from a real
// zero value (an edit replaces the optional fields it is given).
type filmRequest struct {
	Title                 string  `json:"title"`
	Description           string  `json:"description"`
	Poster                *string `json:"poster"`
	ReleaseYear           *int    `json:"releaseYear"`
	DurationMS            *int64  `json:"durationMs"`
	VideoSource           *string `json:"videoSource"`
	LicenseTermsVersionID *string `json:"licenseTermsVersionId"`
}

// filmResponse is the administrative view of a film: the content plus its
// licence-terms binding. Unlike the public content response it also exposes the
// video-source reference, which an administrator manages but which is never
// part of the public catalog.
type filmResponse struct {
	contentResponse
	VideoSource           *string `json:"videoSource,omitempty"`
	LicenseTermsVersionID *string `json:"licenseTermsVersionId,omitempty"`
}

// filmListResponse is the body of the administrative film list.
type filmListResponse struct {
	Items  []filmResponse `json:"items"`
	Limit  int            `json:"limit"`
	Offset int            `json:"offset"`
}

func filmToResponse(b catalog.FilmBinding) filmResponse {
	return filmResponse{
		contentResponse:       contentToResponse(b.Content),
		VideoSource:           b.Content.VideoSource,
		LicenseTermsVersionID: b.LicenseTermsVersionID,
	}
}

// toFilmParams maps a decoded request to catalog.FilmParams. It only normalises
// shape; the catalog service validates the values and maps a bad one to
// ErrInvalidInput.
func toFilmParams(body filmRequest) catalog.FilmParams {
	return catalog.FilmParams{
		Title:                 strings.TrimSpace(body.Title),
		Description:           body.Description,
		Poster:                body.Poster,
		ReleaseYear:           body.ReleaseYear,
		DurationMS:            body.DurationMS,
		VideoSource:           body.VideoSource,
		LicenseTermsVersionID: body.LicenseTermsVersionID,
	}
}

// handleAdminCreateFilm serves POST /admin/catalog/films.
func (r *Router) handleAdminCreateFilm(w http.ResponseWriter, req *http.Request, _ identity.Account) {
	var body filmRequest
	if !decodeAdminJSON(w, req, r.logger, &body) {
		return
	}
	film, err := r.service.CreateFilm(req.Context(), toFilmParams(body))
	if err != nil {
		r.writeAdminError(w, req, "create film", err)
		return
	}
	writeJSON(w, r.logger, http.StatusCreated, filmToResponse(film))
}

// handleAdminEditFilm serves PUT /admin/catalog/films/{film_id}.
func (r *Router) handleAdminEditFilm(w http.ResponseWriter, req *http.Request, _ identity.Account) {
	filmID := req.PathValue("film_id")
	var body filmRequest
	if !decodeAdminJSON(w, req, r.logger, &body) {
		return
	}
	film, err := r.service.EditFilm(req.Context(), filmID, toFilmParams(body))
	if err != nil {
		r.writeAdminError(w, req, "edit film", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, filmToResponse(film))
}

// handleAdminGetFilm serves GET /admin/catalog/films/{film_id}.
func (r *Router) handleAdminGetFilm(w http.ResponseWriter, req *http.Request, _ identity.Account) {
	filmID := req.PathValue("film_id")
	film, err := r.service.GetFilm(req.Context(), filmID)
	if err != nil {
		r.writeAdminError(w, req, "get film", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, filmToResponse(film))
}

// handleAdminListFilms serves GET /admin/catalog/films.
func (r *Router) handleAdminListFilms(w http.ResponseWriter, req *http.Request, _ identity.Account) {
	limit, ok := parseNonNegativeInt(w, req, r.logger, "limit")
	if !ok {
		return
	}
	offset, ok := parseNonNegativeInt(w, req, r.logger, "offset")
	if !ok {
		return
	}
	status := catalog.Status(strings.TrimSpace(req.URL.Query().Get("status")))

	films, page, err := r.service.ListFilms(req.Context(), catalog.AdminFilter{
		Type:   catalog.ContentTypeMovie,
		Status: status,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		r.writeAdminError(w, req, "list films", err)
		return
	}
	items := make([]filmResponse, 0, len(films))
	for _, f := range films {
		items = append(items, filmToResponse(f))
	}
	writeJSON(w, r.logger, http.StatusOK, filmListResponse{
		Items:  items,
		Limit:  page.Limit,
		Offset: page.Offset,
	})
}

// handleAdminPublishFilm serves POST /admin/catalog/films/{film_id}/publish.
func (r *Router) handleAdminPublishFilm(w http.ResponseWriter, req *http.Request, _ identity.Account) {
	filmID := req.PathValue("film_id")
	film, err := r.service.PublishFilm(req.Context(), filmID)
	if err != nil {
		r.writeAdminError(w, req, "publish film", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, filmToResponse(film))
}

// handleAdminUnpublishFilm serves POST /admin/catalog/films/{film_id}/unpublish.
func (r *Router) handleAdminUnpublishFilm(w http.ResponseWriter, req *http.Request, _ identity.Account) {
	filmID := req.PathValue("film_id")
	film, err := r.service.UnpublishFilm(req.Context(), filmID)
	if err != nil {
		r.writeAdminError(w, req, "unpublish film", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, filmToResponse(film))
}

// writeAdminError maps the catalog service's sentinel errors to stable HTTP
// status codes for the administrative endpoints.
func (r *Router) writeAdminError(w http.ResponseWriter, req *http.Request, op string, err error) {
	switch {
	case isNotFoundErr(err):
		writeError(w, r.logger, http.StatusNotFound, "not_found", "film not found")
	case errors.Is(err, catalog.ErrInvalidInput):
		writeError(w, r.logger, http.StatusBadRequest, "invalid_input", "request is not valid")
	case errors.Is(err, catalog.ErrInvalidFilter):
		writeError(w, r.logger, http.StatusBadRequest, "invalid_query",
			"status must be one of available, hidden")
	default:
		r.logger.ErrorContext(req.Context(), op+" failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

// decodeAdminJSON reads and decodes an administrative JSON request body,
// rejecting bodies that are too large, malformed or contain unknown trailing
// data. It reports whether the decode succeeded.
func decodeAdminJSON(w http.ResponseWriter, req *http.Request, logger *slog.Logger, dst any) bool {
	req.Body = http.MaxBytesReader(w, req.Body, maxAdminBodyBytes)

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
	if err := dec.Decode(new(struct{})); err != io.EOF {
		writeError(w, logger, http.StatusBadRequest, "invalid_json", "request body must contain a single JSON object")
		return false
	}
	return true
}

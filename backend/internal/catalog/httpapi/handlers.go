package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
)

// contentResponse is the public view of a catalog entry.
type contentResponse struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Poster      string `json:"poster,omitempty"`
	ReleaseYear *int   `json:"releaseYear,omitempty"`
	DurationMS  *int64 `json:"durationMs,omitempty"`
	Status      string `json:"status"`
	CreatedAt   string `json:"createdAt"`
}

// contentListResponse is the body of GET /catalog. It carries the page that
// was applied so a client can paginate deterministically.
type contentListResponse struct {
	Items  []contentResponse `json:"items"`
	Limit  int               `json:"limit"`
	Offset int               `json:"offset"`
}

// seasonResponse is the public view of a season.
type seasonResponse struct {
	ID          string  `json:"id"`
	ContentID   string  `json:"contentId"`
	Number      int     `json:"number"`
	Title       *string `json:"title,omitempty"`
	Description string  `json:"description"`
}

// seasonListResponse is the body of GET /catalog/{content_id}/seasons.
type seasonListResponse struct {
	Items  []seasonResponse `json:"items"`
	Limit  int              `json:"limit"`
	Offset int              `json:"offset"`
}

// episodeResponse is the public view of an episode.
type episodeResponse struct {
	ID              string `json:"id"`
	SeasonID        string `json:"seasonId"`
	Number          int    `json:"number"`
	Title           string `json:"title"`
	Description     string `json:"description"`
	DurationSeconds *int   `json:"durationSeconds,omitempty"`
	ReleaseDate     string `json:"releaseDate,omitempty"`
}

// episodeListResponse is the body of GET /catalog/seasons/{season_id}/episodes.
type episodeListResponse struct {
	Items  []episodeResponse `json:"items"`
	Limit  int               `json:"limit"`
	Offset int               `json:"offset"`
}

func contentToResponse(c catalog.Content) contentResponse {
	resp := contentResponse{
		ID:          c.ID,
		Type:        string(c.Type),
		Title:       c.Title,
		Description: c.Description,
		ReleaseYear: c.ReleaseYear,
		DurationMS:  c.DurationMS,
		Status:      string(c.Status),
		CreatedAt:   c.CreatedAt.UTC().Format(time.RFC3339),
	}
	if c.Poster != nil {
		resp.Poster = *c.Poster
	}
	return resp
}

func seasonToResponse(s catalog.Season) seasonResponse {
	return seasonResponse{
		ID:          s.ID,
		ContentID:   s.ContentID,
		Number:      s.Number,
		Title:       s.Title,
		Description: s.Description,
	}
}

func episodeToResponse(e catalog.Episode) episodeResponse {
	resp := episodeResponse{
		ID:              e.ID,
		SeasonID:        e.SeasonID,
		Number:          e.Number,
		Title:           e.Title,
		Description:     e.Description,
		DurationSeconds: e.DurationSeconds,
	}
	if e.ReleaseDate != nil {
		resp.ReleaseDate = e.ReleaseDate.UTC().Format("2006-01-02")
	}
	return resp
}

// handleListContent serves GET /catalog.
func (r *Router) handleListContent(w http.ResponseWriter, req *http.Request) {
	params, contentType, ok := parsePageParams(w, req, r.logger)
	if !ok {
		return
	}

	contents, page, err := r.service.ListContents(req.Context(), catalog.ListFilter{
		Type:   contentType,
		Limit:  params.limit,
		Offset: params.offset,
	})
	if err != nil {
		if errors.Is(err, catalog.ErrInvalidFilter) {
			writeError(w, r.logger, http.StatusBadRequest, "invalid_query",
				"limit must be between 1 and 100 and offset must not be negative")
			return
		}
		r.logger.ErrorContext(req.Context(), "list catalog content failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	items := make([]contentResponse, 0, len(contents))
	for _, c := range contents {
		items = append(items, contentToResponse(c))
	}
	writeJSON(w, r.logger, http.StatusOK, contentListResponse{
		Items:  items,
		Limit:  page.Limit,
		Offset: page.Offset,
	})
}

// handleGetContent serves GET /catalog/{content_id}.
func (r *Router) handleGetContent(w http.ResponseWriter, req *http.Request) {
	contentID := req.PathValue("content_id")

	content, err := r.service.GetContent(req.Context(), contentID)
	if err != nil {
		if isNotFoundErr(err) {
			writeError(w, r.logger, http.StatusNotFound, "not_found", "content not found")
			return
		}
		r.logger.ErrorContext(req.Context(), "get catalog content failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	writeJSON(w, r.logger, http.StatusOK, contentToResponse(content))
}

// handleListSeasons serves GET /catalog/{content_id}/seasons.
func (r *Router) handleListSeasons(w http.ResponseWriter, req *http.Request) {
	contentID := req.PathValue("content_id")

	params, _, ok := parsePageParams(w, req, r.logger)
	if !ok {
		return
	}

	seasons, page, err := r.service.ListSeasons(req.Context(), contentID, params.limit, params.offset)
	if err != nil {
		if isNotFoundErr(err) {
			writeError(w, r.logger, http.StatusNotFound, "not_found", "content not found")
			return
		}
		if errors.Is(err, catalog.ErrInvalidFilter) {
			writeError(w, r.logger, http.StatusBadRequest, "invalid_query",
				"limit must be between 1 and 100 and offset must not be negative")
			return
		}
		r.logger.ErrorContext(req.Context(), "list seasons failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	items := make([]seasonResponse, 0, len(seasons))
	for _, s := range seasons {
		items = append(items, seasonToResponse(s))
	}
	writeJSON(w, r.logger, http.StatusOK, seasonListResponse{
		Items:  items,
		Limit:  page.Limit,
		Offset: page.Offset,
	})
}

// handleListEpisodes serves GET /catalog/seasons/{season_id}/episodes.
func (r *Router) handleListEpisodes(w http.ResponseWriter, req *http.Request) {
	seasonID := req.PathValue("season_id")

	params, _, ok := parsePageParams(w, req, r.logger)
	if !ok {
		return
	}

	episodes, page, err := r.service.ListEpisodes(req.Context(), seasonID, params.limit, params.offset)
	if err != nil {
		if isNotFoundErr(err) {
			writeError(w, r.logger, http.StatusNotFound, "not_found", "season not found")
			return
		}
		if errors.Is(err, catalog.ErrInvalidFilter) {
			writeError(w, r.logger, http.StatusBadRequest, "invalid_query",
				"limit must be between 1 and 100 and offset must not be negative")
			return
		}
		r.logger.ErrorContext(req.Context(), "list episodes failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	items := make([]episodeResponse, 0, len(episodes))
	for _, e := range episodes {
		items = append(items, episodeToResponse(e))
	}
	writeJSON(w, r.logger, http.StatusOK, episodeListResponse{
		Items:  items,
		Limit:  page.Limit,
		Offset: page.Offset,
	})
}

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
)

// fakeCatalog is a controllable fake of the Catalog interface. The public read
// functions are exercised by the tests in this file; the administrative
// functions are exercised by admin_handlers_test.go, so they default to
// "should not be called" when a test does not set them.
type fakeCatalog struct {
	listContentsFn func(ctx context.Context, filter catalog.ListFilter) ([]catalog.Content, catalog.Page, error)
	getContentFn   func(ctx context.Context, id string) (catalog.Content, error)
	listSeasonsFn  func(ctx context.Context, contentID string, limit, offset int) ([]catalog.Season, catalog.Page, error)
	listEpisodesFn func(ctx context.Context, seasonID string, limit, offset int) ([]catalog.Episode, catalog.Page, error)

	createFilmFn    func(ctx context.Context, p catalog.FilmParams) (catalog.FilmBinding, error)
	editFilmFn      func(ctx context.Context, id string, p catalog.FilmParams) (catalog.FilmBinding, error)
	publishFilmFn   func(ctx context.Context, id string) (catalog.FilmBinding, error)
	unpublishFilmFn func(ctx context.Context, id string) (catalog.FilmBinding, error)
	getFilmFn       func(ctx context.Context, id string) (catalog.FilmBinding, error)
	listFilmsFn     func(ctx context.Context, filter catalog.AdminFilter) ([]catalog.FilmBinding, catalog.Page, error)
}

func (f fakeCatalog) ListContents(ctx context.Context, filter catalog.ListFilter) ([]catalog.Content, catalog.Page, error) {
	return f.listContentsFn(ctx, filter)
}
func (f fakeCatalog) GetContent(ctx context.Context, id string) (catalog.Content, error) {
	return f.getContentFn(ctx, id)
}
func (f fakeCatalog) ListSeasons(ctx context.Context, contentID string, limit, offset int) ([]catalog.Season, catalog.Page, error) {
	return f.listSeasonsFn(ctx, contentID, limit, offset)
}
func (f fakeCatalog) ListEpisodes(ctx context.Context, seasonID string, limit, offset int) ([]catalog.Episode, catalog.Page, error) {
	return f.listEpisodesFn(ctx, seasonID, limit, offset)
}
func (f fakeCatalog) CreateFilm(ctx context.Context, p catalog.FilmParams) (catalog.FilmBinding, error) {
	return f.createFilmFn(ctx, p)
}
func (f fakeCatalog) EditFilm(ctx context.Context, id string, p catalog.FilmParams) (catalog.FilmBinding, error) {
	return f.editFilmFn(ctx, id, p)
}
func (f fakeCatalog) PublishFilm(ctx context.Context, id string) (catalog.FilmBinding, error) {
	return f.publishFilmFn(ctx, id)
}
func (f fakeCatalog) UnpublishFilm(ctx context.Context, id string) (catalog.FilmBinding, error) {
	return f.unpublishFilmFn(ctx, id)
}
func (f fakeCatalog) GetFilm(ctx context.Context, id string) (catalog.FilmBinding, error) {
	return f.getFilmFn(ctx, id)
}
func (f fakeCatalog) ListFilms(ctx context.Context, filter catalog.AdminFilter) ([]catalog.FilmBinding, catalog.Page, error) {
	return f.listFilmsFn(ctx, filter)
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newTestServer(svc Catalog) *http.ServeMux {
	mux := http.NewServeMux()
	New(svc, nil, discardLogger()).RegisterRoutes(mux)
	return mux
}

func do(t *testing.T, mux *http.ServeMux, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var resp errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode error envelope: %v (body: %s)", err, rec.Body.String())
	}
	return resp.Error.Code
}

func sampleContent() catalog.Content {
	year := 1999
	poster := "poster.png"
	duration := int64(7_200_000)
	return catalog.Content{
		ID:          "11111111-1111-1111-1111-111111111111",
		Type:        catalog.ContentTypeMovie,
		Title:       "The Matrix",
		Description: "desc",
		Poster:      &poster,
		ReleaseYear: &year,
		DurationMS:  &duration,
		Status:      catalog.StatusAvailable,
		CreatedAt:   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

func TestListContentSuccess(t *testing.T) {
	var gotFilter catalog.ListFilter
	mux := newTestServer(fakeCatalog{
		listContentsFn: func(_ context.Context, filter catalog.ListFilter) ([]catalog.Content, catalog.Page, error) {
			gotFilter = filter
			return []catalog.Content{sampleContent()}, catalog.Page{Limit: 20, Offset: 0}, nil
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if gotFilter.Type != "" || gotFilter.Limit != 0 || gotFilter.Offset != 0 {
		t.Errorf("filter = %+v, want zero-value filter", gotFilter)
	}
	var resp contentListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].ID != sampleContent().ID {
		t.Errorf("items = %+v", resp.Items)
	}
	if resp.Limit != 20 || resp.Offset != 0 {
		t.Errorf("page = (%d, %d), want (20, 0)", resp.Limit, resp.Offset)
	}
}

func TestListContentPassesTypeAndPage(t *testing.T) {
	var got catalog.ListFilter
	mux := newTestServer(fakeCatalog{
		listContentsFn: func(_ context.Context, filter catalog.ListFilter) ([]catalog.Content, catalog.Page, error) {
			got = filter
			return []catalog.Content{}, catalog.Page{Limit: filter.Limit, Offset: filter.Offset}, nil
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog?type=series&limit=5&offset=10")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if got.Type != catalog.ContentTypeSeries || got.Limit != 5 || got.Offset != 10 {
		t.Errorf("filter = %+v, want series limit 5 offset 10", got)
	}
}

func TestListContentEmptyIsJSONArray(t *testing.T) {
	mux := newTestServer(fakeCatalog{
		listContentsFn: func(context.Context, catalog.ListFilter) ([]catalog.Content, catalog.Page, error) {
			return []catalog.Content{}, catalog.Page{Limit: 20}, nil
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("empty body = %s, want an empty JSON array", rec.Body.String())
	}
}

func TestListContentInvalidQuery(t *testing.T) {
	mux := newTestServer(fakeCatalog{
		listContentsFn: func(context.Context, catalog.ListFilter) ([]catalog.Content, catalog.Page, error) {
			t.Error("service should not be called for an invalid query")
			return nil, catalog.Page{}, nil
		},
	})

	for _, q := range []string{
		"/catalog?type=documentary",
		"/catalog?limit=-1",
		"/catalog?limit=abc",
		"/catalog?offset=-5",
		"/catalog?offset=x",
		"/catalog?limit=99999999999999999999",
	} {
		rec := do(t, mux, http.MethodGet, q)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", q, rec.Code)
			continue
		}
		if code := errorCode(t, rec); code != "invalid_query" {
			t.Errorf("%s error code = %q, want invalid_query", q, code)
		}
	}
}

func TestListContentInvalidFilterFromService(t *testing.T) {
	mux := newTestServer(fakeCatalog{
		listContentsFn: func(context.Context, catalog.ListFilter) ([]catalog.Content, catalog.Page, error) {
			return nil, catalog.Page{}, catalog.ErrInvalidFilter
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog?limit=500")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_query" {
		t.Errorf("error code = %q, want invalid_query", code)
	}
}

func TestGetContentSuccess(t *testing.T) {
	mux := newTestServer(fakeCatalog{
		getContentFn: func(_ context.Context, id string) (catalog.Content, error) {
			if id != sampleContent().ID {
				t.Errorf("id = %q", id)
			}
			return sampleContent(), nil
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog/"+sampleContent().ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp contentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.ID != sampleContent().ID || resp.Type != "movie" {
		t.Errorf("resp = %+v", resp)
	}
	if resp.DurationMS == nil || *resp.DurationMS != 7_200_000 {
		t.Errorf("durationMs = %v, want 7200000", resp.DurationMS)
	}
}

func TestGetContentNotFound(t *testing.T) {
	mux := newTestServer(fakeCatalog{
		getContentFn: func(context.Context, string) (catalog.Content, error) {
			return catalog.Content{}, catalog.ErrNotFound
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog/00000000-0000-0000-0000-000000000000")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "not_found" {
		t.Errorf("error code = %q, want not_found", code)
	}
}

func TestListSeasonsSuccess(t *testing.T) {
	title := "Season One"
	mux := newTestServer(fakeCatalog{
		listSeasonsFn: func(_ context.Context, contentID string, limit, offset int) ([]catalog.Season, catalog.Page, error) {
			return []catalog.Season{{
				ID:        "22222222-2222-2222-2222-222222222222",
				ContentID: contentID,
				Number:    1,
				Title:     &title,
			}}, catalog.Page{Limit: 20}, nil
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog/11111111-1111-1111-1111-111111111111/seasons")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp seasonListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Number != 1 || resp.Items[0].Title == nil {
		t.Errorf("items = %+v", resp.Items)
	}
}

func TestListSeasonsNotFound(t *testing.T) {
	mux := newTestServer(fakeCatalog{
		listSeasonsFn: func(context.Context, string, int, int) ([]catalog.Season, catalog.Page, error) {
			return nil, catalog.Page{}, catalog.ErrNotFound
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog/00000000-0000-0000-0000-000000000000/seasons")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestListEpisodesSuccess(t *testing.T) {
	duration := 3600
	release := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	mux := newTestServer(fakeCatalog{
		listEpisodesFn: func(_ context.Context, seasonID string, limit, offset int) ([]catalog.Episode, catalog.Page, error) {
			return []catalog.Episode{{
				ID:              "33333333-3333-3333-3333-333333333333",
				SeasonID:        seasonID,
				Number:          1,
				Title:           "Pilot",
				DurationSeconds: &duration,
				ReleaseDate:     &release,
			}}, catalog.Page{Limit: 20}, nil
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog/seasons/22222222-2222-2222-2222-222222222222/episodes")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp episodeListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Title != "Pilot" {
		t.Errorf("items = %+v", resp.Items)
	}
	if resp.Items[0].ReleaseDate != "2020-01-02" {
		t.Errorf("releaseDate = %q, want 2020-01-02", resp.Items[0].ReleaseDate)
	}
}

func TestListEpisodesNotFound(t *testing.T) {
	mux := newTestServer(fakeCatalog{
		listEpisodesFn: func(context.Context, string, int, int) ([]catalog.Episode, catalog.Page, error) {
			return nil, catalog.Page{}, catalog.ErrNotFound
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog/seasons/00000000-0000-0000-0000-000000000000/episodes")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestInternalErrorIsNotLeaked(t *testing.T) {
	mux := newTestServer(fakeCatalog{
		listContentsFn: func(context.Context, catalog.ListFilter) ([]catalog.Content, catalog.Page, error) {
			return nil, catalog.Page{}, errors.New("database exploded: secret:5432")
		},
	})

	rec := do(t, mux, http.MethodGet, "/catalog")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "database exploded") {
		t.Errorf("internal error leaked to client: %s", rec.Body.String())
	}
}

// Ensure the fake satisfies the interface at compile time.
var _ Catalog = fakeCatalog{}

package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	cataloghttp "github.com/PavelKunavin/Vera/backend/internal/catalog/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// Local mirrors of the API response shapes, so the external test package does
// not depend on the adapter's unexported types.
type contentItem struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Status      string `json:"status"`
	DurationMS  *int64 `json:"durationMs"`
}

type contentList struct {
	Items  []contentItem `json:"items"`
	Limit  int           `json:"limit"`
	Offset int           `json:"offset"`
}

type seasonItem struct {
	ID        string `json:"id"`
	ContentID string `json:"contentId"`
	Number    int    `json:"number"`
}

type seasonList struct {
	Items  []seasonItem `json:"items"`
	Limit  int          `json:"limit"`
	Offset int          `json:"offset"`
}

type episodeItem struct {
	ID       string `json:"id"`
	SeasonID string `json:"seasonId"`
	Number   int    `json:"number"`
	Title    string `json:"title"`
}

type episodeList struct {
	Items  []episodeItem `json:"items"`
	Limit  int           `json:"limit"`
	Offset int           `json:"offset"`
}

// newServer builds the real catalog service over an isolated migrated schema
// and wires its router into a mux, so the HTTP stack runs against a real
// PostgreSQL. It also returns the database so a test can insert catalog rows
// directly (there is no create API yet).
func newServer(t *testing.T) (*http.ServeMux, testdb.Database) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	svc := catalog.NewService(db.Pool, catalog.Config{}, discardLogger())

	mux := http.NewServeMux()
	// The public read routes need no authenticator; admin routes are exercised
	// by their own tests.
	cataloghttp.New(svc, nil, discardLogger()).RegisterRoutes(mux)
	return mux, db
}

func do(t *testing.T, mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func seedSeries(t *testing.T, db testdb.Database) (seriesID, seasonID, episodeID string) {
	t.Helper()
	ctx := context.Background()

	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO catalog_contents (content_type, title, status) VALUES ('series', 'Show', 'available') RETURNING id`,
	).Scan(&seriesID); err != nil {
		t.Fatalf("insert series: %v", err)
	}
	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO catalog_seasons (content_id, season_number) VALUES ($1, 1) RETURNING id`, seriesID,
	).Scan(&seasonID); err != nil {
		t.Fatalf("insert season: %v", err)
	}
	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO catalog_episodes (season_id, episode_number, title, duration_seconds)
		 VALUES ($1, 1, 'Pilot', 3600) RETURNING id`, seasonID,
	).Scan(&episodeID); err != nil {
		t.Fatalf("insert episode: %v", err)
	}
	return seriesID, seasonID, episodeID
}

func TestHTTPCatalogListAndDetailFlow(t *testing.T) {
	mux, db := newServer(t)
	ctx := context.Background()

	var seriesID string
	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO catalog_contents (content_type, title, status) VALUES ('series', 'Show', 'available') RETURNING id`,
	).Scan(&seriesID); err != nil {
		t.Fatalf("insert series: %v", err)
	}
	var movieID string
	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO catalog_contents (content_type, title, status, duration_ms) VALUES ('movie', 'Film', 'available', 7200000) RETURNING id`,
	).Scan(&movieID); err != nil {
		t.Fatalf("insert movie: %v", err)
	}
	// A hidden entry must never appear.
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO catalog_contents (content_type, title, status) VALUES ('movie', 'Secret', 'hidden')`,
	); err != nil {
		t.Fatalf("insert hidden movie: %v", err)
	}

	// List.
	rec := do(t, mux, "/catalog")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var list contentList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("items = %d, want 2 (hidden excluded)", len(list.Items))
	}
	for _, it := range list.Items {
		if it.Title == "Secret" {
			t.Fatal("hidden content leaked in list")
		}
	}

	// Filter by type.
	rec = do(t, mux, "/catalog?type=series")
	if rec.Code != http.StatusOK {
		t.Fatalf("filter status = %d, want 200", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode filter: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].ID != seriesID {
		t.Fatalf("filtered items = %+v, want only the series", list.Items)
	}

	// Detail.
	rec = do(t, mux, "/catalog/"+movieID)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var detail contentItem
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Type != "movie" || detail.Title != "Film" {
		t.Errorf("detail = %+v", detail)
	}
	if detail.DurationMS == nil || *detail.DurationMS != 7_200_000 {
		t.Errorf("detail durationMs = %v, want 7200000", detail.DurationMS)
	}
}

func TestHTTPCatalogSeasonsAndEpisodes(t *testing.T) {
	mux, db := newServer(t)
	seriesID, seasonID, episodeID := seedSeries(t, db)

	rec := do(t, mux, "/catalog/"+seriesID+"/seasons")
	if rec.Code != http.StatusOK {
		t.Fatalf("seasons status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var seasons seasonList
	if err := json.Unmarshal(rec.Body.Bytes(), &seasons); err != nil {
		t.Fatalf("decode seasons: %v", err)
	}
	if len(seasons.Items) != 1 || seasons.Items[0].ID != seasonID {
		t.Fatalf("seasons = %+v", seasons.Items)
	}

	rec = do(t, mux, "/catalog/seasons/"+seasonID+"/episodes")
	if rec.Code != http.StatusOK {
		t.Fatalf("episodes status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var episodes episodeList
	if err := json.Unmarshal(rec.Body.Bytes(), &episodes); err != nil {
		t.Fatalf("decode episodes: %v", err)
	}
	if len(episodes.Items) != 1 || episodes.Items[0].ID != episodeID {
		t.Fatalf("episodes = %+v", episodes.Items)
	}
}

func TestHTTPCatalogUnknownAndInvalid(t *testing.T) {
	mux, _ := newServer(t)

	cases := []struct {
		path       string
		wantStatus int
	}{
		{"/catalog/00000000-0000-0000-0000-000000000000", http.StatusNotFound},
		{"/catalog/not-a-uuid", http.StatusNotFound},
		{"/catalog/00000000-0000-0000-0000-000000000000/seasons", http.StatusNotFound},
		{"/catalog/seasons/00000000-0000-0000-0000-000000000000/episodes", http.StatusNotFound},
		{"/catalog?type=documentary", http.StatusBadRequest},
		{"/catalog?limit=-1", http.StatusBadRequest},
		{"/catalog?limit=101", http.StatusBadRequest},
		{"/catalog?offset=-1", http.StatusBadRequest},
	}
	for _, tc := range cases {
		rec := do(t, mux, tc.path)
		if rec.Code != tc.wantStatus {
			t.Errorf("%s status = %d, want %d (body: %s)", tc.path, rec.Code, tc.wantStatus, rec.Body.String())
		}
	}
}

func TestHTTPCatalogPaginatesStableIDs(t *testing.T) {
	mux, db := newServer(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if _, err := db.Pool.Exec(ctx,
			`INSERT INTO catalog_contents (content_type, title, status) VALUES ('movie', 'Film', 'available')`,
		); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}

	first := do(t, mux, "/catalog?limit=2&offset=0")
	second := do(t, mux, "/catalog?limit=2&offset=2")

	var a, b contentList
	if err := json.Unmarshal(first.Body.Bytes(), &a); err != nil {
		t.Fatalf("decode first: %v", err)
	}
	if err := json.Unmarshal(second.Body.Bytes(), &b); err != nil {
		t.Fatalf("decode second: %v", err)
	}
	if len(a.Items) != 2 || len(b.Items) != 1 {
		t.Fatalf("page sizes = (%d, %d), want (2, 1)", len(a.Items), len(b.Items))
	}
	seen := map[string]bool{}
	for _, it := range append(a.Items, b.Items...) {
		if seen[it.ID] {
			t.Fatalf("id %s appeared across both pages", it.ID)
		}
		seen[it.ID] = true
	}
}

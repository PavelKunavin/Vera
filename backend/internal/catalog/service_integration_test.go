package catalog_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// testEnv bundles the catalog service and the isolated database.
type testEnv struct {
	catalog *catalog.Service
	db      testdb.Database
}

// newTestEnv creates an isolated schema, applies the real embedded migrations
// and returns a configured catalog service.
func newTestEnv(t *testing.T) testEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	return testEnv{
		catalog: catalog.NewService(db.Pool, catalog.Config{}, discardLogger()),
		db:      db,
	}
}

// insertContent inserts a catalog entry directly and returns its id. The
// catalog has no create API, so tests (like future tooling) write rows with SQL.
func insertContent(t *testing.T, env testEnv, contentType, title, status string, releaseYear *int) string {
	t.Helper()
	return insertContentDuration(t, env, contentType, title, status, releaseYear, nil)
}

// insertContentDuration is insertContent with an explicit movie duration in
// milliseconds (only meaningful for a movie; nil means unknown).
func insertContentDuration(t *testing.T, env testEnv, contentType, title, status string, releaseYear *int, durationMS *int64) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_contents (content_type, title, status, release_year, duration_ms)
		 VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		contentType, title, status, releaseYear, durationMS,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert content %q: %v", title, err)
	}
	return id
}

// insertSeason inserts a season for a series and returns its id.
func insertSeason(t *testing.T, env testEnv, contentID string, number int, title *string) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_seasons (content_id, season_number, title)
		 VALUES ($1, $2, $3) RETURNING id`,
		contentID, number, title,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert season %d: %v", number, err)
	}
	return id
}

// insertEpisode inserts an episode and returns its id.
func insertEpisode(t *testing.T, env testEnv, seasonID string, number int, title string, duration *int, releaseDate *time.Time) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_episodes (season_id, episode_number, title, duration_seconds, release_date)
		 VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		seasonID, number, title, duration, releaseDate,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert episode %d: %v", number, err)
	}
	return id
}

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

func TestListContentsReturnsBothTypesMostRecentFirst(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	movieID := insertContent(t, env, "movie", "A Movie", "available", nil)
	seriesID := insertContent(t, env, "series", "A Series", "available", nil)

	contents, page, err := env.catalog.ListContents(ctx, catalog.ListFilter{})
	if err != nil {
		t.Fatalf("ListContents: %v", err)
	}
	if len(contents) != 2 {
		t.Fatalf("contents = %d, want 2", len(contents))
	}
	if page.Limit != catalog.DefaultPageSize || page.Offset != 0 {
		t.Errorf("page = %+v, want default limit and zero offset", page)
	}

	// Newest first: the series was inserted last.
	if contents[0].ID != seriesID || contents[1].ID != movieID {
		t.Errorf("order = [%s, %s], want [%s, %s]",
			contents[0].ID, contents[1].ID, seriesID, movieID)
	}
}

func TestListContentsFiltersByType(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	insertContent(t, env, "movie", "Movie 1", "available", nil)
	insertContent(t, env, "movie", "Movie 2", "available", nil)
	seriesID := insertContent(t, env, "series", "Series 1", "available", nil)

	movies, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{Type: catalog.ContentTypeMovie})
	if err != nil {
		t.Fatalf("ListContents movies: %v", err)
	}
	if len(movies) != 2 {
		t.Fatalf("movies = %d, want 2", len(movies))
	}
	for _, c := range movies {
		if c.Type != catalog.ContentTypeMovie {
			t.Errorf("movie list contains type %q", c.Type)
		}
	}

	series, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{Type: catalog.ContentTypeSeries})
	if err != nil {
		t.Fatalf("ListContents series: %v", err)
	}
	if len(series) != 1 || series[0].ID != seriesID {
		t.Fatalf("series = %+v, want one entry %s", series, seriesID)
	}
}

func TestListContentsExcludesHidden(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	visibleID := insertContent(t, env, "movie", "Visible", "available", nil)
	insertContent(t, env, "movie", "Hidden", "hidden", nil)

	contents, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{})
	if err != nil {
		t.Fatalf("ListContents: %v", err)
	}
	if len(contents) != 1 || contents[0].ID != visibleID {
		t.Fatalf("contents = %+v, want only the visible entry", contents)
	}
}

func TestListContentsPaginationIsStable(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	// Insert several entries. created_at is set by now(); rows created in the
	// same statement can share a timestamp, which is exactly why the ordering
	// also uses id as a tie-breaker.
	const total = 5
	for i := 0; i < total; i++ {
		insertContent(t, env, "movie", "Movie", "available", nil)
	}

	// Walk the catalog two entries at a time and collect ids.
	var collected []string
	offset := 0
	for {
		contents, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{Limit: 2, Offset: offset})
		if err != nil {
			t.Fatalf("ListContents page offset %d: %v", offset, err)
		}
		if len(contents) == 0 {
			break
		}
		for _, c := range contents {
			collected = append(collected, c.ID)
		}
		offset += len(contents)
	}

	if len(collected) != total {
		t.Fatalf("collected %d entries, want %d (pagination skipped or repeated)", len(collected), total)
	}
	seen := map[string]bool{}
	for _, id := range collected {
		if seen[id] {
			t.Fatalf("id %s returned twice across pages", id)
		}
		seen[id] = true
	}
}

func TestListContentsEmptyIsNonNil(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	contents, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{})
	if err != nil {
		t.Fatalf("ListContents: %v", err)
	}
	if contents == nil {
		t.Fatal("ListContents returned nil, want an empty non-nil slice")
	}
	if len(contents) != 0 {
		t.Errorf("contents = %d, want 0", len(contents))
	}
}

func TestGetContent(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	year := 1999
	id := insertContent(t, env, "movie", "The Matrix", "available", &year)

	content, err := env.catalog.GetContent(ctx, id)
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}
	if content.ID != id || content.Title != "The Matrix" || content.Type != catalog.ContentTypeMovie {
		t.Errorf("content = %+v", content)
	}
	if content.ReleaseYear == nil || *content.ReleaseYear != 1999 {
		t.Errorf("releaseYear = %v, want 1999", content.ReleaseYear)
	}
}

func TestGetContentUnknownReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	if _, err := env.catalog.GetContent(ctx, "00000000-0000-0000-0000-000000000000"); err != catalog.ErrNotFound {
		t.Errorf("error = %v, want ErrNotFound", err)
	}
	// A malformed id must also be "not found", never a database error.
	if _, err := env.catalog.GetContent(ctx, "not-a-uuid"); err != catalog.ErrNotFound {
		t.Errorf("malformed id error = %v, want ErrNotFound", err)
	}
}

func TestGetContentHiddenReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	id := insertContent(t, env, "movie", "Secret", "hidden", nil)

	if _, err := env.catalog.GetContent(ctx, id); err != catalog.ErrNotFound {
		t.Errorf("hidden content error = %v, want ErrNotFound", err)
	}
}

func TestListSeasons(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	seriesID := insertContent(t, env, "series", "Show", "available", nil)
	insertSeason(t, env, seriesID, 2, strPtr("Second"))
	insertSeason(t, env, seriesID, 1, nil)

	seasons, _, err := env.catalog.ListSeasons(ctx, seriesID, 0, 0)
	if err != nil {
		t.Fatalf("ListSeasons: %v", err)
	}
	if len(seasons) != 2 {
		t.Fatalf("seasons = %d, want 2", len(seasons))
	}
	// Ordered by season number.
	if seasons[0].Number != 1 || seasons[1].Number != 2 {
		t.Errorf("season order = [%d, %d], want [1, 2]", seasons[0].Number, seasons[1].Number)
	}
	if seasons[0].Title != nil {
		t.Errorf("season 1 title = %v, want nil", seasons[0].Title)
	}
}

func TestListSeasonsOfMovieIsEmpty(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	movieID := insertContent(t, env, "movie", "A Movie", "available", nil)

	seasons, _, err := env.catalog.ListSeasons(ctx, movieID, 0, 0)
	if err != nil {
		t.Fatalf("ListSeasons of a movie: %v", err)
	}
	if len(seasons) != 0 {
		t.Errorf("seasons = %d, want 0 for a movie", len(seasons))
	}
}

func TestListSeasonsUnknownContentReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	if _, _, err := env.catalog.ListSeasons(ctx, "00000000-0000-0000-0000-000000000000", 0, 0); err != catalog.ErrNotFound {
		t.Errorf("error = %v, want ErrNotFound", err)
	}
}

func TestListSeasonsOfHiddenContentReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	seriesID := insertContent(t, env, "series", "Hidden Show", "hidden", nil)
	insertSeason(t, env, seriesID, 1, nil)

	if _, _, err := env.catalog.ListSeasons(ctx, seriesID, 0, 0); err != catalog.ErrNotFound {
		t.Errorf("hidden series seasons error = %v, want ErrNotFound", err)
	}
}

func TestListEpisodes(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	seriesID := insertContent(t, env, "series", "Show", "available", nil)
	seasonID := insertSeason(t, env, seriesID, 1, nil)
	release := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	insertEpisode(t, env, seasonID, 2, "Second", intPtr(1800), nil)
	insertEpisode(t, env, seasonID, 1, "Pilot", intPtr(3600), &release)

	episodes, _, err := env.catalog.ListEpisodes(ctx, seasonID, 0, 0)
	if err != nil {
		t.Fatalf("ListEpisodes: %v", err)
	}
	if len(episodes) != 2 {
		t.Fatalf("episodes = %d, want 2", len(episodes))
	}
	if episodes[0].Number != 1 || episodes[0].Title != "Pilot" {
		t.Errorf("episode order = %+v, want Pilot first", episodes[0])
	}
	if episodes[0].DurationSeconds == nil || *episodes[0].DurationSeconds != 3600 {
		t.Errorf("pilot duration = %v, want 3600", episodes[0].DurationSeconds)
	}
	if episodes[0].ReleaseDate == nil || !episodes[0].ReleaseDate.Equal(release) {
		t.Errorf("pilot release = %v, want %v", episodes[0].ReleaseDate, release)
	}
	if episodes[1].ReleaseDate != nil {
		t.Errorf("second release = %v, want nil", episodes[1].ReleaseDate)
	}
}

func TestListEpisodesUnknownSeasonReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	if _, _, err := env.catalog.ListEpisodes(ctx, "00000000-0000-0000-0000-000000000000", 0, 0); err != catalog.ErrNotFound {
		t.Errorf("error = %v, want ErrNotFound", err)
	}
}

func TestListEpisodesOfHiddenSeriesReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	seriesID := insertContent(t, env, "series", "Hidden Show", "hidden", nil)
	seasonID := insertSeason(t, env, seriesID, 1, nil)
	insertEpisode(t, env, seasonID, 1, "Pilot", nil, nil)

	if _, _, err := env.catalog.ListEpisodes(ctx, seasonID, 0, 0); err != catalog.ErrNotFound {
		t.Errorf("hidden series episodes error = %v, want ErrNotFound", err)
	}
}

func TestListRejectsInvalidFilters(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	if _, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{Limit: -1}); err != catalog.ErrInvalidFilter {
		t.Errorf("negative limit error = %v, want ErrInvalidFilter", err)
	}
	if _, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{Offset: -1}); err != catalog.ErrInvalidFilter {
		t.Errorf("negative offset error = %v, want ErrInvalidFilter", err)
	}
	if _, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{Limit: catalog.MaxPageSize + 1}); err != catalog.ErrInvalidFilter {
		t.Errorf("over-max limit error = %v, want ErrInvalidFilter", err)
	}
	if _, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{Type: catalog.ContentType("documentary")}); err != catalog.ErrInvalidFilter {
		t.Errorf("invalid type error = %v, want ErrInvalidFilter", err)
	}
}

package catalog_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// These tests exercise the catalog's database-level constraints directly
// through the pool, bypassing the Service, to prove the guarantees hold even
// when SQL is issued by hand. That matters because the catalog has no write
// API at this stage: rows will be inserted by tooling, and the database must
// reject structurally invalid data regardless.

// execExpectingError runs one statement and returns its error. It fails the
// test if the statement unexpectedly succeeds.
func execExpectingError(t *testing.T, ctx context.Context, tx pgx.Tx, sql string, args ...any) error {
	t.Helper()
	_, err := tx.Exec(ctx, sql, args...)
	if err == nil {
		t.Fatal("statement succeeded, but the constraint was expected to reject it")
	}
	return err
}

// inTx runs work inside a transaction and rolls it back, so a rejected
// statement does not abort the test's connection state.
func inTx(t *testing.T, ctx context.Context, pool *pgxpool.Pool, work func(ctx context.Context, tx pgx.Tx)) {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	work(ctx, tx)
}

func TestConstraintMovieCannotOwnSeason(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	movieID := insertContent(t, env, "movie", "A Movie", "available", nil)

	inTx(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) {
		// A season must reference a series: the composite foreign key
		// (id, 'series') does not exist for a movie.
		err := execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_seasons (content_id, season_number) VALUES ($1, 1)`, movieID)
		if err == nil {
			t.Fatal("a movie was allowed to own a season")
		}
	})
}

func TestConstraintSeasonTypeIsSeries(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	seriesID := insertContent(t, env, "series", "A Series", "available", nil)

	inTx(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) {
		// Even for a real series, content_type must be 'series'.
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_seasons (content_id, content_type, season_number) VALUES ($1, 'movie', 1)`, seriesID)
	})
}

func TestConstraintSeasonNumberUniqueWithinSeries(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	seriesID := insertContent(t, env, "series", "A Series", "available", nil)

	inTx(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) {
		if _, err := tx.Exec(ctx,
			`INSERT INTO catalog_seasons (content_id, season_number) VALUES ($1, 1)`, seriesID); err != nil {
			t.Fatalf("first season insert failed: %v", err)
		}
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_seasons (content_id, season_number) VALUES ($1, 1)`, seriesID)
	})
}

func TestConstraintEpisodeNumberUniqueWithinSeason(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	seriesID := insertContent(t, env, "series", "A Series", "available", nil)
	seasonID := insertSeason(t, env, seriesID, 1, nil)

	inTx(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) {
		if _, err := tx.Exec(ctx,
			`INSERT INTO catalog_episodes (season_id, episode_number, title) VALUES ($1, 1, 'Pilot')`, seasonID); err != nil {
			t.Fatalf("first episode insert failed: %v", err)
		}
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_episodes (season_id, episode_number, title) VALUES ($1, 1, 'Dup')`, seasonID)
	})
}

func TestConstraintEpisodeRequiresSeason(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	inTx(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) {
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_episodes (season_id, episode_number, title)
			 VALUES ('00000000-0000-0000-0000-000000000000', 1, 'Orphan')`)
	})
}

func TestConstraintContentTypeAndStatusAndTitle(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	inTx(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) {
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_contents (content_type, title) VALUES ('documentary', 'Doc')`)
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_contents (content_type, title, status) VALUES ('movie', 'X', 'draft')`)
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_contents (content_type, title) VALUES ('movie', '')`)
	})
}

func TestConstraintSeasonAndEpisodePositiveNumbers(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	seriesID := insertContent(t, env, "series", "A Series", "available", nil)

	inTx(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) {
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_seasons (content_id, season_number) VALUES ($1, 0)`, seriesID)
	})

	seasonID := insertSeason(t, env, seriesID, 1, nil)
	inTx(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) {
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_episodes (season_id, episode_number, title) VALUES ($1, 0, 'Bad')`, seasonID)
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_episodes (season_id, episode_number, title, duration_seconds) VALUES ($1, 5, 'Bad', 0)`, seasonID)
	})
}

func TestCascadeDeleteSeriesRemovesSeasonsAndEpisodes(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	seriesID := insertContent(t, env, "series", "A Series", "available", nil)
	seasonID := insertSeason(t, env, seriesID, 1, nil)
	insertEpisode(t, env, seasonID, 1, "Pilot", nil, nil)
	insertEpisode(t, env, seasonID, 2, "Second", nil, nil)

	if _, err := env.db.Pool.Exec(ctx, `DELETE FROM catalog_contents WHERE id = $1`, seriesID); err != nil {
		t.Fatalf("delete series: %v", err)
	}

	var seasons, episodes int
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM catalog_seasons WHERE content_id = $1`, seriesID).Scan(&seasons); err != nil {
		t.Fatalf("count seasons: %v", err)
	}
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM catalog_episodes WHERE season_id = $1`, seasonID).Scan(&episodes); err != nil {
		t.Fatalf("count episodes: %v", err)
	}
	if seasons != 0 || episodes != 0 {
		t.Errorf("after cascade: seasons=%d episodes=%d, want 0 and 0", seasons, episodes)
	}
}

func TestCascadeDeleteSeasonRemovesEpisodes(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	seriesID := insertContent(t, env, "series", "A Series", "available", nil)
	seasonID := insertSeason(t, env, seriesID, 1, nil)
	insertEpisode(t, env, seasonID, 1, "Pilot", nil, nil)

	if _, err := env.db.Pool.Exec(ctx, `DELETE FROM catalog_seasons WHERE id = $1`, seasonID); err != nil {
		t.Fatalf("delete season: %v", err)
	}

	var episodes int
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM catalog_episodes WHERE season_id = $1`, seasonID).Scan(&episodes); err != nil {
		t.Fatalf("count episodes: %v", err)
	}
	if episodes != 0 {
		t.Errorf("episodes after season delete = %d, want 0", episodes)
	}
}

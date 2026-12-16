package catalog_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
)

// --- Model: a movie carries a duration, a series does not ------------------------

// A movie's duration round-trips through the model and the public API, and is
// reported as the playable duration.
func TestContentMovieDurationRoundTrip(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	duration := int64(7_200_000) // two hours in milliseconds
	id := insertContentDuration(t, env, "movie", "A Movie", "available", nil, &duration)

	content, err := env.catalog.GetContent(ctx, id)
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}
	if content.DurationMS == nil || *content.DurationMS != duration {
		t.Fatalf("durationMs = %v, want %d", content.DurationMS, duration)
	}
	got, known := content.PlayableDurationMS()
	if !known || got != duration {
		t.Errorf("PlayableDurationMS = (%d, %v), want (%d, true)", got, known, duration)
	}
}

// A movie whose duration is not known reports an unknown playable duration; no
// value is invented.
func TestContentMovieWithoutDurationIsUnknown(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	id := insertContentDuration(t, env, "movie", "No duration", "available", nil, nil)

	content, err := env.catalog.GetContent(ctx, id)
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}
	if content.DurationMS != nil {
		t.Errorf("durationMs = %v, want nil", content.DurationMS)
	}
	if _, known := content.PlayableDurationMS(); known {
		t.Error("PlayableDurationMS reported known for content with no duration")
	}
}

// A series never has a single duration, even if a duration value were somehow
// present; the episode is the unit that carries a duration. (The database also
// refuses a duration on a series; see the constraint test.)
func TestContentSeriesHasNoSingleDuration(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	id := insertContent(t, env, "series", "A Series", "available", nil)
	content, err := env.catalog.GetContent(ctx, id)
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}
	if content.DurationMS != nil {
		t.Errorf("series durationMs = %v, want nil", content.DurationMS)
	}
	if _, known := content.PlayableDurationMS(); known {
		t.Error("PlayableDurationMS reported known for a series")
	}
}

// The duration is exposed on the listing as well as the detail read.
func TestListContentsCarriesMovieDuration(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	duration := int64(5_400_000)
	insertContentDuration(t, env, "movie", "A Movie", "available", nil, &duration)

	contents, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{Type: catalog.ContentTypeMovie})
	if err != nil {
		t.Fatalf("ListContents: %v", err)
	}
	if len(contents) != 1 {
		t.Fatalf("contents = %d, want 1", len(contents))
	}
	if contents[0].DurationMS == nil || *contents[0].DurationMS != duration {
		t.Errorf("listed durationMs = %v, want %d", contents[0].DurationMS, duration)
	}
}

// --- Database integrity: the duration is positive and movie-only -----------------

// A zero or negative duration is rejected by the database, and a duration may
// not be attached to a series.
func TestConstraintDurationPositiveAndMovieOnly(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	inTx(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) {
		// Zero is not a valid duration.
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_contents (content_type, title, duration_ms) VALUES ('movie', 'Zero', 0)`)
		// A negative duration is not valid either.
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_contents (content_type, title, duration_ms) VALUES ('movie', 'Negative', -1)`)
		// A series may not carry a single duration.
		execExpectingError(t, ctx, tx,
			`INSERT INTO catalog_contents (content_type, title, duration_ms) VALUES ('series', 'Show', 1000)`)
	})
}

// --- The catalog owns only the value; it never touches playback state ------------

// Editing a catalog duration is a plain metadata change: the catalog has no
// trigger and no cross-module SQL, so it must not reach into the viewing
// module's tables. What a shorter duration means for a running session is a
// viewing concern, re-checked on the next seek (see the viewing tests). Here we
// only pin the catalog-side guarantee: the write goes through and the value is
// simply the new one, with no side effects.
func TestDurationUpdateIsPlainMetadataChange(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	duration := int64(100_000)
	id := insertContentDuration(t, env, "movie", "A Movie", "available", nil, &duration)

	if _, err := env.db.Pool.Exec(ctx,
		`UPDATE catalog_contents SET duration_ms = 80_000 WHERE id = $1`, id); err != nil {
		t.Fatalf("reduce duration: %v", err)
	}
	content, err := env.catalog.GetContent(ctx, id)
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}
	if content.DurationMS == nil || *content.DurationMS != 80_000 {
		t.Fatalf("durationMs = %v, want 80000", content.DurationMS)
	}

	// Clearing it back to "unknown" is likewise a plain write.
	if _, err := env.db.Pool.Exec(ctx,
		`UPDATE catalog_contents SET duration_ms = NULL WHERE id = $1`, id); err != nil {
		t.Fatalf("clear duration: %v", err)
	}
	content, err = env.catalog.GetContent(ctx, id)
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}
	if content.DurationMS != nil {
		t.Errorf("durationMs = %v, want nil after clearing", content.DurationMS)
	}
}

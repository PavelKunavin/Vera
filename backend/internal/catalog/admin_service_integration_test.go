package catalog_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

// fakeLicensing is a minimal licensing stand-in for the catalog's
// licence-terms-binding validation. It answers only what the catalog asks:
// whether a terms version exists. It deliberately does NOT evaluate licence
// conditions — that is the licensing module's job and is tested there.
type fakeLicensing struct {
	existing map[string]licensing.TermsVersion
	// err, when set, is returned instead of a lookup result, to exercise the
	// "unexpected failure" path.
	err error
}

func (f fakeLicensing) GetTermsVersion(_ context.Context, id string) (licensing.TermsVersion, error) {
	if f.err != nil {
		return licensing.TermsVersion{}, f.err
	}
	if tv, ok := f.existing[id]; ok {
		return tv, nil
	}
	return licensing.TermsVersion{}, licensing.ErrNotFound
}

// adminTestEnv bundles an administrative catalog service and the isolated
// database.
type adminTestEnv struct {
	catalog *catalog.Service
	db      testdb.Database
}

// newAdminTestEnv creates an isolated schema, applies the real embedded
// migrations and returns a catalog service whose licence-terms binding is
// validated against the given fake licensing module.
func newAdminTestEnv(t *testing.T, lic catalog.Licensing) adminTestEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	return adminTestEnv{
		catalog: catalog.NewService(db.Pool, catalog.Config{Licensing: lic}, discardLogger()),
		db:      db,
	}
}

// adminInsertContent inserts a catalog entry directly for an admin test env.
func adminInsertContent(t *testing.T, env adminTestEnv, contentType, title, status string) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_contents (content_type, title, status)
		 VALUES ($1, $2, $3) RETURNING id`,
		contentType, title, status,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert content %q: %v", title, err)
	}
	return id
}

func TestCreateFilmStartsHidden(t *testing.T) {
	ctx := context.Background()
	env := newAdminTestEnv(t, nil)

	film, err := env.catalog.CreateFilm(ctx, catalog.FilmParams{
		Title:       "The Matrix",
		Description: "A hacker learns the truth.",
	})
	if err != nil {
		t.Fatalf("CreateFilm: %v", err)
	}
	if film.Content.Status != catalog.StatusHidden {
		t.Errorf("status = %q, want hidden (a new film is unpublished)", film.Content.Status)
	}
	if film.Content.Type != catalog.ContentTypeMovie {
		t.Errorf("type = %q, want movie", film.Content.Type)
	}
	if film.Content.Title != "The Matrix" {
		t.Errorf("title = %q", film.Content.Title)
	}
}

func TestCreatedFilmIsInvisibleUntilPublished(t *testing.T) {
	ctx := context.Background()
	env := newAdminTestEnv(t, nil)

	film, err := env.catalog.CreateFilm(ctx, catalog.FilmParams{Title: "Draft"})
	if err != nil {
		t.Fatalf("CreateFilm: %v", err)
	}

	// The public read API must not reveal it.
	if _, err := env.catalog.GetContent(ctx, film.Content.ID); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("GetContent before publish err = %v, want ErrNotFound", err)
	}
	contents, _, err := env.catalog.ListContents(ctx, catalog.ListFilter{})
	if err != nil {
		t.Fatalf("ListContents: %v", err)
	}
	if len(contents) != 0 {
		t.Fatalf("public list shows %d entries, want 0 before publish", len(contents))
	}

	// Publishing makes it visible.
	published, err := env.catalog.PublishFilm(ctx, film.Content.ID)
	if err != nil {
		t.Fatalf("PublishFilm: %v", err)
	}
	if published.Content.Status != catalog.StatusAvailable {
		t.Errorf("status after publish = %q, want available", published.Content.Status)
	}
	got, err := env.catalog.GetContent(ctx, film.Content.ID)
	if err != nil {
		t.Fatalf("GetContent after publish: %v", err)
	}
	if got.ID != film.Content.ID {
		t.Errorf("published content id = %q, want %q", got.ID, film.Content.ID)
	}
}

func TestEditFilmReplacesEditableFields(t *testing.T) {
	ctx := context.Background()
	env := newAdminTestEnv(t, nil)

	film, err := env.catalog.CreateFilm(ctx, catalog.FilmParams{
		Title:       "Old Title",
		Description: "old",
	})
	if err != nil {
		t.Fatalf("CreateFilm: %v", err)
	}

	year := 1999
	duration := int64(7_200_000)
	poster := "poster.png"
	source := "s3://bucket/matrix.mp4"
	edited, err := env.catalog.EditFilm(ctx, film.Content.ID, catalog.FilmParams{
		Title:       "  New Title  ",
		Description: "new",
		ReleaseYear: &year,
		DurationMS:  &duration,
		Poster:      &poster,
		VideoSource: &source,
	})
	if err != nil {
		t.Fatalf("EditFilm: %v", err)
	}

	if edited.Content.Title != "New Title" {
		t.Errorf("title = %q, want trimmed 'New Title'", edited.Content.Title)
	}
	if edited.Content.Description != "new" {
		t.Errorf("description = %q", edited.Content.Description)
	}
	if edited.Content.ReleaseYear == nil || *edited.Content.ReleaseYear != 1999 {
		t.Errorf("releaseYear = %v", edited.Content.ReleaseYear)
	}
	if edited.Content.DurationMS == nil || *edited.Content.DurationMS != duration {
		t.Errorf("durationMs = %v", edited.Content.DurationMS)
	}
	if edited.Content.Poster == nil || *edited.Content.Poster != poster {
		t.Errorf("poster = %v", edited.Content.Poster)
	}
	if edited.Content.VideoSource == nil || *edited.Content.VideoSource != source {
		t.Errorf("videoSource = %v", edited.Content.VideoSource)
	}
}

func TestEditFilmCannotChangeSeries(t *testing.T) {
	ctx := context.Background()
	env := newAdminTestEnv(t, nil)

	seriesID := adminInsertContent(t, env, "series", "A Series", "available")

	// Editing a series through the film operations must fail as "not found",
	// rather than silently touching a series.
	if _, err := env.catalog.EditFilm(ctx, seriesID, catalog.FilmParams{Title: "x"}); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("EditFilm(series) err = %v, want ErrNotFound", err)
	}
	if _, err := env.catalog.PublishFilm(ctx, seriesID); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("PublishFilm(series) err = %v, want ErrNotFound", err)
	}
	if _, err := env.catalog.GetFilm(ctx, seriesID); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("GetFilm(series) err = %v, want ErrNotFound", err)
	}
}

func TestCreateFilmValidation(t *testing.T) {
	ctx := context.Background()
	env := newAdminTestEnv(t, nil)

	negativeDuration := int64(-1)
	tooEarlyYear := 1800
	tooLateYear := 3000
	longSource := make([]byte, 2001)
	for i := range longSource {
		longSource[i] = 'a'
	}
	longSourceStr := string(longSource)

	cases := []struct {
		name string
		p    catalog.FilmParams
	}{
		{"blank title", catalog.FilmParams{Title: "   "}},
		{"negative duration", catalog.FilmParams{Title: "x", DurationMS: &negativeDuration}},
		{"release year too early", catalog.FilmParams{Title: "x", ReleaseYear: &tooEarlyYear}},
		{"release year too late", catalog.FilmParams{Title: "x", ReleaseYear: &tooLateYear}},
		{"video source too long", catalog.FilmParams{Title: "x", VideoSource: &longSourceStr}},
	}
	for _, tc := range cases {
		if _, err := env.catalog.CreateFilm(ctx, tc.p); !errors.Is(err, catalog.ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", tc.name, err)
		}
	}
}

func TestPublishAndUnpublishAreIdempotent(t *testing.T) {
	ctx := context.Background()
	env := newAdminTestEnv(t, nil)

	film, err := env.catalog.CreateFilm(ctx, catalog.FilmParams{Title: "Idempotent"})
	if err != nil {
		t.Fatalf("CreateFilm: %v", err)
	}

	if _, err := env.catalog.PublishFilm(ctx, film.Content.ID); err != nil {
		t.Fatalf("PublishFilm: %v", err)
	}
	again, err := env.catalog.PublishFilm(ctx, film.Content.ID)
	if err != nil {
		t.Fatalf("PublishFilm (repeat): %v", err)
	}
	if again.Content.Status != catalog.StatusAvailable {
		t.Errorf("status = %q, want available", again.Content.Status)
	}

	if _, err := env.catalog.UnpublishFilm(ctx, film.Content.ID); err != nil {
		t.Fatalf("UnpublishFilm: %v", err)
	}
	third, err := env.catalog.UnpublishFilm(ctx, film.Content.ID)
	if err != nil {
		t.Fatalf("UnpublishFilm (repeat): %v", err)
	}
	if third.Content.Status != catalog.StatusHidden {
		t.Errorf("status = %q, want hidden", third.Content.Status)
	}
}

func TestListFilmsAdminIncludesHiddenAndFiltersByStatus(t *testing.T) {
	ctx := context.Background()
	env := newAdminTestEnv(t, nil)

	hidden, err := env.catalog.CreateFilm(ctx, catalog.FilmParams{Title: "Hidden"})
	if err != nil {
		t.Fatalf("CreateFilm hidden: %v", err)
	}
	visible, err := env.catalog.CreateFilm(ctx, catalog.FilmParams{Title: "Visible"})
	if err != nil {
		t.Fatalf("CreateFilm visible: %v", err)
	}
	if _, err := env.catalog.PublishFilm(ctx, visible.Content.ID); err != nil {
		t.Fatalf("PublishFilm: %v", err)
	}

	all, _, err := env.catalog.ListFilms(ctx, catalog.AdminFilter{})
	if err != nil {
		t.Fatalf("ListFilms: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("ListFilms all = %d, want 2 (hidden are included for admins)", len(all))
	}

	onlyHidden, _, err := env.catalog.ListFilms(ctx, catalog.AdminFilter{Status: catalog.StatusHidden})
	if err != nil {
		t.Fatalf("ListFilms hidden: %v", err)
	}
	if len(onlyHidden) != 1 || onlyHidden[0].Content.ID != hidden.Content.ID {
		t.Errorf("hidden films = %+v, want only %s", onlyHidden, hidden.Content.ID)
	}

	// An unknown status is rejected.
	if _, _, err := env.catalog.ListFilms(ctx, catalog.AdminFilter{Status: "nonsense"}); !errors.Is(err, catalog.ErrInvalidFilter) {
		t.Errorf("ListFilms bad status err = %v, want ErrInvalidFilter", err)
	}
}

func TestLicenceTermsBindingIsValidated(t *testing.T) {
	ctx := context.Background()

	knownID := "11111111-1111-1111-1111-111111111111"
	lic := fakeLicensing{existing: map[string]licensing.TermsVersion{
		knownID: {ID: knownID},
	}}
	env := newAdminTestEnv(t, lic)

	// A binding to known terms is stored and returned.
	film, err := env.catalog.CreateFilm(ctx, catalog.FilmParams{
		Title:                 "Bound",
		LicenseTermsVersionID: &knownID,
	})
	if err != nil {
		t.Fatalf("CreateFilm with binding: %v", err)
	}
	if film.LicenseTermsVersionID == nil || *film.LicenseTermsVersionID != knownID {
		t.Errorf("binding = %v, want %s", film.LicenseTermsVersionID, knownID)
	}

	// A binding to unknown terms is refused.
	unknownID := "22222222-2222-2222-2222-222222222222"
	if _, err := env.catalog.CreateFilm(ctx, catalog.FilmParams{
		Title:                 "Unbound",
		LicenseTermsVersionID: &unknownID,
	}); !errors.Is(err, catalog.ErrInvalidInput) {
		t.Errorf("binding to unknown terms err = %v, want ErrInvalidInput", err)
	}
}

func TestLicenceTermsBindingRefusedWithoutLicensing(t *testing.T) {
	ctx := context.Background()
	// No licensing module: a binding cannot be verified, so it is refused
	// rather than stored unchecked.
	env := newAdminTestEnv(t, nil)

	id := "11111111-1111-1111-1111-111111111111"
	if _, err := env.catalog.CreateFilm(ctx, catalog.FilmParams{
		Title:                 "Unverifiable",
		LicenseTermsVersionID: &id,
	}); !errors.Is(err, catalog.ErrInvalidInput) {
		t.Errorf("binding without licensing err = %v, want ErrInvalidInput", err)
	}
}

// Ensure the fake satisfies the interface at compile time.
var _ catalog.Licensing = fakeLicensing{}

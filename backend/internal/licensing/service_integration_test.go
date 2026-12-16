package licensing_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/licensing"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// testEnv bundles the licensing service and the isolated database.
type testEnv struct {
	licensing *licensing.Service
	db        testdb.Database
}

// newTestEnv creates an isolated schema, applies the real embedded migrations
// and returns a configured licensing service.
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
		licensing: licensing.NewService(db.Pool, discardLogger()),
		db:        db,
	}
}

// newContent inserts a catalog entry and returns its id. The catalog has no
// create API, so tests (like future tooling) write rows with SQL. Licensing
// references the row through a foreign key.
func newContent(t *testing.T, env testEnv, contentType, title string) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_contents (content_type, title, status)
		 VALUES ($1, $2, 'available') RETURNING id`,
		contentType, title,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert content %q: %v", title, err)
	}
	return id
}

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }
func timePtr(v time.Time) *time.Time {
	return &v
}

// completeTerms builds a complete TermsParams valid at the given instant.
func completeTerms(at time.Time) licensing.TermsParams {
	return licensing.TermsParams{
		AllowsGroupViewing:        boolPtr(true),
		MaxViewers:                intPtr(4),
		MaxSessionDurationSeconds: intPtr(7200),
		ValidFrom:                 timePtr(at.Add(-24 * time.Hour)),
		Territories:               []string{"US", "CA"},
	}
}

// activeLicense creates a license for content, adds one complete terms version
// and activates it. It returns the license and the activated version.
func activeLicense(t *testing.T, env testEnv, contentID string, at time.Time) (licensing.License, licensing.TermsVersion) {
	t.Helper()
	ctx := context.Background()

	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{
		ContentID: contentID, Licensor: "Studio", ContractRef: "CTR-1",
	})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, completeTerms(at))
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}
	activated, err := env.licensing.ActivateTermsVersion(ctx, tv.ID)
	if err != nil {
		t.Fatalf("ActivateTermsVersion: %v", err)
	}
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusActive); err != nil {
		t.Fatalf("SetStatus active: %v", err)
	}
	return lic, activated
}

// --- 1. Create a license in draft -------------------------------------------------

func TestCreateLicenseIsDraft(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	contentID := newContent(t, env, "movie", "Film")

	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{
		ContentID: contentID, Licensor: "  Studio X  ", ContractRef: "  CTR-9  ",
	})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	if lic.Status != licensing.StatusDraft {
		t.Errorf("status = %q, want draft", lic.Status)
	}
	if lic.ContentID != contentID {
		t.Errorf("content id = %q, want %q", lic.ContentID, contentID)
	}
	if lic.Licensor != "Studio X" || lic.ContractRef != "CTR-9" {
		t.Errorf("references not trimmed: %q / %q", lic.Licensor, lic.ContractRef)
	}
	if lic.CreatedAt.IsZero() {
		t.Error("created at is zero")
	}
}

func TestCreateLicenseRejectsInvalidInput(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	contentID := newContent(t, env, "movie", "Film")

	cases := []struct {
		name string
		p    licensing.LicenseParams
		want error
	}{
		{"malformed content id", licensing.LicenseParams{ContentID: "nope", Licensor: "S", ContractRef: "C"}, licensing.ErrInvalidInput},
		{"empty licensor", licensing.LicenseParams{ContentID: contentID, Licensor: "  ", ContractRef: "C"}, licensing.ErrInvalidInput},
		{"empty contract ref", licensing.LicenseParams{ContentID: contentID, Licensor: "S", ContractRef: ""}, licensing.ErrInvalidInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := env.licensing.CreateLicense(ctx, tc.p); err != tc.want {
				t.Errorf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestCreateLicenseUnknownContentFails(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	// A well-formed id that does not exist in the catalog: the foreign key
	// rejects it, so no orphan license is created.
	_, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{
		ContentID: "00000000-0000-0000-0000-000000000000", Licensor: "S", ContractRef: "C",
	})
	if err == nil {
		t.Fatal("expected an error for unknown content")
	}
}

// --- 2. Activate a correct terms version ------------------------------------------

func TestActivateCompleteTermsVersion(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")

	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{
		ContentID: contentID, Licensor: "S", ContractRef: "C",
	})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, completeTerms(at))
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}
	if tv.ActivatedAt != nil {
		t.Fatal("new version is already activated")
	}

	activated, err := env.licensing.ActivateTermsVersion(ctx, tv.ID)
	if err != nil {
		t.Fatalf("ActivateTermsVersion: %v", err)
	}
	if activated.ActivatedAt == nil {
		t.Error("activated version has nil activatedAt")
	}
	if len(activated.Territories) != 2 {
		t.Errorf("territories = %v, want 2", activated.Territories)
	}

	// Activation is idempotent.
	if _, err := env.licensing.ActivateTermsVersion(ctx, tv.ID); err != nil {
		t.Fatalf("repeat ActivateTermsVersion: %v", err)
	}
}

// --- 3. Refuse activation of incomplete terms -------------------------------------

func TestActivateIncompleteTermsRefused(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")

	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{
		ContentID: contentID, Licensor: "S", ContractRef: "C",
	})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}

	cases := []struct {
		name  string
		terms licensing.TermsParams
	}{
		{"missing group viewing", func() licensing.TermsParams {
			p := completeTerms(at)
			p.AllowsGroupViewing = nil
			return p
		}()},
		{"missing max viewers", func() licensing.TermsParams {
			p := completeTerms(at)
			p.MaxViewers = nil
			return p
		}()},
		{"missing duration", func() licensing.TermsParams {
			p := completeTerms(at)
			p.MaxSessionDurationSeconds = nil
			return p
		}()},
		{"missing valid from", func() licensing.TermsParams {
			p := completeTerms(at)
			p.ValidFrom = nil
			return p
		}()},
		{"no territory", func() licensing.TermsParams {
			p := completeTerms(at)
			p.Territories = nil
			return p
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, tc.terms)
			if err != nil {
				t.Fatalf("CreateTermsVersion: %v", err)
			}
			if _, err := env.licensing.ActivateTermsVersion(ctx, tv.ID); err != licensing.ErrTermsIncomplete {
				t.Errorf("ActivateTermsVersion error = %v, want ErrTermsIncomplete", err)
			}
		})
	}
}

// --- 4. Refuse modification of an activated version -------------------------------

func TestActivatedVersionCannotBeModified(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	_, activated := activeLicense(t, env, contentID, at)

	// Direct SQL edit, bypassing the Service, must be rejected by the database.
	tx, err := env.db.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `UPDATE license_terms_versions SET max_viewers = 99 WHERE id = $1`, activated.ID)
	if err == nil {
		t.Fatal("database allowed modifying an activated terms version")
	}

	// Adding a territory to an activated version is also rejected.
	_, err = tx.Exec(ctx, `INSERT INTO license_terms_territories (terms_id, country_code) VALUES ($1, 'MX')`, activated.ID)
	if err == nil {
		t.Fatal("database allowed adding a territory to an activated terms version")
	}
}

// --- 5. New version does not change the old one -----------------------------------

func TestNewVersionDoesNotChangeOld(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	lic, first := activeLicense(t, env, contentID, at)

	// A newly created version with different conditions.
	second := completeTerms(at)
	second.MaxViewers = intPtr(20)
	second.AllowsGroupViewing = boolPtr(false)
	v2, err := env.licensing.CreateTermsVersion(ctx, lic.ID, second)
	if err != nil {
		t.Fatalf("CreateTermsVersion v2: %v", err)
	}
	if v2.Version != 2 {
		t.Errorf("new version number = %d, want 2", v2.Version)
	}

	versions, err := env.licensing.ListTermsVersions(ctx, lic.ID)
	if err != nil {
		t.Fatalf("ListTermsVersions: %v", err)
	}
	if len(versions) != 2 {
		t.Fatalf("versions = %d, want 2", len(versions))
	}
	// The first version is unchanged.
	if versions[0].ID != first.ID || *versions[0].MaxViewers != 4 || !*versions[0].AllowsGroupViewing {
		t.Errorf("first version changed: %+v", versions[0])
	}
	// The second version is not yet activated, so it does not affect anything.
	if versions[1].ActivatedAt != nil {
		t.Error("new version was activated automatically")
	}
}

// --- 6. Check an active license ---------------------------------------------------

func TestCheckAvailabilityAllowed(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, at)

	decision, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 3, SessionDurationSeconds: 3600,
	})
	if err != nil {
		t.Fatalf("CheckAvailability: %v", err)
	}
	if !decision.Allowed || decision.Outcome != licensing.OutcomeAllowed {
		t.Fatalf("outcome = %q allowed=%v, want allowed", decision.Outcome, decision.Allowed)
	}
	if decision.Snapshot == nil || decision.Snapshot.ContentID != contentID {
		t.Errorf("snapshot = %+v", decision.Snapshot)
	}
}

// --- 7. Group viewing allowed and denied ------------------------------------------

func TestCheckGroupViewingDenied(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")

	terms := completeTerms(at)
	terms.AllowsGroupViewing = boolPtr(false)
	terms.Territories = []string{"US"}

	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{ContentID: contentID, Licensor: "S", ContractRef: "C"})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, terms)
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}
	if _, err := env.licensing.ActivateTermsVersion(ctx, tv.ID); err != nil {
		t.Fatalf("ActivateTermsVersion: %v", err)
	}
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusActive); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}

	decision, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 2, SessionDurationSeconds: 100,
	})
	if err != nil {
		t.Fatalf("CheckAvailability: %v", err)
	}
	if decision.Allowed || decision.Outcome != licensing.OutcomeGroupViewingDenied {
		t.Errorf("outcome = %q allowed=%v, want group_viewing_denied", decision.Outcome, decision.Allowed)
	}
}

// --- 8. Territory check -----------------------------------------------------------

func TestCheckTerritory(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, at) // territories US, CA

	allowed, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "ca", ViewerCount: 1, SessionDurationSeconds: 100,
	})
	if err != nil {
		t.Fatalf("CheckAvailability allowed: %v", err)
	}
	if !allowed.Allowed {
		t.Errorf("territory CA not allowed: outcome %q", allowed.Outcome)
	}

	denied, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "DE", ViewerCount: 1, SessionDurationSeconds: 100,
	})
	if err != nil {
		t.Fatalf("CheckAvailability denied: %v", err)
	}
	if denied.Allowed || denied.Outcome != licensing.OutcomeTerritoryNotAllowed {
		t.Errorf("outcome = %q allowed=%v, want territory_not_allowed", denied.Outcome, denied.Allowed)
	}
}

// --- 9. Start and end of validity -------------------------------------------------

func TestCheckValidityWindow(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	now := time.Now()
	contentID := newContent(t, env, "movie", "Film")

	terms := completeTerms(now)
	terms.ValidFrom = timePtr(now.Add(-time.Hour))
	terms.ValidUntil = timePtr(now.Add(time.Hour))
	terms.Territories = []string{"US"}

	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{ContentID: contentID, Licensor: "S", ContractRef: "C"})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, terms)
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}
	if _, err := env.licensing.ActivateTermsVersion(ctx, tv.ID); err != nil {
		t.Fatalf("ActivateTermsVersion: %v", err)
	}
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusActive); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}

	// Before the window.
	before, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: now.Add(-2 * time.Hour), Territory: "US", ViewerCount: 1,
	})
	if err != nil {
		t.Fatalf("CheckAvailability before: %v", err)
	}
	if before.Outcome != licensing.OutcomeNotYetValid || before.Allowed {
		t.Errorf("before window: outcome = %q allowed=%v, want not_yet_valid", before.Outcome, before.Allowed)
	}

	// After the window.
	after, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: now.Add(2 * time.Hour), Territory: "US", ViewerCount: 1,
	})
	if err != nil {
		t.Fatalf("CheckAvailability after: %v", err)
	}
	if after.Outcome != licensing.OutcomeExpired || after.Allowed {
		t.Errorf("after window: outcome = %q allowed=%v, want expired", after.Outcome, after.Allowed)
	}

	// Inside the window.
	inside, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: now, Territory: "US", ViewerCount: 1,
	})
	if err != nil {
		t.Fatalf("CheckAvailability inside: %v", err)
	}
	if !inside.Allowed {
		t.Errorf("inside window denied: outcome %q", inside.Outcome)
	}
}

// --- 10. Viewer limit -------------------------------------------------------------

func TestCheckViewerLimit(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, at) // max viewers 4

	atLimit, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 4, SessionDurationSeconds: 100,
	})
	if err != nil {
		t.Fatalf("CheckAvailability at limit: %v", err)
	}
	if !atLimit.Allowed {
		t.Errorf("at limit denied: outcome %q", atLimit.Outcome)
	}

	over, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 5, SessionDurationSeconds: 100,
	})
	if err != nil {
		t.Fatalf("CheckAvailability over limit: %v", err)
	}
	if over.Outcome != licensing.OutcomeTooManyViewers || over.Allowed {
		t.Errorf("over limit: outcome = %q allowed=%v, want too_many_viewers", over.Outcome, over.Allowed)
	}
}

// --- 11. Duration limit -----------------------------------------------------------

func TestCheckDurationLimit(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, at) // max duration 7200

	atLimit, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 2, SessionDurationSeconds: 7200,
	})
	if err != nil {
		t.Fatalf("CheckAvailability at limit: %v", err)
	}
	if !atLimit.Allowed {
		t.Errorf("at limit denied: outcome %q", atLimit.Outcome)
	}

	over, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 2, SessionDurationSeconds: 7201,
	})
	if err != nil {
		t.Fatalf("CheckAvailability over limit: %v", err)
	}
	if over.Outcome != licensing.OutcomeDurationExceeded || over.Allowed {
		t.Errorf("over limit: outcome = %q allowed=%v, want duration_exceeded", over.Outcome, over.Allowed)
	}
}

// --- 12. Suspend and revoke -------------------------------------------------------

func TestSuspendAndRevoke(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	lic, _ := activeLicense(t, env, contentID, at)

	// Suspend: the license no longer authorizes.
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusSuspended); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	suspended, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 1, SessionDurationSeconds: 100,
	})
	if err != nil {
		t.Fatalf("CheckAvailability suspended: %v", err)
	}
	if suspended.Allowed || suspended.Outcome != licensing.OutcomeLicenseSuspended {
		t.Errorf("suspended: outcome = %q allowed=%v", suspended.Outcome, suspended.Allowed)
	}

	// Reactivate.
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusActive); err != nil {
		t.Fatalf("reactivate: %v", err)
	}

	// Revoke: final.
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusRevoked); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	revoked, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 1, SessionDurationSeconds: 100,
	})
	if err != nil {
		t.Fatalf("CheckAvailability revoked: %v", err)
	}
	if revoked.Allowed || revoked.Outcome != licensing.OutcomeLicenseRevoked {
		t.Errorf("revoked: outcome = %q allowed=%v", revoked.Outcome, revoked.Allowed)
	}

	// A revoked license cannot be modified further.
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusActive); err != licensing.ErrLicenseRevoked {
		t.Errorf("modify revoked: error = %v, want ErrLicenseRevoked", err)
	}
	if _, err := env.licensing.CreateTermsVersion(ctx, lic.ID, completeTerms(at)); err != licensing.ErrLicenseRevoked {
		t.Errorf("new version on revoked: error = %v, want ErrLicenseRevoked", err)
	}
}

// --- 13. No suitable license ------------------------------------------------------

func TestCheckNoLicense(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film") // no license at all

	decision, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 1, SessionDurationSeconds: 100,
	})
	if err != nil {
		t.Fatalf("CheckAvailability: %v", err)
	}
	if decision.Allowed || decision.Outcome != licensing.OutcomeNoLicense {
		t.Errorf("outcome = %q allowed=%v, want no_license", decision.Outcome, decision.Allowed)
	}
}

func TestCheckDraftLicenseDenied(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")

	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{ContentID: contentID, Licensor: "S", ContractRef: "C"})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, completeTerms(at))
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}
	// Activate terms but leave the license in draft: still denied.
	if _, err := env.licensing.ActivateTermsVersion(ctx, tv.ID); err != nil {
		t.Fatalf("ActivateTermsVersion: %v", err)
	}

	decision, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 1,
	})
	if err != nil {
		t.Fatalf("CheckAvailability: %v", err)
	}
	if decision.Allowed || decision.Outcome != licensing.OutcomeLicenseDraft {
		t.Errorf("outcome = %q allowed=%v, want license_draft", decision.Outcome, decision.Allowed)
	}
}

// --- 14. Ambiguity of several applicable licenses ---------------------------------

func TestCheckAmbiguousDenied(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")

	// Two independent active licenses, each with an applicable version.
	activeLicense(t, env, contentID, at)
	activeLicense(t, env, contentID, at)

	decision, err := env.licensing.CheckAvailability(ctx, licensing.CheckRequest{
		ContentID: contentID, At: at, Territory: "US", ViewerCount: 2, SessionDurationSeconds: 100,
	})
	if err != nil {
		t.Fatalf("CheckAvailability: %v", err)
	}
	if decision.Allowed || decision.Outcome != licensing.OutcomeAmbiguous {
		t.Errorf("outcome = %q allowed=%v, want ambiguous", decision.Outcome, decision.Allowed)
	}
	if decision.Snapshot != nil {
		t.Error("ambiguous decision must not carry a snapshot")
	}
}

// --- 15. TermsSnapshot ------------------------------------------------------------

func TestSnapshotTerms(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "series", "Show")
	lic, activated := activeLicense(t, env, contentID, at)

	snap, err := env.licensing.SnapshotTerms(ctx, activated.ID, at)
	if err != nil {
		t.Fatalf("SnapshotTerms: %v", err)
	}
	if snap.LicenseID != lic.ID || snap.ContentID != contentID || snap.TermsVersionID != activated.ID {
		t.Errorf("snapshot identity = %+v", snap)
	}
	if snap.MaxViewers != 4 || snap.MaxSessionDurationSeconds != 7200 || !snap.AllowsGroupViewing {
		t.Errorf("snapshot terms = %+v", snap)
	}
	if len(snap.Territories) != 2 {
		t.Errorf("snapshot territories = %v, want 2", snap.Territories)
	}
	if snap.EffectiveAt != at {
		t.Errorf("effective at = %v, want %v", snap.EffectiveAt, at)
	}
}

func TestSnapshotRequiresActivatedTerms(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")

	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{ContentID: contentID, Licensor: "S", ContractRef: "C"})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, completeTerms(at))
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}

	// Not activated yet.
	if _, err := env.licensing.SnapshotTerms(ctx, tv.ID, at); err != licensing.ErrNoApplicableTerms {
		t.Errorf("error = %v, want ErrNoApplicableTerms", err)
	}
}

// --- 16. Old versions are preserved ----------------------------------------------

func TestOldVersionsPreserved(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	lic, first := activeLicense(t, env, contentID, at)

	// Create and activate a second, different version.
	second := completeTerms(at)
	second.MaxViewers = intPtr(10)
	v2, err := env.licensing.CreateTermsVersion(ctx, lic.ID, second)
	if err != nil {
		t.Fatalf("CreateTermsVersion v2: %v", err)
	}
	if _, err := env.licensing.ActivateTermsVersion(ctx, v2.ID); err != nil {
		t.Fatalf("ActivateTermsVersion v2: %v", err)
	}

	// GetTermsVersion still returns the first, unchanged version with its
	// original conditions and activation time.
	got, err := env.licensing.GetTermsVersion(ctx, first.ID)
	if err != nil {
		t.Fatalf("GetTermsVersion v1: %v", err)
	}
	if *got.MaxViewers != 4 {
		t.Errorf("v1 max viewers = %d, want 4 (unchanged)", *got.MaxViewers)
	}
	if got.ActivatedAt == nil {
		t.Error("v1 lost its activation")
	}

	// The history lists both.
	versions, err := env.licensing.ListTermsVersions(ctx, lic.ID)
	if err != nil {
		t.Fatalf("ListTermsVersions: %v", err)
	}
	if len(versions) != 2 || versions[0].ID != first.ID || versions[1].ID != v2.ID {
		t.Errorf("history = %+v, want both versions in order", versions)
	}
}

// --- Additional coverage: deletion policy, validation ----------------------------

func TestDeletingLicensedContentIsBlocked(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, at)

	// RESTRICT: content with a license cannot be deleted, so no orphan license.
	if _, err := env.db.Pool.Exec(ctx, `DELETE FROM catalog_contents WHERE id = $1`, contentID); err == nil {
		t.Fatal("deleting licensed content succeeded, want RESTRICT failure")
	}
}

func TestDeletingLicenseCascades(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	lic, activated := activeLicense(t, env, contentID, at)

	if _, err := env.db.Pool.Exec(ctx, `DELETE FROM licenses WHERE id = $1`, lic.ID); err != nil {
		t.Fatalf("delete license: %v", err)
	}

	var versions, territories int
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM license_terms_versions WHERE license_id = $1`, lic.ID).Scan(&versions); err != nil {
		t.Fatalf("count versions: %v", err)
	}
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM license_terms_territories WHERE terms_id = $1`, activated.ID).Scan(&territories); err != nil {
		t.Fatalf("count territories: %v", err)
	}
	if versions != 0 || territories != 0 {
		t.Errorf("after cascade: versions=%d territories=%d, want 0 and 0", versions, territories)
	}
}

func TestCreateTermsVersionRejectsInvalidInput(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()
	contentID := newContent(t, env, "movie", "Film")
	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{ContentID: contentID, Licensor: "S", ContractRef: "C"})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}

	cases := []struct {
		name string
		p    licensing.TermsParams
	}{
		{"bad territory", licensing.TermsParams{Territories: []string{"usa"}}},
		{"zero viewers", func() licensing.TermsParams { p := completeTerms(at); p.MaxViewers = intPtr(0); return p }()},
		{"negative duration", func() licensing.TermsParams {
			p := completeTerms(at)
			p.MaxSessionDurationSeconds = intPtr(-1)
			return p
		}()},
		{"window inverted", func() licensing.TermsParams {
			p := completeTerms(at)
			p.ValidFrom = timePtr(at)
			p.ValidUntil = timePtr(at.Add(-time.Hour))
			return p
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := env.licensing.CreateTermsVersion(ctx, lic.ID, tc.p); err != licensing.ErrInvalidInput {
				t.Errorf("error = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestCheckAvailabilityRejectsInvalidInput(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	at := time.Now()

	cases := []struct {
		name string
		req  licensing.CheckRequest
	}{
		{"bad content id", licensing.CheckRequest{ContentID: "nope", At: at, Territory: "US"}},
		{"zero time", licensing.CheckRequest{ContentID: "00000000-0000-0000-0000-000000000000", Territory: "US"}},
		{"bad territory", licensing.CheckRequest{ContentID: "00000000-0000-0000-0000-000000000000", At: at, Territory: "usa"}},
		{"negative viewers", licensing.CheckRequest{ContentID: "00000000-0000-0000-0000-000000000000", At: at, Territory: "US", ViewerCount: -1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := env.licensing.CheckAvailability(ctx, tc.req); err != licensing.ErrInvalidInput {
				t.Errorf("error = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestGetUnknownLicenseAndTerms(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	unknown := "00000000-0000-0000-0000-000000000000"

	if _, err := env.licensing.GetLicense(ctx, unknown); err != licensing.ErrNotFound {
		t.Errorf("GetLicense error = %v, want ErrNotFound", err)
	}
	if _, err := env.licensing.GetTermsVersion(ctx, unknown); err != licensing.ErrNotFound {
		t.Errorf("GetTermsVersion error = %v, want ErrNotFound", err)
	}
	if _, err := env.licensing.GetLicense(ctx, "not-a-uuid"); err != licensing.ErrNotFound {
		t.Errorf("GetLicense malformed error = %v, want ErrNotFound", err)
	}
	if _, err := env.licensing.ListTermsVersions(ctx, unknown); err != licensing.ErrNotFound {
		t.Errorf("ListTermsVersions error = %v, want ErrNotFound", err)
	}
}

// The catalog migration must keep applying cleanly alongside licensing; this is
// implicitly covered by every test above applying all migrations, but this
// test asserts the migration versions are present and applied in order.
func TestAllMigrationsApply(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	rows, err := env.db.Pool.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	defer rows.Close()

	var versions []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan version: %v", err)
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate versions: %v", err)
	}
	// The expected count is derived from the embedded migrations, so adding a
	// migration never leaves this assertion stale. Verifying it is non-zero also
	// proves the embed actually carries the files.
	want := migrations.Count()
	if want == 0 {
		t.Fatal("no embedded migrations found")
	}
	if len(versions) != want {
		t.Fatalf("applied migrations = %d (%v), want %d", len(versions), versions, want)
	}
	for i, v := range versions {
		if v != int64(i+1) {
			t.Errorf("version[%d] = %d, want %d", i, v, i+1)
		}
	}
}

package licensing

import (
	"testing"
	"time"
)

func TestStatusValid(t *testing.T) {
	cases := []struct {
		status Status
		want   bool
	}{
		{StatusDraft, true},
		{StatusActive, true},
		{StatusSuspended, true},
		{StatusRevoked, true},
		{Status(""), false},
		{Status("expired"), false},
		{Status("Active"), false},
	}
	for _, tc := range cases {
		if got := tc.status.Valid(); got != tc.want {
			t.Errorf("Status(%q).Valid() = %v, want %v", tc.status, got, tc.want)
		}
	}
}

func TestIsUUID(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"11111111-1111-1111-1111-111111111111", true},
		{"ABCDEF01-2345-6789-abcd-ef0123456789", true},
		{"", false},
		{"not-a-uuid", false},
		{"11111111-1111-1111-1111-11111111111", false},
		{"11111111-1111-1111-1111-1111111111111", false},
		{"11111111111111111111111111111111", false},
		{"11111111-1111-1111-1111-11111111111g", false},
		{"1111111-11111-1111-1111-111111111111", false},
	}
	for _, tc := range cases {
		if got := isUUID(tc.in); got != tc.want {
			t.Errorf("isUUID(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeTerritory(t *testing.T) {
	cases := []struct{ in, want string }{
		{" us ", "US"},
		{"gb", "GB"},
		{"DE", "DE"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeTerritory(tc.in); got != tc.want {
			t.Errorf("normalizeTerritory(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidTerritory(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"US", true},
		{"GB", true},
		{"us", false},
		{"USA", false},
		{"U", false},
		{"U1", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := validTerritory(tc.in); got != tc.want {
			t.Errorf("validTerritory(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeTerritories(t *testing.T) {
	// Normalisation trims, upper-cases and de-duplicates, keeping first-seen
	// order. A blank token is preserved (deduplicated) rather than silently
	// dropped, so validation can reject it instead of hiding a caller mistake.
	got := normalizeTerritories([]string{" us ", "GB", "us", "", "de"})
	want := []string{"US", "GB", "", "DE"}
	if len(got) != len(want) {
		t.Fatalf("normalizeTerritories = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("normalizeTerritories[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if normalizeTerritories(nil) != nil {
		t.Errorf("normalizeTerritories(nil) = non-nil, want nil")
	}
}

func TestValidateReference(t *testing.T) {
	if _, err := validateReference("  Studio X  "); err != nil {
		t.Errorf("valid reference rejected: %v", err)
	}
	if got, _ := validateReference("  Studio X  "); got != "Studio X" {
		t.Errorf("reference not trimmed: %q", got)
	}
	if _, err := validateReference("   "); err != ErrInvalidInput {
		t.Errorf("blank reference error = %v, want ErrInvalidInput", err)
	}
	long := make([]rune, 201)
	for i := range long {
		long[i] = 'a'
	}
	if _, err := validateReference(string(long)); err != ErrInvalidInput {
		t.Errorf("over-long reference error = %v, want ErrInvalidInput", err)
	}
}

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }
func timePtr(v time.Time) *time.Time {
	return &v
}

// completeVersion builds a complete, activated-in-memory terms version.
func completeVersion(id, licenseID string, group bool, maxViewers, maxDuration int, from time.Time, until *time.Time, territories ...string) TermsVersion {
	activated := from
	return TermsVersion{
		ID:                        id,
		LicenseID:                 licenseID,
		Version:                   1,
		AllowsGroupViewing:        boolPtr(group),
		MaxViewers:                intPtr(maxViewers),
		MaxSessionDurationSeconds: intPtr(maxDuration),
		ValidFrom:                 timePtr(from),
		ValidUntil:                until,
		ActivatedAt:               &activated,
		Territories:               territories,
	}
}

func TestEvaluateAvailabilityNoLicense(t *testing.T) {
	at := time.Now()
	got := evaluateAvailability(availabilityData{}, CheckRequest{At: at}, "US")
	if got.Outcome != OutcomeNoLicense || got.Allowed {
		t.Errorf("outcome = %q allowed=%v, want no_license and denied", got.Outcome, got.Allowed)
	}
}

func TestEvaluateAvailabilityInactiveLicense(t *testing.T) {
	at := time.Now()
	cases := []struct {
		status Status
		want   AvailabilityOutcome
	}{
		{StatusDraft, OutcomeLicenseDraft},
		{StatusSuspended, OutcomeLicenseSuspended},
		{StatusRevoked, OutcomeLicenseRevoked},
	}
	for _, tc := range cases {
		data := availabilityData{Licenses: []License{{ID: "l1", Status: tc.status}}}
		got := evaluateAvailability(data, CheckRequest{At: at}, "US")
		if got.Outcome != tc.want || got.Allowed {
			t.Errorf("status %q -> outcome %q allowed=%v, want %q and denied", tc.status, got.Outcome, got.Allowed, tc.want)
		}
	}
}

func TestEvaluateAvailabilityNoActiveTerms(t *testing.T) {
	at := time.Now()
	data := availabilityData{Licenses: []License{{ID: "l1", Status: StatusActive}}}
	got := evaluateAvailability(data, CheckRequest{At: at}, "US")
	if got.Outcome != OutcomeNoActiveTerms || got.Allowed {
		t.Errorf("outcome = %q allowed=%v, want no_active_terms and denied", got.Outcome, got.Allowed)
	}
}

func TestEvaluateAvailabilityAllowed(t *testing.T) {
	at := time.Now()
	from := at.Add(-24 * time.Hour)
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusActive, ContentID: "c1"}},
		Versions: []TermsVersion{completeVersion("v1", "l1", true, 4, 7200, from, nil, "US", "CA")},
	}
	got := evaluateAvailability(data, CheckRequest{
		ContentID: "c1", At: at, Territory: "US", ViewerCount: 4, SessionDurationSeconds: 7200,
	}, "US")
	if !got.Allowed || got.Outcome != OutcomeAllowed {
		t.Fatalf("outcome = %q allowed=%v, want allowed", got.Outcome, got.Allowed)
	}
	if got.Snapshot == nil {
		t.Fatal("no snapshot produced for an allowed decision")
	}
	if got.Snapshot.TermsVersionID != "v1" || got.Snapshot.MaxViewers != 4 {
		t.Errorf("snapshot = %+v", got.Snapshot)
	}
}

func TestEvaluateAvailabilityGroupViewingDenied(t *testing.T) {
	at := time.Now()
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusActive}},
		Versions: []TermsVersion{completeVersion("v1", "l1", false, 4, 7200, at.Add(-time.Hour), nil, "US")},
	}
	got := evaluateAvailability(data, CheckRequest{At: at, Territory: "US", ViewerCount: 1}, "US")
	if got.Outcome != OutcomeGroupViewingDenied || got.Allowed {
		t.Errorf("outcome = %q allowed=%v, want group_viewing_denied and denied", got.Outcome, got.Allowed)
	}
}

func TestEvaluateAvailabilityTooManyViewers(t *testing.T) {
	at := time.Now()
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusActive}},
		Versions: []TermsVersion{completeVersion("v1", "l1", true, 4, 7200, at.Add(-time.Hour), nil, "US")},
	}
	got := evaluateAvailability(data, CheckRequest{At: at, Territory: "US", ViewerCount: 5}, "US")
	if got.Outcome != OutcomeTooManyViewers || got.Allowed {
		t.Errorf("outcome = %q allowed=%v, want too_many_viewers and denied", got.Outcome, got.Allowed)
	}
}

func TestEvaluateAvailabilityDurationExceeded(t *testing.T) {
	at := time.Now()
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusActive}},
		Versions: []TermsVersion{completeVersion("v1", "l1", true, 4, 7200, at.Add(-time.Hour), nil, "US")},
	}
	got := evaluateAvailability(data, CheckRequest{At: at, Territory: "US", ViewerCount: 2, SessionDurationSeconds: 7201}, "US")
	if got.Outcome != OutcomeDurationExceeded || got.Allowed {
		t.Errorf("outcome = %q allowed=%v, want duration_exceeded and denied", got.Outcome, got.Allowed)
	}
}

func TestEvaluateAvailabilityTerritoryNotAllowed(t *testing.T) {
	at := time.Now()
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusActive}},
		Versions: []TermsVersion{completeVersion("v1", "l1", true, 4, 7200, at.Add(-time.Hour), nil, "US")},
	}
	got := evaluateAvailability(data, CheckRequest{At: at, Territory: "DE", ViewerCount: 2}, "DE")
	if got.Outcome != OutcomeTerritoryNotAllowed || got.Allowed {
		t.Errorf("outcome = %q allowed=%v, want territory_not_allowed and denied", got.Outcome, got.Allowed)
	}
}

func TestEvaluateAvailabilityNotYetValid(t *testing.T) {
	at := time.Now()
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusActive}},
		Versions: []TermsVersion{completeVersion("v1", "l1", true, 4, 7200, at.Add(time.Hour), nil, "US")},
	}
	got := evaluateAvailability(data, CheckRequest{At: at, Territory: "US", ViewerCount: 2}, "US")
	if got.Outcome != OutcomeNotYetValid || got.Allowed {
		t.Errorf("outcome = %q allowed=%v, want not_yet_valid and denied", got.Outcome, got.Allowed)
	}
}

func TestEvaluateAvailabilityExpired(t *testing.T) {
	at := time.Now()
	until := at.Add(-time.Minute)
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusActive}},
		Versions: []TermsVersion{completeVersion("v1", "l1", true, 4, 7200, at.Add(-48*time.Hour), timePtr(until), "US")},
	}
	got := evaluateAvailability(data, CheckRequest{At: at, Territory: "US", ViewerCount: 2}, "US")
	if got.Outcome != OutcomeExpired || got.Allowed {
		t.Errorf("outcome = %q allowed=%v, want expired and denied", got.Outcome, got.Allowed)
	}
}

func TestEvaluateAvailabilityAmbiguous(t *testing.T) {
	at := time.Now()
	from := at.Add(-time.Hour)
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusActive}, {ID: "l2", Status: StatusActive}},
		Versions: []TermsVersion{
			completeVersion("v1", "l1", true, 4, 7200, from, nil, "US"),
			completeVersion("v2", "l2", true, 10, 7200, from, nil, "US"),
		},
	}
	got := evaluateAvailability(data, CheckRequest{At: at, Territory: "US", ViewerCount: 2}, "US")
	if got.Outcome != OutcomeAmbiguous || got.Allowed {
		t.Errorf("outcome = %q allowed=%v, want ambiguous and denied", got.Outcome, got.Allowed)
	}
}

func TestEvaluateAvailabilityAmbiguityIsNotFailOpen(t *testing.T) {
	at := time.Now()
	from := at.Add(-time.Hour)
	// Two applicable versions: one denies group viewing, the other allows it.
	// The permissive one must NOT be chosen; the result is ambiguous.
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusActive}, {ID: "l2", Status: StatusActive}},
		Versions: []TermsVersion{
			completeVersion("v1", "l1", false, 1, 60, from, nil, "US"),
			completeVersion("v2", "l2", true, 100, 7200, from, nil, "US"),
		},
	}
	got := evaluateAvailability(data, CheckRequest{At: at, Territory: "US", ViewerCount: 50, SessionDurationSeconds: 60}, "US")
	if got.Allowed || got.Outcome != OutcomeAmbiguous {
		t.Errorf("outcome = %q allowed=%v, want ambiguous and denied", got.Outcome, got.Allowed)
	}
}

func TestEvaluateAvailabilityIncompleteVersionNeverAllows(t *testing.T) {
	at := time.Now()
	// An activated version missing a condition must never authorize.
	incomplete := completeVersion("v1", "l1", true, 4, 7200, at.Add(-time.Hour), nil, "US")
	incomplete.MaxViewers = nil
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusActive}},
		Versions: []TermsVersion{incomplete},
	}
	got := evaluateAvailability(data, CheckRequest{At: at, Territory: "US", ViewerCount: 1}, "US")
	if got.Allowed {
		t.Fatalf("incomplete terms allowed access (fail-open): outcome %q", got.Outcome)
	}
}

func TestEvaluateAvailabilityUsesOnlyActiveLicenses(t *testing.T) {
	at := time.Now()
	// A single activated version but the license is suspended: must deny.
	data := availabilityData{
		Licenses: []License{{ID: "l1", Status: StatusSuspended}},
		Versions: []TermsVersion{completeVersion("v1", "l1", true, 4, 7200, at.Add(-time.Hour), nil, "US")},
	}
	got := evaluateAvailability(data, CheckRequest{At: at, Territory: "US", ViewerCount: 2}, "US")
	if got.Allowed || got.Outcome != OutcomeLicenseSuspended {
		t.Errorf("outcome = %q allowed=%v, want license_suspended and denied", got.Outcome, got.Allowed)
	}
}

func TestBuildSnapshotCopiesTerritories(t *testing.T) {
	at := time.Now()
	license := License{ID: "l1", ContentID: "c1"}
	tv := completeVersion("v1", "l1", true, 5, 3600, at.Add(-time.Hour), nil, "US", "CA")
	snap := buildSnapshot(license, tv, at)

	// Mutating the source territories must not affect the snapshot.
	tv.Territories[0] = "XX"
	if snap.Territories[0] != "US" {
		t.Errorf("snapshot territories aliased the source: %v", snap.Territories)
	}
	if snap.ContentID != "c1" || snap.MaxViewers != 5 || snap.EffectiveAt != at {
		t.Errorf("snapshot = %+v", snap)
	}
}

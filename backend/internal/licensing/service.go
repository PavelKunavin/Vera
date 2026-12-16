package licensing

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Service implements the licensing use cases: creating licenses and their
// versioned terms, activating versions and changing license status, and the
// availability check that decides whether a use of a catalog entry is allowed.
// Its dependencies are injected explicitly and it holds no global state.
type Service struct {
	store  *store
	logger *slog.Logger
}

// NewService builds the licensing service on top of the given pool.
func NewService(pool *pgxpool.Pool, logger *slog.Logger) *Service {
	return &Service{store: newStore(pool), logger: logger}
}

// CreateLicense creates a new license for a catalog entry in the draft status.
// Use SetStatus to activate it. The licensor and contract reference are
// required and trimmed; an unknown content, a malformed reference or a content
// id that does not exist in the catalog returns an error (the foreign key
// rejects the latter).
func (s *Service) CreateLicense(ctx context.Context, p LicenseParams) (License, error) {
	if !isUUID(p.ContentID) {
		return License{}, ErrInvalidInput
	}
	licensor, err := validateReference(p.Licensor)
	if err != nil {
		return License{}, err
	}
	contractRef, err := validateReference(p.ContractRef)
	if err != nil {
		return License{}, err
	}
	return s.store.createLicense(ctx, LicenseParams{
		ContentID:   p.ContentID,
		Licensor:    licensor,
		ContractRef: contractRef,
	})
}

// GetLicense returns a license by id, or ErrNotFound.
func (s *Service) GetLicense(ctx context.Context, id string) (License, error) {
	if !isUUID(id) {
		return License{}, ErrNotFound
	}
	l, err := s.store.getLicense(ctx, id)
	if err != nil {
		if isNotFound(err) {
			return License{}, ErrNotFound
		}
		return License{}, err
	}
	return l, nil
}

// SetStatus moves a license to a new status. Only the active, suspended and
// revoked statuses can be set (a license is created as draft and never returns
// to it). A revoked license is final: any change to it is ErrLicenseRevoked.
func (s *Service) SetStatus(ctx context.Context, licenseID string, status Status) (License, error) {
	if !isUUID(licenseID) {
		return License{}, ErrNotFound
	}
	switch status {
	case StatusActive, StatusSuspended, StatusRevoked:
		// Allowed transition targets.
	default:
		return License{}, ErrInvalidInput
	}

	l, err := s.store.setLicenseStatus(ctx, licenseID, status)
	if err != nil {
		if isNotFound(err) {
			return License{}, ErrNotFound
		}
		if errors.Is(err, errLicenseRevoked) {
			return License{}, ErrLicenseRevoked
		}
		return License{}, err
	}
	return l, nil
}

// CreateTermsVersion adds a new terms version to a license. Existing versions
// are never modified: changing the conditions means creating a new version.
// The new version is created unactivated, so it does not affect the
// availability check until it is activated. Territories, when supplied, are
// normalised and stored with the version. A revoked license cannot receive new
// versions (ErrLicenseRevoked).
func (s *Service) CreateTermsVersion(ctx context.Context, licenseID string, p TermsParams) (TermsVersion, error) {
	if !isUUID(licenseID) {
		return TermsVersion{}, ErrNotFound
	}

	territories := normalizeTerritories(p.Territories)
	for _, code := range territories {
		if !validTerritory(code) {
			return TermsVersion{}, ErrInvalidInput
		}
	}

	if p.MaxViewers != nil && *p.MaxViewers < 1 {
		return TermsVersion{}, ErrInvalidInput
	}
	if p.MaxSessionDurationSeconds != nil && *p.MaxSessionDurationSeconds < 1 {
		return TermsVersion{}, ErrInvalidInput
	}
	if p.ValidFrom != nil && p.ValidUntil != nil && !p.ValidUntil.After(*p.ValidFrom) {
		return TermsVersion{}, ErrInvalidInput
	}

	tv, err := s.store.createTermsVersion(ctx, licenseID, p, territories)
	if err != nil {
		if isNotFound(err) {
			return TermsVersion{}, ErrNotFound
		}
		if errors.Is(err, errLicenseRevoked) {
			return TermsVersion{}, ErrLicenseRevoked
		}
		return TermsVersion{}, err
	}
	return tv, nil
}

// GetTermsVersion returns a terms version, with its territories, by id. It
// returns activated and unactivated versions alike; callers that need to know
// whether the version is usable check ActivatedAt.
func (s *Service) GetTermsVersion(ctx context.Context, id string) (TermsVersion, error) {
	if !isUUID(id) {
		return TermsVersion{}, ErrNotFound
	}
	tv, err := s.store.getTermsVersion(ctx, id)
	if err != nil {
		if isNotFound(err) {
			return TermsVersion{}, ErrNotFound
		}
		return TermsVersion{}, err
	}
	return tv, nil
}

// ListTermsVersions returns every version of a license, ordered by version
// number, including old versions, so the full history is available.
func (s *Service) ListTermsVersions(ctx context.Context, licenseID string) ([]TermsVersion, error) {
	if !isUUID(licenseID) {
		return nil, ErrNotFound
	}
	if _, err := s.store.getLicense(ctx, licenseID); err != nil {
		if isNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	versions, err := s.store.listTermsVersions(ctx, licenseID)
	if err != nil {
		return nil, err
	}
	if versions == nil {
		versions = []TermsVersion{}
	}
	return versions, nil
}

// ActivateTermsVersion activates a terms version so it participates in the
// availability check. Activation requires the version to be complete: all
// conditions present and at least one territory. An incomplete version is
// refused (ErrTermsIncomplete); the database enforces the same rules, so the
// failure is reported even under a race. Activating an already active version
// is idempotent.
func (s *Service) ActivateTermsVersion(ctx context.Context, id string) (TermsVersion, error) {
	if !isUUID(id) {
		return TermsVersion{}, ErrNotFound
	}
	tv, err := s.store.activateTermsVersion(ctx, id)
	if err != nil {
		if isNotFound(err) {
			return TermsVersion{}, ErrNotFound
		}
		if isCheckViolation(err) {
			// The database rejected an incomplete version or one with no
			// territory.
			return TermsVersion{}, ErrTermsIncomplete
		}
		return TermsVersion{}, err
	}
	return tv, nil
}

// CheckAvailability decides whether a use of a catalog entry is permitted.
//
// The result is always a Decision; an error is returned only for a caller
// mistake (a malformed identifier, a malformed territory, a missing instant, or
// a negative count). Every denial has its own AvailabilityOutcome, and the
// check never fails open: an unknown or incomplete condition denies access
// rather than allowing it. If several terms versions apply at once, the result
// is OutcomeAmbiguous rather than an arbitrary pick.
func (s *Service) CheckAvailability(ctx context.Context, req CheckRequest) (Decision, error) {
	if !isUUID(req.ContentID) {
		return Decision{}, ErrInvalidInput
	}
	if req.At.IsZero() {
		return Decision{}, ErrInvalidInput
	}
	territory := normalizeTerritory(req.Territory)
	if !validTerritory(territory) {
		return Decision{}, ErrInvalidInput
	}
	if req.ViewerCount < 0 || req.SessionDurationSeconds < 0 {
		return Decision{}, ErrInvalidInput
	}

	data, err := s.store.loadAvailabilityData(ctx, req.ContentID)
	if err != nil {
		return Decision{}, err
	}

	return evaluateAvailabilityIn(data, req, territory, false), nil
}

// CheckAvailabilityAnyTerritory decides whether a use of a content entry is
// permitted in at least one of the territories the applicable terms cover. It
// exists for the moment before a concrete territory is known (for example when a
// cinema room owner selects a film, while the territory is fixed later, when the
// viewing session is created). It reuses the same evaluation as
// CheckAvailability, only skipping the single-territory requirement; a use
// permitted by several competing versions is still OutcomeAmbiguous, and every
// per-use constraint (group viewing, viewer count, duration) still applies. It
// is a pre-check, never a substitute for the session's own, territory-specific
// CheckAvailability.
func (s *Service) CheckAvailabilityAnyTerritory(ctx context.Context, req CheckRequest) (Decision, error) {
	if !isUUID(req.ContentID) {
		return Decision{}, ErrInvalidInput
	}
	if req.At.IsZero() {
		return Decision{}, ErrInvalidInput
	}
	if req.ViewerCount < 0 || req.SessionDurationSeconds < 0 {
		return Decision{}, ErrInvalidInput
	}

	data, err := s.store.loadAvailabilityData(ctx, req.ContentID)
	if err != nil {
		return Decision{}, err
	}

	return evaluateAvailabilityIn(data, req, "", true), nil
}

// SnapshotTerms captures the terms of an activated version at an instant, as a
// TermsSnapshot. Only an activated version can be snapshotted: a version that
// is not active is not usable and yields ErrNoApplicableTerms. The snapshot is
// independent of later changes to the license, which is exactly its purpose:
// a future viewing module stores it so the conditions governing a session can
// be reconstructed even after the license changes.
func (s *Service) SnapshotTerms(ctx context.Context, termsVersionID string, at time.Time) (TermsSnapshot, error) {
	if !isUUID(termsVersionID) {
		return TermsSnapshot{}, ErrNotFound
	}
	if at.IsZero() {
		return TermsSnapshot{}, ErrInvalidInput
	}

	tv, err := s.store.getTermsVersion(ctx, termsVersionID)
	if err != nil {
		if isNotFound(err) {
			return TermsSnapshot{}, ErrNotFound
		}
		return TermsSnapshot{}, err
	}
	if tv.ActivatedAt == nil || !termsComplete(tv) {
		return TermsSnapshot{}, ErrNoApplicableTerms
	}

	var license License
	if l, err := s.store.getLicense(ctx, tv.LicenseID); err == nil {
		license = l
	} else if !isNotFound(err) {
		return TermsSnapshot{}, err
	}

	return buildSnapshot(license, tv, at), nil
}

// termsComplete reports whether a terms version carries every condition the
// availability check relies on. The database guarantees this for activated
// versions; the Service re-checks so a hand-edited row cannot silently become
// usable.
func termsComplete(tv TermsVersion) bool {
	return tv.AllowsGroupViewing != nil &&
		tv.MaxViewers != nil &&
		tv.MaxSessionDurationSeconds != nil &&
		tv.ValidFrom != nil
}

// evaluateAvailability applies the availability rules to loaded license data.
//
// The rules are evaluated in fixed stages so the reported reason is
// deterministic: whether any license exists, whether any is active, whether an
// activated terms version exists, whether a version applies to the territory
// and validity window, and finally the per-use constraints (group viewing,
// viewer count, duration).
//
// When anyTerritory is true the single-territory stage is skipped: a version is
// applicable if its validity window matches, regardless of territory. This is
// used only for a pre-check before a concrete territory is known; a version
// whose conditions were captured for a specific territory is still treated as
// covering it.
//
// Ambiguity is decided at the applicability stage, not after the per-use
// checks: if more than one activated version of the active licenses applies to
// the content, territory and instant, the applicable one cannot be determined
// and the result is OutcomeAmbiguous. Crucially, this happens before any
// permissive condition is consulted, so the check never fails open by picking
// the more permissive of two competing versions.
func evaluateAvailability(data availabilityData, req CheckRequest, territory string) Decision {
	return evaluateAvailabilityIn(data, req, territory, false)
}

// evaluateAvailabilityIn is evaluateAvailability with an explicit
// any-territory flag; see evaluateAvailability for the rule description.
func evaluateAvailabilityIn(data availabilityData, req CheckRequest, territory string, anyTerritory bool) Decision {
	if len(data.Licenses) == 0 {
		return Decision{Outcome: OutcomeNoLicense}
	}

	active := make([]License, 0, len(data.Licenses))
	for _, l := range data.Licenses {
		if l.Status == StatusActive {
			active = append(active, l)
		}
	}
	if len(active) == 0 {
		return Decision{Outcome: inactiveLicenseOutcome(data.Licenses)}
	}

	activeIDs := make(map[string]struct{}, len(active))
	for _, l := range active {
		activeIDs[l.ID] = struct{}{}
	}

	// Activated terms versions belonging to active licenses.
	var activated []TermsVersion
	for _, v := range data.Versions {
		if _, ok := activeIDs[v.LicenseID]; ok {
			activated = append(activated, v)
		}
	}
	if len(activated) == 0 {
		return Decision{Outcome: OutcomeNoActiveTerms}
	}

	// Stage: territory. Skipped for the any-territory pre-check, where every
	// activated version is a candidate and the validity window decides.
	var territoryMatches []TermsVersion
	if anyTerritory {
		territoryMatches = activated
	} else {
		for _, v := range activated {
			if containsTerritory(v.Territories, territory) {
				territoryMatches = append(territoryMatches, v)
			}
		}
		if len(territoryMatches) == 0 {
			return Decision{Outcome: OutcomeTerritoryNotAllowed}
		}
	}

	// Stage: validity window. Tracking the exclusion reasons lets a denial be
	// described precisely.
	var (
		inWindow       []TermsVersion
		sawNotYetValid bool
		sawExpired     bool
	)
	for _, v := range territoryMatches {
		if !validFromPassed(v, req.At) {
			sawNotYetValid = true
			continue
		}
		if !validUntilNotPassed(v, req.At) {
			sawExpired = true
			continue
		}
		inWindow = append(inWindow, v)
	}
	if len(inWindow) == 0 {
		if sawNotYetValid {
			return Decision{Outcome: OutcomeNotYetValid}
		}
		if sawExpired {
			return Decision{Outcome: OutcomeExpired}
		}
		return Decision{Outcome: OutcomeNoActiveTerms}
	}

	// Applicable versions must be complete. Activation guarantees this; the
	// filter defends against a hand-edited row, which must never be usable.
	applicable := make([]TermsVersion, 0, len(inWindow))
	for _, v := range inWindow {
		if termsComplete(v) {
			applicable = append(applicable, v)
		}
	}
	if len(applicable) == 0 {
		return Decision{Outcome: OutcomeNoActiveTerms}
	}

	// Ambiguity is decided here, before any permissive condition is checked.
	if len(applicable) > 1 {
		return Decision{Outcome: OutcomeAmbiguous}
	}

	tv := applicable[0]
	license := licenseByID(active, tv.LicenseID)

	if !*tv.AllowsGroupViewing {
		return Decision{Outcome: OutcomeGroupViewingDenied, License: &license, Terms: &tv}
	}
	if req.ViewerCount > *tv.MaxViewers {
		return Decision{Outcome: OutcomeTooManyViewers, License: &license, Terms: &tv}
	}
	if req.SessionDurationSeconds > *tv.MaxSessionDurationSeconds {
		return Decision{Outcome: OutcomeDurationExceeded, License: &license, Terms: &tv}
	}

	snapshot := buildSnapshot(license, tv, req.At)
	return Decision{
		Allowed:  true,
		Outcome:  OutcomeAllowed,
		License:  &license,
		Terms:    &tv,
		Snapshot: &snapshot,
	}
}

// inactiveLicenseOutcome picks a reason when licenses exist but none is
// active. When several distinct statuses are present, a deterministic
// precedence is used (revoked, then suspended, then draft); it only affects the
// reported reason, since every branch denies.
func inactiveLicenseOutcome(licenses []License) AvailabilityOutcome {
	seen := make(map[Status]bool, 3)
	for _, l := range licenses {
		seen[l.Status] = true
	}
	switch {
	case seen[StatusRevoked]:
		return OutcomeLicenseRevoked
	case seen[StatusSuspended]:
		return OutcomeLicenseSuspended
	case seen[StatusDraft]:
		return OutcomeLicenseDraft
	default:
		// A non-active status we do not know: deny conservatively.
		return OutcomeNoLicense
	}
}

// validFromPassed reports whether the version's start is not after at.
func validFromPassed(v TermsVersion, at time.Time) bool {
	return v.ValidFrom != nil && !at.Before(*v.ValidFrom)
}

// validUntilNotPassed reports whether the version's end has not been reached.
// A nil end means open-ended.
func validUntilNotPassed(v TermsVersion, at time.Time) bool {
	return v.ValidUntil == nil || at.Before(*v.ValidUntil)
}

// containsTerritory reports whether code is among the version's territories.
func containsTerritory(territories []string, code string) bool {
	for _, t := range territories {
		if t == code {
			return true
		}
	}
	return false
}

// licenseByID returns the license with the given id from the slice, or a zero
// License when absent.
func licenseByID(licenses []License, id string) License {
	for _, l := range licenses {
		if l.ID == id {
			return l
		}
	}
	return License{}
}

// buildSnapshot captures a complete, activated terms version as a snapshot.
func buildSnapshot(license License, tv TermsVersion, at time.Time) TermsSnapshot {
	return TermsSnapshot{
		LicenseID:                 license.ID,
		ContentID:                 license.ContentID,
		TermsVersionID:            tv.ID,
		Version:                   tv.Version,
		AllowsGroupViewing:        *tv.AllowsGroupViewing,
		MaxViewers:                *tv.MaxViewers,
		MaxSessionDurationSeconds: *tv.MaxSessionDurationSeconds,
		ValidFrom:                 *tv.ValidFrom,
		ValidUntil:                tv.ValidUntil,
		Territories:               append([]string(nil), tv.Territories...),
		EffectiveAt:               at,
	}
}

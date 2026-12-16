// Package licensing implements the Vera content licensing module: the
// conditions under which a catalog entry may be used for a shared, remote
// viewing session, and the check that answers whether a given use is allowed.
//
// The module owns the licenses, license_terms_versions and
// license_terms_territories tables. It references the catalog module's
// catalog_contents table through a foreign key only: licensing never writes to
// catalog tables, it only records which catalog entry a license is about. This
// mirrors how cinemaroom references identity's accounts table. There is
// deliberately no cross-module read of catalog rows; the foreign key is the
// agreed contract that a license always points at real content.
//
// What this module deliberately does not do: integrations with real rights
// holders, storage of legal documents, contract signing, revenue-share
// calculations, payments and refunds, DRM, playback, or issuing playback URLs
// or tokens. It also does not create ViewingSession state. Availability is
// decided here; whether the content may actually be played, and the session
// itself, belong to future modules.
//
// Terms are versioned. An activated terms version is immutable, so the terms a
// session was created under cannot be changed retroactively. To change the
// conditions, a new version is created. TermsSnapshot is the immutable capture
// a future viewing module is expected to store alongside a session, so the
// exact conditions that applied can be reconstructed later.
package licensing

import (
	"errors"
	"time"
)

// Status is the lifecycle status of a license. Only an active license may be
// used for a session.
type Status string

const (
	// StatusDraft is a license that is being prepared and cannot be used.
	StatusDraft Status = "draft"

	// StatusActive is a license that may be used for a session, subject to
	// its terms.
	StatusActive Status = "active"

	// StatusSuspended is a temporarily disabled license. It cannot be used,
	// but may be reactivated.
	StatusSuspended Status = "suspended"

	// StatusRevoked is a permanently withdrawn license. It cannot be used and
	// cannot be changed back.
	StatusRevoked Status = "revoked"
)

// Valid reports whether s is a known license status.
func (s Status) Valid() bool {
	switch s {
	case StatusDraft, StatusActive, StatusSuspended, StatusRevoked:
		return true
	default:
		return false
	}
}

// Sentinel errors returned by the Service. They describe caller mistakes or
// "nothing found" conditions; a denied availability check is a normal result
// (see Decision and AvailabilityOutcome), not an error.
var (
	// ErrNotFound is returned when a license or terms version does not exist.
	ErrNotFound = errors.New("licensing: not found")

	// ErrInvalidInput is returned when a caller supplies an invalid argument,
	// such as a malformed identifier, an unknown status, or a bad territory.
	ErrInvalidInput = errors.New("licensing: invalid input")

	// ErrTermsIncomplete is returned when activation is attempted on a terms
	// version that is missing a condition, or has no territory.
	ErrTermsIncomplete = errors.New("licensing: terms version is incomplete")

	// ErrLicenseRevoked is returned when a revoked license is modified. A
	// revoked license is final.
	ErrLicenseRevoked = errors.New("licensing: license is revoked")

	// ErrNoApplicableTerms is returned when no active terms version applies to
	// a content/territory/time request, so no snapshot can be taken.
	ErrNoApplicableTerms = errors.New("licensing: no applicable terms version")

	// ErrAmbiguousTerms is returned when several terms versions apply at once
	// and the applicable one cannot be determined.
	ErrAmbiguousTerms = errors.New("licensing: ambiguous applicable terms versions")

	// errRowNotFound is the module-internal "row not found" sentinel. It is
	// wrapped, never returned to callers and never leaks.
	errRowNotFound = errors.New("licensing: row not found")

	// errLicenseRevoked is the module-internal sentinel for an attempt to
	// modify a revoked license. The Service maps it to ErrLicenseRevoked.
	errLicenseRevoked = errors.New("licensing: license is revoked")
)

// License is the right to use one catalog entry, by one licensor, under one
// contract. Its conditions live in versioned terms.
type License struct {
	ID          string
	ContentID   string
	Licensor    string
	ContractRef string
	Status      Status
	CreatedAt   time.Time
}

// TermsVersion is one version of a license's conditions. A version that has
// not been activated may be incomplete; an activated version is complete and
// immutable.
//
// The pointer fields distinguish "not specified" (nil) from a real zero value,
// which matters because activation refuses incomplete conditions: an unknown
// condition must never be treated as permission.
type TermsVersion struct {
	ID        string
	LicenseID string
	// Version is the version number, unique within the license.
	Version int

	// AllowsGroupViewing is whether a shared remote viewing session is
	// permitted. Required for activation.
	AllowsGroupViewing *bool

	// MaxViewers is the maximum number of viewers for one session. Required
	// for activation.
	MaxViewers *int

	// MaxSessionDurationSeconds is the maximum duration of one session.
	// Required for activation.
	MaxSessionDurationSeconds *int

	// ValidFrom is the start of the validity window (inclusive). Required for
	// activation.
	ValidFrom *time.Time

	// ValidUntil is the end of the validity window (exclusive). Nil means the
	// licence is open-ended.
	ValidUntil *time.Time

	CreatedAt   time.Time
	ActivatedAt *time.Time

	// Territories are the ISO 3166-1 alpha-2 country codes this version
	// applies to. At least one is required for activation.
	Territories []string
}

// TermsSnapshot is an immutable capture of the terms that applied to a content
// entry at a moment, for one territory. A future viewing module is expected to
// store it alongside a session so the conditions that governed that session
// remain reconstructible even after the license is edited, suspended or
// revoked. It is only produced from an activated (hence complete) version, so
// all its fields are concrete.
type TermsSnapshot struct {
	LicenseID                 string
	ContentID                 string
	TermsVersionID            string
	Version                   int
	AllowsGroupViewing        bool
	MaxViewers                int
	MaxSessionDurationSeconds int
	ValidFrom                 time.Time
	ValidUntil                *time.Time
	Territories               []string
	// EffectiveAt is the moment the terms were resolved for.
	EffectiveAt time.Time
}

// LicenseParams describes a new license. The license is always created in the
// draft status.
type LicenseParams struct {
	ContentID   string
	Licensor    string
	ContractRef string
}

// TermsParams describes a new terms version. Any field may be omitted while
// drafting; activation then refuses the version as incomplete.
type TermsParams struct {
	AllowsGroupViewing        *bool
	MaxViewers                *int
	MaxSessionDurationSeconds *int
	ValidFrom                 *time.Time
	ValidUntil                *time.Time
	Territories               []string
}

// CheckRequest asks whether a specific use of a content entry is allowed.
type CheckRequest struct {
	// ContentID is the catalog entry to use.
	ContentID string

	// At is the moment to evaluate the license at. It is required, so the
	// result is deterministic and never depends on wall-clock time.
	At time.Time

	// Territory is the ISO 3166-1 alpha-2 country code of the session.
	Territory string

	// ViewerCount is the number of viewers expected in the session.
	ViewerCount int

	// SessionDurationSeconds is the expected duration of the session.
	SessionDurationSeconds int
}

// AvailabilityOutcome is the typed result of an availability check. Every
// denial has its own outcome, so a caller can tell "no license at all" apart
// from "the license does not cover this territory", and so on.
type AvailabilityOutcome string

const (
	// OutcomeAllowed means the use is permitted by exactly one applicable
	// terms version.
	OutcomeAllowed AvailabilityOutcome = "allowed"

	// OutcomeNoLicense means no license exists for the content.
	OutcomeNoLicense AvailabilityOutcome = "no_license"

	// OutcomeLicenseDraft means the only matching license is still a draft.
	OutcomeLicenseDraft AvailabilityOutcome = "license_draft"

	// OutcomeLicenseSuspended means the only matching license is suspended.
	OutcomeLicenseSuspended AvailabilityOutcome = "license_suspended"

	// OutcomeLicenseRevoked means the only matching license is revoked.
	OutcomeLicenseRevoked AvailabilityOutcome = "license_revoked"

	// OutcomeNoActiveTerms means an active license has no activated terms
	// version, so it cannot authorize anything.
	OutcomeNoActiveTerms AvailabilityOutcome = "no_active_terms"

	// OutcomeNotYetValid means the applicable terms version has not started
	// yet.
	OutcomeNotYetValid AvailabilityOutcome = "not_yet_valid"

	// OutcomeExpired means the applicable terms version has already ended.
	OutcomeExpired AvailabilityOutcome = "expired"

	// OutcomeTerritoryNotAllowed means no applicable terms version covers the
	// requested territory.
	OutcomeTerritoryNotAllowed AvailabilityOutcome = "territory_not_allowed"

	// OutcomeGroupViewingDenied means the applicable terms version does not
	// permit shared remote viewing.
	OutcomeGroupViewingDenied AvailabilityOutcome = "group_viewing_denied"

	// OutcomeTooManyViewers means the viewer count exceeds the maximum.
	OutcomeTooManyViewers AvailabilityOutcome = "too_many_viewers"

	// OutcomeDurationExceeded means the session would run longer than allowed.
	OutcomeDurationExceeded AvailabilityOutcome = "duration_exceeded"

	// OutcomeAmbiguous means several terms versions apply at once and the
	// applicable one cannot be determined. The check never picks one
	// arbitrarily.
	OutcomeAmbiguous AvailabilityOutcome = "ambiguous"
)

// Decision is the result of an availability check. Allowed is true only for
// OutcomeAllowed. The License and Terms that were evaluated are attached when
// a single one was applicable; a Snapshot is attached when the use is allowed.
type Decision struct {
	Allowed  bool
	Outcome  AvailabilityOutcome
	License  *License
	Terms    *TermsVersion
	Snapshot *TermsSnapshot
}

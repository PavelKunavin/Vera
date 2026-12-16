// Package catalog implements the Vera content catalog module: the description
// of content that is available in the application — movies and series, their
// seasons and episodes — together with the metadata needed to browse them.
//
// The module owns the catalog_contents, catalog_seasons and catalog_episodes
// tables. It has no foreign keys into other modules and no other module writes
// its tables, so it can be reasoned about on its own.
//
// The public read API (listing and reading published content) stays public. In
// addition, the module exposes administrative write operations — creating,
// editing and publishing a film — that are only reachable through the
// authorization layer in the HTTP adapter (an administrator account). The
// catalog itself has no notion of users or roles: it trusts the caller that the
// adapter has already authorized, exactly as it trusts the caller of a read.
//
// What this module deliberately does not do: licensing and per-user viewing
// rights, playback URLs or tokens, media delivery, DRM, purchases. Whether a
// given user may watch an entry is a licensing concern, not a catalog one; the
// catalog only says that an entry is (or is not) published. The videoSource
// field is a *reference* to where the media lives, never a playable URL or a
// token: issuing a real playback URL is a separate, later concern.
package catalog

import (
	"errors"
	"time"
)

// ContentType distinguishes the two kinds of catalog entry.
type ContentType string

const (
	// ContentTypeMovie is a single film with its own metadata.
	ContentTypeMovie ContentType = "movie"

	// ContentTypeSeries is a show that owns seasons and, through them,
	// episodes.
	ContentTypeSeries ContentType = "series"
)

// Valid reports whether t is a known content type.
func (t ContentType) Valid() bool {
	return t == ContentTypeMovie || t == ContentTypeSeries
}

// Status describes whether an entry is published in the catalog. The richer
// notion of per-user availability belongs to the (not yet implemented)
// licensing module.
type Status string

const (
	// StatusAvailable entries may be returned by the read API.
	StatusAvailable Status = "available"

	// StatusHidden entries are never revealed by the read API.
	StatusHidden Status = "hidden"
)

// Sentinel errors returned by the Service. HTTP handlers map them to stable
// status codes.
var (
	// ErrNotFound is returned when an entry, season or episode does not exist
	// or is not published. Hidden content is indistinguishable from missing
	// content, so its existence is never disclosed by the read API.
	ErrNotFound = errors.New("catalog: content not found")

	// ErrInvalidFilter is returned when a listing filter (content type, page
	// size, offset) is not valid.
	ErrInvalidFilter = errors.New("catalog: invalid filter")

	// ErrInvalidInput is returned when an administrative write is given an
	// invalid argument: a blank title, a bad duration, an out-of-range release
	// year, an over-long description or reference, and so on.
	ErrInvalidInput = errors.New("catalog: invalid input")
)

// Internal error used to translate a missing database row. It is wrapped,
// never returned to clients and never leaks through the public API.
var errRowNotFound = errors.New("catalog: row not found")

// Content is a catalog entry: either a movie or a series.
type Content struct {
	ID          string
	Type        ContentType
	Title       string
	Description string
	// Poster is a link or resource identifier for the poster image; it is
	// never a playback URL. It may be empty.
	Poster *string
	// ReleaseYear may be nil when unknown.
	ReleaseYear *int
	// DurationMS is the running length of a feature film in milliseconds. It
	// is nil when the duration is not known yet. A series never has a single
	// duration (it is watched episode by episode), so this is always nil for a
	// series; the duration of a single episode lives in Episode.
	DurationMS *int64
	// VideoSource is a *reference* to where the film's media lives (for
	// example an object-store key or an identifier a future playback service
	// resolves). It is deliberately NOT a playable URL and never carries a
	// token. It is nil when no source has been recorded yet.
	VideoSource *string
	Status      Status
	CreatedAt   time.Time
}

// PlayableDurationMS returns the content's running length in milliseconds and
// whether it is known. Only a feature film has a single duration; a series is
// watched episode by episode and therefore has none, so this reports false for
// a series (each episode carries its own duration). A nil or non-positive
// duration is treated as unknown, so a caller never bounds playback on an
// invented value.
func (c Content) PlayableDurationMS() (int64, bool) {
	if c.Type != ContentTypeMovie || c.DurationMS == nil || *c.DurationMS <= 0 {
		return 0, false
	}
	return *c.DurationMS, true
}

// Season is one season of a series.
type Season struct {
	ID          string
	ContentID   string
	Number      int
	Title       *string
	Description string
	CreatedAt   time.Time
}

// Episode is one episode of a season.
type Episode struct {
	ID          string
	SeasonID    string
	Number      int
	Title       string
	Description string
	// DurationSeconds may be nil when unknown.
	DurationSeconds *int
	// ReleaseDate may be nil when unknown.
	ReleaseDate *time.Time
	CreatedAt   time.Time
}

// EpisodeContext is an episode together with the id of the catalog entry it
// ultimately belongs to. It lets a caller verify that an episode was chosen for
// the right content without walking the seasons itself, keeping the catalog
// model (contents, seasons, episodes) the single source of truth.
type EpisodeContext struct {
	Episode Episode
	// ContentID is the id of the movie or series the episode's season belongs
	// to. Episodes only exist for a series.
	ContentID string
}

// ListFilter narrows and pages a catalog listing.
type ListFilter struct {
	// Type, when set, restricts the listing to one content type. An empty
	// value includes both movies and series.
	Type ContentType

	// Limit is the maximum number of entries to return.
	Limit int

	// Offset is the number of entries to skip, for pagination.
	Offset int
}

// AdminFilter narrows and pages an administrative listing, which — unlike the
// public one — includes hidden entries and may be restricted by status.
type AdminFilter struct {
	// Type, when set, restricts the listing to one content type.
	Type ContentType

	// Status, when set, restricts the listing to one publication status. An
	// empty value includes both available and hidden entries.
	Status Status

	// Limit is the maximum number of entries to return.
	Limit int

	// Offset is the number of entries to skip, for pagination.
	Offset int
}

// FilmParams describes a film to create or the editable fields of an existing
// one. It is used only by the administrative operations; the pointer fields
// distinguish "leave unchanged" (used by EditFilm) from a real value.
//
// Stage one of the catalog administration handles films (movies) only:
// series, seasons and episodes keep their existing model and are not edited
// here. A film's poster, duration, description, release year and video source
// are all editable.
type FilmParams struct {
	// Title is the film's title. Required and trimmed.
	Title string

	// Description is the film's synopsis. Optional.
	Description string

	// Poster is a link or resource identifier for the poster image. Optional.
	// Never a playback URL.
	Poster *string

	// ReleaseYear is the film's release year. Optional.
	ReleaseYear *int

	// DurationMS is the film's running length in milliseconds. Optional; when
	// set it must be positive. Recorded so a viewing session can bound a seek.
	DurationMS *int64

	// VideoSource references where the film's media lives. Optional and never
	// a playable URL. This is the integration foundation for a future media
	// delivery path, not the delivery path itself.
	VideoSource *string

	// LicenseTermsVersionID optionally binds already-prepared licence terms to
	// the film. The catalog does not create or interpret licence terms: it
	// records the binding so an administrator can see which terms a film is
	// meant to run under. Empty means "no binding". The id is validated by the
	// caller through the licensing module before it is stored.
	LicenseTermsVersionID *string
}

// FilmBinding is a film's administrative view: the content plus the licence
// terms it is bound to, when any. It is returned by the administrative read so
// an administrator can see the current binding.
type FilmBinding struct {
	Content Content
	// LicenseTermsVersionID is the bound terms version, or nil when the film
	// has no binding.
	LicenseTermsVersionID *string
}

// Page size bounds. DefaultPageSize is used when a caller does not specify a
// limit; MaxPageSize caps how much a single request can ask for.
const (
	DefaultPageSize = 20
	MaxPageSize     = 100
)

// Config holds the tunable catalog settings. Zero values fall back to the
// documented defaults in NewService.
type Config struct {
	// DefaultPageSize is the page size used when a request omits the limit.
	DefaultPageSize int

	// MaxPageSize is the largest page size a request may ask for.
	MaxPageSize int

	// Licensing, when set, is used to validate a film's licence-terms binding
	// through the licensing module's public interface. It is optional; without
	// it, a write that carries a binding is refused rather than stored
	// unverified. It is nil only in tests that do not exercise bindings.
	Licensing Licensing
}

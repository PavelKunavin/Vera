// Package media implements the Vera media module: the storage and delivery of
// the binary assets a catalog entry needs — its poster image and its video
// file.
//
// What this module owns: the media_assets table (metadata) and, through the
// platform blobstore port, the bytes themselves. It records where an asset's
// bytes live (an opaque storage key), its kind, its declared type, its size and
// which catalog entry it belongs to. It never stores the bytes in PostgreSQL:
// the database holds only small, structured metadata, so a multi-gigabyte film
// never bloats a row or a backup.
//
// What this module deliberately does not do: it does not decide who may watch a
// catalog entry (that is licensing and viewing), it does not issue playback
// tokens or URLs, it does not transcode, and it does not know about accounts or
// roles. Authorization for an upload (an administrator) and for a delivery (a
// session participant with a valid licence) is enforced by the HTTP adapter,
// which composes this module with identity, catalog and viewing. The media
// module itself trusts its caller, exactly as catalog trusts the caller of a
// read.
//
// Storage is behind the blobstore port, so the filesystem adapter used today can
// be replaced by an object-store adapter without changing this module.
package media

import (
	"errors"
	"time"
)

// Kind distinguishes the two kinds of media a catalog entry can have.
type Kind string

const (
	// KindPoster is a still image shown while browsing the catalog.
	KindPoster Kind = "poster"

	// KindVideo is the playable video of the content.
	KindVideo Kind = "video"
)

// Valid reports whether k is a known media kind.
func (k Kind) Valid() bool {
	return k == KindPoster || k == KindVideo
}

// Sentinel errors returned by the Service. HTTP handlers map them to stable
// status codes.
var (
	// ErrNotFound is returned when an asset does not exist.
	ErrNotFound = errors.New("media: asset not found")

	// ErrInvalidInput is returned when an upload or a lookup is given an
	// invalid argument: an unknown kind, an empty or over-long filename, a
	// declared type outside the allowed set for the kind, or a non-positive
	// size.
	ErrInvalidInput = errors.New("media: invalid input")

	// ErrUnsupportedType is returned when the declared content type (or the
	// sniffed type) is not allowed for the asset's kind. It is separate from
	// ErrInvalidInput so the HTTP adapter can return a precise response.
	ErrUnsupportedType = errors.New("media: unsupported content type")

	// ErrTooLarge is returned when an upload exceeds the configured maximum
	// size. The HTTP adapter normally catches this earlier with a bounded
	// body reader and returns 413; this is the service-level backstop.
	ErrTooLarge = errors.New("media: asset exceeds the maximum size")

	// ErrConflict is returned when an upload would create a second asset for a
	// content and kind that already has one, without the caller asking to
	// replace it. The caller must either replace or delete the existing asset.
	ErrConflict = errors.New("media: an asset already exists for this content and kind")

	// errRowNotFound is the module-internal "row not found" sentinel. It is
	// wrapped, never returned to callers and never leaks.
	errRowNotFound = errors.New("media: row not found")
)

// Asset is one stored media file together with the metadata needed to serve it.
// The bytes themselves are addressed by StorageKey and live in the blobstore;
// they are never loaded into this struct.
type Asset struct {
	// ID is the asset's stable identifier. A catalog film stores it as the
	// reference to its poster or its video.
	ID string

	// Kind is whether this is a poster or a video.
	Kind Kind

	// ContentID is the catalog entry this asset belongs to, when known. It is
	// an opaque reference: the media module does not read the catalog. It is
	// used to resolve the video of a content for delivery.
	ContentID *string

	// OriginalFilename is the name the uploader gave the file. It is stored for
	// display and never used as a path.
	OriginalFilename string

	// ContentType is the media type the asset is served with. It is validated
	// against an allowlist at upload time; it is never taken from an untrusted
	// header unchecked.
	ContentType string

	// SizeBytes is the stored size in bytes.
	SizeBytes int64

	// StorageKey is the opaque key the bytes are stored under in the
	// blobstore. It is never a filesystem path and is never disclosed to a
	// client.
	StorageKey string

	// CreatedBy is the account that uploaded the asset.
	CreatedBy string

	// CreatedAt is when the asset was recorded.
	CreatedAt time.Time
}

// UploadParams describes an asset to store. The bytes are supplied separately as
// a stream, so a large file is never held in memory.
type UploadParams struct {
	// Kind is the kind of asset being uploaded. Required.
	Kind Kind

	// ContentID optionally binds the asset to a catalog entry. The HTTP adapter
	// validates that the entry exists before calling the service.
	ContentID *string

	// OriginalFilename is the uploader-supplied file name. Required, bounded
	// and sanitised: only the base name is kept.
	OriginalFilename string

	// ContentType is the declared media type. It must be in the allowlist for
	// the kind.
	ContentType string

	// CreatedBy is the uploading account.
	CreatedBy string
}

// Config holds the tunable media settings. Zero values fall back to the
// documented defaults in NewService.
type Config struct {
	// MaxUploadBytes is the largest asset the service accepts. It is a
	// backstop; the HTTP adapter also bounds the request body so a huge upload
	// is refused before it reaches the service.
	MaxUploadBytes int64
}

// DefaultMaxUploadBytes is applied when Config.MaxUploadBytes is left at zero.
// It is generous for a poster and a modest film, and is meant to be raised
// through configuration for full-length media.
const DefaultMaxUploadBytes int64 = 2 * 1024 * 1024 * 1024 // 2 GiB

// maxFilenameLength bounds the stored original file name, so a pathological
// name cannot bloat a row.
const maxFilenameLength = 255

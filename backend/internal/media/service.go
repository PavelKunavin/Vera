package media

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PavelKunavin/Vera/backend/internal/platform/blobstore"
)

// Store is the blob port the media service writes to and reads from. It is
// satisfied by the platform blobstore, and is defined here (at the consumer) so
// the service depends on the behaviour it needs rather than a concrete adapter.
type Store interface {
	Put(ctx context.Context, key string, r io.Reader) (int64, error)
	Open(ctx context.Context, key string) (io.ReadSeekCloser, int64, error)
	Delete(ctx context.Context, key string) error
}

// Service implements the media use cases: storing an uploaded asset and reading
// it back. Its dependencies are injected explicitly and it holds no global
// state.
//
// The service does not decide who may upload or read: those are authorization
// decisions made by the HTTP adapter (an administrator for upload; a
// participant with a valid licence for video delivery). The service validates
// the *shape* of what it is asked to store (kind, declared type, size) and
// guarantees it never leaves a half-written blob under a real key: the bytes are
// streamed to the blobstore, which finalises atomically, and the metadata row is
// written only after the bytes are stored. If the metadata insert fails, the
// just-stored blob is removed, so a failed upload never strands bytes or a row.
type Service struct {
	store     *store
	blobs     Store
	logger    *slog.Logger
	maxUpload int64
}

// NewService builds the media service on top of the given pool and blob store.
// Zero Config fields fall back to the documented defaults.
func NewService(pool *pgxpool.Pool, blobs Store, cfg Config, logger *slog.Logger) *Service {
	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = DefaultMaxUploadBytes
	}
	return &Service{
		store:     newStore(pool),
		blobs:     blobs,
		logger:    logger,
		maxUpload: cfg.MaxUploadBytes,
	}
}

// MaxUploadBytes returns the configured maximum asset size. It is exposed so
// the HTTP adapter bounds the request body with exactly the value the service
// enforces, rather than a second, drifting constant.
func (s *Service) MaxUploadBytes() int64 { return s.maxUpload }

// Upload stores one asset: it streams the bytes to the blobstore under a fresh,
// generated key and then records the metadata. The declared content type is
// normalised and checked against the allowlist for the kind, and the file name
// is reduced to a safe base name; an unknown kind, an empty/sanitised-away name,
// an unsupported type or an over-size stream is refused before anything is
// stored.
//
// When replace is true, an existing asset for the same content and kind is
// removed (its metadata row and its blob) so the new asset takes its place; when
// it is false, an existing asset is a conflict. Replacement is only meaningful
// with a content binding.
//
// The returned asset carries only metadata; the bytes are not held in memory.
func (s *Service) Upload(ctx context.Context, p UploadParams, r io.Reader, replace bool) (Asset, error) {
	if !p.Kind.Valid() {
		return Asset{}, ErrInvalidInput
	}
	name := sanitizeFilename(p.OriginalFilename)
	if name == "" {
		return Asset{}, ErrInvalidInput
	}
	contentType := normalizeContentType(p.ContentType)
	if !typeAllowed(p.Kind, contentType) {
		return Asset{}, ErrUnsupportedType
	}
	if p.ContentID != nil {
		id := trimUUID(*p.ContentID)
		if id == "" {
			return Asset{}, ErrInvalidInput
		}
		p.ContentID = &id
	}
	if p.CreatedBy == "" {
		return Asset{}, ErrInvalidInput
	}

	// A non-replacing upload must not silently displace an existing asset of
	// the same kind. The check is also enforced by the unique index at insert
	// time; checking first simply lets the caller be told before any bytes are
	// written.
	if p.ContentID != nil && !replace {
		if _, err := s.store.getAssetByContent(ctx, *p.ContentID, p.Kind); err == nil {
			return Asset{}, ErrConflict
		} else if !isNotFound(err) {
			return Asset{}, err
		}
	}

	key, err := newStorageKey(p.Kind)
	if err != nil {
		return Asset{}, err
	}

	// Bounded reader: the blobstore streams to disk, and this caps the number
	// of bytes accepted so an over-size upload is truncated and refused rather
	// than silently stored. The limit is one byte over the maximum, so
	// exactly-at-limit succeeds and one-more fails.
	limited := &limitedReader{r: r, remaining: s.maxUpload + 1}

	written, err := s.blobs.Put(ctx, key, limited)
	if err != nil {
		if limited.exceeded {
			return Asset{}, ErrTooLarge
		}
		return Asset{}, fmt.Errorf("store media blob: %w", err)
	}
	if written == 0 {
		// An empty asset is not meaningful; refuse it and clean up the blob.
		_ = s.blobs.Delete(ctx, key)
		return Asset{}, ErrInvalidInput
	}
	if written > s.maxUpload {
		_ = s.blobs.Delete(ctx, key)
		return Asset{}, ErrTooLarge
	}

	newAsset := Asset{
		Kind:             p.Kind,
		ContentID:        p.ContentID,
		OriginalFilename: name,
		ContentType:      contentType,
		SizeBytes:        written,
		StorageKey:       key,
		CreatedBy:        p.CreatedBy,
	}

	// A content-bound replace is done atomically by the store (delete+insert in
	// one transaction), so the unique index can never reject it and the content
	// never briefly has no asset. An unbound upload (or a plain insert) uses the
	// simple insert.
	var (
		asset       Asset
		replacedKey string
		err2        error
	)
	if p.ContentID != nil && replace {
		asset, replacedKey, err2 = s.store.replaceAssetByContent(ctx, newAsset, *p.ContentID, p.Kind)
	} else {
		asset, err2 = s.store.insertAsset(ctx, newAsset)
	}
	if err2 != nil {
		// The bytes are stored but the metadata is not; remove the blob so a
		// failed upload leaves nothing behind.
		if derr := s.blobs.Delete(ctx, key); derr != nil {
			s.logger.ErrorContext(ctx, "media: remove orphan blob after failed metadata insert",
				"error", derr, "storage_key", key)
		}
		if err2 == errAlreadyExists {
			// Lost a race with a concurrent upload for the same content+kind.
			return Asset{}, ErrConflict
		}
		return Asset{}, err2
	}

	// Only after the new metadata is committed is the replaced blob removed, so
	// a failure never leaves the content without any asset. A stranded blob is
	// harmless (it is unreferenced) and is swept with the temp files on startup.
	if replacedKey != "" {
		if derr := s.blobs.Delete(ctx, replacedKey); derr != nil {
			s.logger.WarnContext(ctx, "media: remove replaced blob", "error", derr, "storage_key", replacedKey)
		}
	}

	return asset, nil
}

// Get returns an asset's metadata by id. A malformed or missing id is
// ErrNotFound.
func (s *Service) Get(ctx context.Context, id string) (Asset, error) {
	if !isUUID(trimUUID(id)) {
		return Asset{}, ErrNotFound
	}
	asset, err := s.store.getAsset(ctx, trimUUID(id))
	if err != nil {
		if isNotFound(err) {
			return Asset{}, ErrNotFound
		}
		return Asset{}, err
	}
	return asset, nil
}

// GetByContent resolves the asset of one kind for a catalog entry. A malformed
// or missing content id, or a content without such an asset, is ErrNotFound.
func (s *Service) GetByContent(ctx context.Context, contentID string, kind Kind) (Asset, error) {
	if !kind.Valid() || !isUUID(trimUUID(contentID)) {
		return Asset{}, ErrNotFound
	}
	asset, err := s.store.getAssetByContent(ctx, trimUUID(contentID), kind)
	if err != nil {
		if isNotFound(err) {
			return Asset{}, ErrNotFound
		}
		return Asset{}, err
	}
	return asset, nil
}

// ListByContent returns every asset of a catalog entry. A malformed id is
// ErrNotFound.
func (s *Service) ListByContent(ctx context.Context, contentID string) ([]Asset, error) {
	if !isUUID(trimUUID(contentID)) {
		return nil, ErrNotFound
	}
	assets, err := s.store.listAssetsByContent(ctx, trimUUID(contentID))
	if err != nil {
		return nil, err
	}
	if assets == nil {
		assets = []Asset{}
	}
	return assets, nil
}

// Open returns a range-seekable reader over an asset's bytes and its size. It is
// the read side of delivery: the HTTP adapter wraps the reader in
// http.ServeContent, so a Range request reads only the requested slice and never
// loads the whole film into memory. A missing asset or missing blob is
// ErrNotFound.
func (s *Service) Open(ctx context.Context, assetID string) (io.ReadSeekCloser, Asset, error) {
	asset, err := s.Get(ctx, assetID)
	if err != nil {
		return nil, Asset{}, err
	}
	r, _, err := s.blobs.Open(ctx, asset.StorageKey)
	if err != nil {
		if err == blobstore.ErrNotFound {
			return nil, Asset{}, ErrNotFound
		}
		return nil, Asset{}, fmt.Errorf("open media blob: %w", err)
	}
	return r, asset, nil
}

// Delete removes an asset's metadata and then its blob. A missing asset is
// ErrNotFound.
func (s *Service) Delete(ctx context.Context, id string) (Asset, error) {
	asset, err := s.Get(ctx, id)
	if err != nil {
		return Asset{}, err
	}
	removed, err := s.store.deleteAsset(ctx, asset.ID)
	if err != nil {
		if isNotFound(err) {
			return Asset{}, ErrNotFound
		}
		return Asset{}, err
	}
	if err := s.blobs.Delete(ctx, removed.StorageKey); err != nil {
		s.logger.WarnContext(ctx, "media: remove blob", "error", err, "storage_key", removed.StorageKey)
	}
	return removed, nil
}

// newStorageKey generates an opaque storage key for a new asset. The key is
// random (never derived from a file name or a request), so it cannot collide,
// cannot be guessed, and cannot carry a path. It is shaped exactly as the
// blobstore's ValidKey requires.
func newStorageKey(kind Kind) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("media: generate storage key: %w", err)
	}
	return string(kind) + "/" + hex.EncodeToString(raw[:]), nil
}

// limitedReader reads from r but reports an error once more than its remaining
// budget has been read, so a stream larger than the maximum is refused. It sets
// the exceeded flag so the caller can distinguish "too large" from an I/O
// failure.
type limitedReader struct {
	r         io.Reader
	remaining int64
	exceeded  bool
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		l.exceeded = true
		return 0, errTooLarge
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	if err == nil && l.remaining <= 0 {
		// Budget exhausted exactly; the next read will signal the overflow if
		// the source has more.
		return n, nil
	}
	return n, err
}

// errTooLarge is the internal signal from limitedReader. It is translated to
// ErrTooLarge by Upload.
var errTooLarge = fmt.Errorf("media: stream exceeds the maximum size")

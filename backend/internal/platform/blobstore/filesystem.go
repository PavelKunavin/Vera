package blobstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// FileStore is the filesystem adapter for Store. Blobs live under a single
// configured root directory, one regular file per key, with the key's
// '/'-separated segments mirroring a directory hierarchy. The root is fixed at
// construction; a key can never address a path outside it (see pathFor).
//
// Durability and atomicity: Put writes to a temporary file in the same
// directory as the destination (so the final rename is on one filesystem and is
// atomic), fsyncs it, then renames it into place. A crash or a cancelled request
// therefore never leaves a half-written blob under a real key; at worst it
// leaves an orphan temporary file, which CleanupTemp removes.
type FileStore struct {
	root string

	// tmpPrefix marks temporary files so they can be recognised and swept.
	tmpPrefix string
}

// NewFileStore creates a filesystem store rooted at root. The directory is
// created if it does not exist. It is an error for root to be empty. It is the
// caller's responsibility to pass a configured, application-owned directory,
// never a shared temp directory.
func NewFileStore(root string) (*FileStore, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("blobstore: storage root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("blobstore: resolve storage root: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("blobstore: create storage root: %w", err)
	}
	return &FileStore{root: abs, tmpPrefix: ".tmp-"}, nil
}

// Root returns the absolute root directory. It is exposed for diagnostics and
// tests; callers must not build paths from it themselves.
func (f *FileStore) Root() string { return f.root }

// pathFor maps a validated key to an absolute path inside the root. It refuses
// an invalid key and verifies the result stays within the root, so a key can
// never traverse out even if ValidKey were relaxed by mistake.
func (f *FileStore) pathFor(key string) (string, error) {
	if !ValidKey(key) {
		return "", ErrInvalidKey
	}
	full := filepath.Join(f.root, filepath.FromSlash(key))
	// Defence in depth: filepath.Join already cleans, but confirm the result
	// is still under the root before it is ever used.
	rel, err := filepath.Rel(f.root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrInvalidKey
	}
	return full, nil
}

// Put stores the bytes read from r under key. The blob becomes visible only
// after it is fully written and fsynced, via an atomic rename. A pre-existing
// key fails with ErrExists.
func (f *FileStore) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	dest, err := f.pathFor(key)
	if err != nil {
		return 0, err
	}
	if _, err := os.Stat(dest); err == nil {
		return 0, ErrExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("blobstore: stat destination: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return 0, fmt.Errorf("blobstore: create blob directory: %w", err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(dest), f.tmpPrefix+"*")
	if err != nil {
		return 0, fmt.Errorf("blobstore: create temp blob: %w", err)
	}
	tmpName := tmp.Name()

	// written tracks whether the rename succeeded; on any failure we remove
	// the temporary file so a partial upload never lingers.
	written := false
	defer func() {
		if !written {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()

	n, err := copyContext(ctx, tmp, r)
	if err != nil {
		return 0, fmt.Errorf("blobstore: write blob: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return 0, fmt.Errorf("blobstore: sync blob: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return 0, fmt.Errorf("blobstore: close blob: %w", err)
	}

	// Rename is atomic within one filesystem. A concurrent Put of the same key
	// wins or loses cleanly: the loser's rename still succeeds on POSIX (it
	// replaces), so to keep keys immutable we re-check and reject if a blob
	// appeared in the meantime.
	if _, err := os.Stat(dest); err == nil {
		return 0, ErrExists
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return 0, fmt.Errorf("blobstore: commit blob: %w", err)
	}
	written = true
	return n, nil
}

// Open returns a reader over the stored blob and its size. The returned reader
// is a file, so it supports Seek: HTTP range serving reads only the requested
// slice. A missing key is ErrNotFound.
func (f *FileStore) Open(ctx context.Context, key string) (io.ReadSeekCloser, int64, error) {
	path, err := f.pathFor(key)
	if err != nil {
		return nil, 0, err
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, ErrNotFound
		}
		return nil, 0, fmt.Errorf("blobstore: open blob: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, 0, fmt.Errorf("blobstore: stat blob: %w", err)
	}
	if info.IsDir() {
		_ = file.Close()
		return nil, 0, ErrNotFound
	}
	return file, info.Size(), nil
}

// Delete removes the blob under key. A missing key is not an error, so a
// repeated delete is idempotent.
func (f *FileStore) Delete(ctx context.Context, key string) error {
	path, err := f.pathFor(key)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("blobstore: delete blob: %w", err)
	}
	return nil
}

// CleanupTemp removes orphaned temporary files left by an interrupted Put. It
// walks the root and deletes any file whose name starts with the temporary
// prefix. It is safe to call at startup; it never touches committed blobs.
// It returns the number of files removed.
func (f *FileStore) CleanupTemp() (int, error) {
	removed := 0
	err := filepath.WalkDir(f.root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasPrefix(d.Name(), f.tmpPrefix) {
			if rerr := os.Remove(path); rerr == nil {
				removed++
			}
		}
		return nil
	})
	if err != nil {
		return removed, fmt.Errorf("blobstore: cleanup temp: %w", err)
	}
	return removed, nil
}

// copyContext copies src into dst like io.Copy but honours ctx cancellation on
// each chunk, so a cancelled upload stops promptly instead of writing the whole
// body. It never buffers the whole stream.
func copyContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 64*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			w, werr := dst.Write(buf[:n])
			total += int64(w)
			if werr != nil {
				return total, werr
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return total, nil
			}
			return total, rerr
		}
	}
}

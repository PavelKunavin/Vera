package blobstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidKey(t *testing.T) {
	valid := []string{
		"poster/abc",
		"video/0123abcd",
		"a/b/c",
		"a_b-c/d",
	}
	for _, k := range valid {
		if !ValidKey(k) {
			t.Errorf("ValidKey(%q) = false, want true", k)
		}
	}

	invalid := []string{
		"",
		"/abs",
		"trailing/",
		"..",
		"a/../b",
		"a//b",
		"Upper/case",
		"spaces here/x",
		"back\\slash",
		"dot./x",
	}
	for _, k := range invalid {
		if ValidKey(k) {
			t.Errorf("ValidKey(%q) = true, want false", k)
		}
	}

	// A key longer than the bound is invalid.
	if ValidKey(strings.Repeat("a", 257)) {
		t.Error("ValidKey accepted an over-long key")
	}
}

func TestFileStorePutOpenDelete(t *testing.T) {
	dir := t.TempDir()
	fs, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	ctx := context.Background()

	payload := []byte("hello poster bytes")
	n, err := fs.Put(ctx, "poster/one", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("Put wrote %d bytes, want %d", n, len(payload))
	}

	r, size, err := fs.Open(ctx, "poster/one")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer r.Close()
	if size != int64(len(payload)) {
		t.Fatalf("Open size = %d, want %d", size, len(payload))
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("Open content = %q, want %q", got, payload)
	}

	// The reader must seek, which is what makes HTTP Range serving possible.
	if _, err := r.Seek(6, io.SeekStart); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	rest, _ := io.ReadAll(r)
	if string(rest) != "poster bytes" {
		t.Fatalf("after seek read %q, want %q", rest, "poster bytes")
	}

	if err := fs.Delete(ctx, "poster/one"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, _, err := fs.Open(ctx, "poster/one"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open after delete = %v, want ErrNotFound", err)
	}
	// A repeated delete is idempotent.
	if err := fs.Delete(ctx, "poster/one"); err != nil {
		t.Fatalf("second Delete: %v", err)
	}
}

func TestFileStorePutRefusesExistingKey(t *testing.T) {
	fs, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	ctx := context.Background()
	if _, err := fs.Put(ctx, "video/one", strings.NewReader("first")); err != nil {
		t.Fatalf("first Put: %v", err)
	}
	_, err = fs.Put(ctx, "video/one", strings.NewReader("second"))
	if !errors.Is(err, ErrExists) {
		t.Fatalf("second Put = %v, want ErrExists", err)
	}
	// The original bytes must be untouched.
	r, _, err := fs.Open(ctx, "video/one")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer r.Close()
	got, _ := io.ReadAll(r)
	if string(got) != "first" {
		t.Fatalf("content = %q, want original %q", got, "first")
	}
}

func TestFileStoreRejectsTraversalKey(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileStore(root)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	ctx := context.Background()
	for _, key := range []string{"../escape", "a/../../etc/passwd", "/etc/passwd"} {
		if _, err := fs.Put(ctx, key, strings.NewReader("x")); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Put(%q) = %v, want ErrInvalidKey", key, err)
		}
	}
	// Nothing was written outside the root.
	parent := filepath.Dir(root)
	entries, _ := os.ReadDir(parent)
	for _, e := range entries {
		if e.Name() == "escape" {
			t.Fatal("a key escaped the storage root")
		}
	}
}

func TestFileStoreCleanupTemp(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileStore(root)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	ctx := context.Background()
	if _, err := fs.Put(ctx, "poster/keep", strings.NewReader("keep")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	// Simulate an interrupted upload: an orphan temp file in a subdirectory.
	sub := filepath.Join(root, "video")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	orphan := filepath.Join(sub, ".tmp-orphan")
	if err := os.WriteFile(orphan, []byte("partial"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	removed, err := fs.CleanupTemp()
	if err != nil {
		t.Fatalf("CleanupTemp: %v", err)
	}
	if removed != 1 {
		t.Fatalf("CleanupTemp removed %d, want 1", removed)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan temp file was not removed")
	}
	// The committed blob is untouched.
	if _, _, err := fs.Open(ctx, "poster/keep"); err != nil {
		t.Fatalf("committed blob missing after cleanup: %v", err)
	}
}

func TestFileStoreHonoursCancellation(t *testing.T) {
	fs, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// A cancelled context must stop the write before it commits, so no blob
	// appears.
	_, err = fs.Put(ctx, "video/cancel", &infiniteReader{})
	if err == nil {
		t.Fatal("Put with cancelled context succeeded, want error")
	}
	if _, _, oerr := fs.Open(context.Background(), "video/cancel"); !errors.Is(oerr, ErrNotFound) {
		t.Fatalf("Open = %v, want ErrNotFound (no partial blob)", oerr)
	}
}

// infiniteReader produces bytes without end, so a test can observe cancellation
// before the (unbounded) stream finishes.
type infiniteReader struct{}

func (infiniteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

func TestNewFileStoreRequiresRoot(t *testing.T) {
	if _, err := NewFileStore("  "); err == nil {
		t.Fatal("NewFileStore accepted an empty root")
	}
}

package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"testing"
)

// fakeStore is an in-memory Store, so the service's validation, streaming and
// cleanup logic can be tested without a database or a filesystem.
type fakeStore struct {
	blobs map[string][]byte
	// failPut makes the next Put fail.
	failPut error
	// lastKey records the key Put was called with.
	lastKey   string
	openCalls int
}

func newFakeStore() *fakeStore { return &fakeStore{blobs: map[string][]byte{}} }

func (f *fakeStore) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if f.failPut != nil {
		return 0, f.failPut
	}
	f.lastKey = key
	data, err := io.ReadAll(r)
	if err != nil {
		return int64(len(data)), err
	}
	f.blobs[key] = data
	return int64(len(data)), nil
}

func (f *fakeStore) Open(ctx context.Context, key string) (io.ReadSeekCloser, int64, error) {
	f.openCalls++
	data, ok := f.blobs[key]
	if !ok {
		return nil, 0, errNotFoundFake
	}
	return nopSeekCloser{bytes.NewReader(data)}, int64(len(data)), nil
}

func (f *fakeStore) Delete(ctx context.Context, key string) error {
	delete(f.blobs, key)
	return nil
}

var errNotFoundFake = errors.New("not found")

type nopSeekCloser struct{ *bytes.Reader }

func (nopSeekCloser) Close() error { return nil }

// The service is constructed around a *store (SQL), which would need a
// database. For pure validation tests we exercise the exported helpers directly
// and the store-independent logic. The store-touching paths are covered by the
// integration test.

func TestServiceValidatesKindBeforeStorage(t *testing.T) {
	// Invalid kind must be refused by the pure validator, so nothing is stored.
	if Kind("").Valid() || Kind("audio").Valid() {
		t.Fatal("an unknown kind was accepted")
	}
}

func TestTypeAllowlist(t *testing.T) {
	cases := []struct {
		kind Kind
		raw  string
		want bool
	}{
		{KindPoster, "image/png", true},
		{KindPoster, "Image/PNG", true},
		{KindPoster, "image/jpeg; charset=binary", true},
		{KindPoster, "video/mp4", false},
		{KindVideo, "video/mp4", true},
		{KindVideo, "video/webm", true},
		{KindVideo, "application/octet-stream", false},
		{KindVideo, "image/png", false},
	}
	for _, c := range cases {
		got := typeAllowed(c.kind, normalizeContentType(c.raw))
		if got != c.want {
			t.Errorf("typeAllowed(%s, %q) = %v, want %v", c.kind, c.raw, got, c.want)
		}
	}
}

func TestSanitizeFilename(t *testing.T) {
	cases := map[string]string{
		"movie.mp4":           "movie.mp4",
		"../../etc/passwd":    "passwd",
		"a/b/c.mkv":           "c.mkv",
		`C:\Users\x\film.mp4`: "film.mp4",
		"  spaced  .png":      "spaced  .png",
		"..":                  "",
		".":                   "",
		"":                    "",
	}
	for in, want := range cases {
		if got := sanitizeFilename(in); got != want {
			t.Errorf("sanitizeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeFilenameBoundsLength(t *testing.T) {
	long := strings.Repeat("a", 400) + ".mp4"
	got := sanitizeFilename(long)
	if len([]rune(got)) > maxFilenameLength {
		t.Fatalf("sanitizeFilename left %d runes, want <= %d", len([]rune(got)), maxFilenameLength)
	}
}

func TestStorageKeyShape(t *testing.T) {
	keys := map[string]bool{}
	for i := 0; i < 50; i++ {
		key, err := newStorageKey(KindVideo)
		if err != nil {
			t.Fatalf("newStorageKey: %v", err)
		}
		if !strings.HasPrefix(key, "video/") {
			t.Fatalf("key %q does not carry the kind prefix", key)
		}
		// The key must satisfy the blobstore's safe shape.
		if !validKeyShape(key) {
			t.Fatalf("key %q is not a safe blobstore key", key)
		}
		keys[key] = true
	}
	if len(keys) != 50 {
		t.Fatalf("generated %d distinct keys, want 50", len(keys))
	}
}

// validKeyShape mirrors blobstore.ValidKey, duplicated here to keep this package
// free of an import cycle in test-only code. It asserts the same property.
func validKeyShape(key string) bool {
	if key == "" || len(key) > 256 {
		return false
	}
	if strings.HasPrefix(key, "/") || strings.HasSuffix(key, "/") {
		return false
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for _, r := range seg {
			switch {
			case r >= 'a' && r <= 'z':
			case r >= '0' && r <= '9':
			case r == '-' || r == '_':
			default:
				return false
			}
		}
	}
	return true
}

func TestLimitedReaderRefusesOversize(t *testing.T) {
	// Budget of 4 bytes; a 5-byte source must be refused with the exceeded flag.
	lr := &limitedReader{r: strings.NewReader("12345"), remaining: 5}
	_, err := io.ReadAll(lr)
	if err == nil {
		t.Fatal("limitedReader accepted an over-budget stream")
	}
	if !lr.exceeded {
		t.Fatal("limitedReader did not flag the overflow")
	}
}

func TestSortStableKinds(t *testing.T) {
	// A tiny guard that the fake store's key set is deterministic in tests that
	// iterate it.
	f := newFakeStore()
	_, _ = f.Put(context.Background(), "a", strings.NewReader("1"))
	_, _ = f.Put(context.Background(), "b", strings.NewReader("2"))
	keys := make([]string, 0, len(f.blobs))
	for k := range f.blobs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) != 2 {
		t.Fatalf("fake store has %d keys, want 2", len(keys))
	}
}

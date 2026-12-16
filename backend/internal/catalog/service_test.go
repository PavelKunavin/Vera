package catalog

import (
	"context"
	"io"
	"log/slog"
	"testing"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newServiceForLogic builds a Service with no database. Only the pure
// validation helpers are exercised with it; any call that would touch the
// store is deliberately avoided.
func newServiceForLogic() *Service {
	return NewService(nil, Config{}, discardLogger())
}

func TestResolvePage(t *testing.T) {
	s := newServiceForLogic()

	cases := []struct {
		name       string
		limit      int
		offset     int
		wantLimit  int
		wantOffset int
		wantErr    bool
	}{
		{name: "default limit", limit: 0, offset: 0, wantLimit: DefaultPageSize},
		{name: "explicit limit", limit: 5, offset: 0, wantLimit: 5},
		{name: "max limit", limit: MaxPageSize, offset: 0, wantLimit: MaxPageSize},
		{name: "offset only", limit: 0, offset: 40, wantLimit: DefaultPageSize, wantOffset: 40},
		{name: "negative limit", limit: -1, offset: 0, wantErr: true},
		{name: "negative offset", limit: 0, offset: -1, wantErr: true},
		{name: "limit over max", limit: MaxPageSize + 1, offset: 0, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page, err := s.resolvePage(tc.limit, tc.offset)
			if tc.wantErr {
				if err != ErrInvalidFilter {
					t.Fatalf("error = %v, want ErrInvalidFilter", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if page.Limit != tc.wantLimit || page.Offset != tc.wantOffset {
				t.Errorf("page = %+v, want limit=%d offset=%d", page, tc.wantLimit, tc.wantOffset)
			}
		})
	}
}

func TestNewServiceClampsAndDefaults(t *testing.T) {
	// Zero config falls back to the documented defaults.
	s := NewService(nil, Config{}, discardLogger())
	if s.defaultPageSize != DefaultPageSize || s.maxPageSize != MaxPageSize {
		t.Errorf("defaults = (%d, %d), want (%d, %d)",
			s.defaultPageSize, s.maxPageSize, DefaultPageSize, MaxPageSize)
	}

	// A default larger than the maximum is clamped to the maximum.
	s = NewService(nil, Config{DefaultPageSize: 500, MaxPageSize: 50}, discardLogger())
	if s.defaultPageSize != 50 || s.maxPageSize != 50 {
		t.Errorf("clamped = (%d, %d), want (50, 50)", s.defaultPageSize, s.maxPageSize)
	}
}

func TestListContentsRejectsInvalidTypeBeforeStore(t *testing.T) {
	// With a nil pool, a valid type would panic by touching the store; an
	// invalid type must be rejected first.
	s := newServiceForLogic()
	if _, _, err := s.ListContents(context.Background(), ListFilter{Type: ContentType("documentary")}); err != ErrInvalidFilter {
		t.Fatalf("error = %v, want ErrInvalidFilter", err)
	}
}

func TestListContentsRejectsInvalidPageBeforeStore(t *testing.T) {
	s := newServiceForLogic()
	if _, _, err := s.ListContents(context.Background(), ListFilter{Limit: -1}); err != ErrInvalidFilter {
		t.Fatalf("error = %v, want ErrInvalidFilter", err)
	}
}

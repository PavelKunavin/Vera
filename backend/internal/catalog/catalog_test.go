package catalog

import (
	"testing"
)

func TestContentTypeValid(t *testing.T) {
	cases := []struct {
		typ  ContentType
		want bool
	}{
		{ContentTypeMovie, true},
		{ContentTypeSeries, true},
		{ContentType(""), false},
		{ContentType("documentary"), false},
		{ContentType("Movie"), false},
	}
	for _, tc := range cases {
		if got := tc.typ.Valid(); got != tc.want {
			t.Errorf("ContentType(%q).Valid() = %v, want %v", tc.typ, got, tc.want)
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
		{"11111111-1111-1111-1111-11111111111", false},   // too short
		{"11111111-1111-1111-1111-1111111111111", false}, // too long
		{"11111111111111111111111111111111", false},      // no dashes
		{"11111111-1111-1111-1111-11111111111g", false},  // invalid hex
		{"1111111-11111-1111-1111-111111111111", false},  // dash in wrong place
	}
	for _, tc := range cases {
		if got := isUUID(tc.in); got != tc.want {
			t.Errorf("isUUID(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestConfigDefaults(t *testing.T) {
	if DefaultPageSize != 20 {
		t.Errorf("DefaultPageSize = %d, want 20", DefaultPageSize)
	}
	if MaxPageSize != 100 {
		t.Errorf("MaxPageSize = %d, want 100", MaxPageSize)
	}
}

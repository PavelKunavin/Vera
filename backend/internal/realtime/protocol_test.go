package realtime

import (
	"testing"
)

func TestParseChannel(t *testing.T) {
	validRoom := "22222222-2222-2222-2222-222222222222"
	validSession := "33333333-3333-3333-3333-333333333333"

	valid := []struct {
		in   string
		kind ChannelKind
		id   string
	}{
		{"room:" + validRoom, ChannelRoom, validRoom},
		{"session:" + validSession, ChannelSession, validSession},
	}
	for _, tc := range valid {
		got, err := ParseChannel(tc.in)
		if err != nil {
			t.Errorf("ParseChannel(%q) error = %v, want nil", tc.in, err)
			continue
		}
		if got.Kind != tc.kind || got.ID != tc.id {
			t.Errorf("ParseChannel(%q) = %+v, want kind %q id %q", tc.in, got, tc.kind, tc.id)
		}
		if got.String() != tc.in {
			t.Errorf("String() = %q, want %q", got.String(), tc.in)
		}
	}

	invalid := []string{
		"",
		"room",
		":22222222-2222-2222-2222-222222222222",
		"room:",
		"room:not-a-uuid",
		"topic:22222222-2222-2222-2222-222222222222",
		"room:22222222-2222-2222-2222-222222222222:extra",
		"ROOM:22222222-2222-2222-2222-222222222222",
		"room:2222222222222222222222222222222222",
	}
	for _, in := range invalid {
		if _, err := ParseChannel(in); err != ErrInvalidChannel {
			t.Errorf("ParseChannel(%q) error = %v, want ErrInvalidChannel", in, err)
		}
	}
}

func TestIsUUID(t *testing.T) {
	valid := []string{
		"22222222-2222-2222-2222-222222222222",
		"ABCDEF01-2345-6789-abcd-ef0123456789",
	}
	for _, s := range valid {
		if !isUUID(s) {
			t.Errorf("isUUID(%q) = false, want true", s)
		}
	}
	invalid := []string{
		"", "not-a-uuid",
		"22222222-2222-2222-2222-22222222222",   // too short
		"22222222-2222-2222-2222-2222222222222", // too long
		"22222222x2222-2222-2222-222222222222",  // wrong separator
		"22222222-2222-2222-2222-22222222222g",  // non-hex
	}
	for _, s := range invalid {
		if isUUID(s) {
			t.Errorf("isUUID(%q) = true, want false", s)
		}
	}
}

func TestConfigNormalize(t *testing.T) {
	var zero Config
	got := zero.normalize()
	if got.WriteQueueSize != DefaultWriteQueueSize {
		t.Errorf("WriteQueueSize = %d, want %d", got.WriteQueueSize, DefaultWriteQueueSize)
	}
	if got.MaxInboundBytes != DefaultMaxInboundBytes {
		t.Errorf("MaxInboundBytes = %d, want %d", got.MaxInboundBytes, DefaultMaxInboundBytes)
	}
	if got.MaxSubscriptionsPerConnection != DefaultMaxSubscriptionsPerConn {
		t.Errorf("MaxSubscriptionsPerConnection = %d, want %d",
			got.MaxSubscriptionsPerConnection, DefaultMaxSubscriptionsPerConn)
	}
}

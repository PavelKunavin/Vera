package cinemaroom

import (
	"strings"
	"testing"
	"time"
)

func TestNewInviteCodeIsRandomAndHashed(t *testing.T) {
	code, codeHash, err := newInviteCode()
	if err != nil {
		t.Fatalf("newInviteCode: %v", err)
	}
	if code == "" {
		t.Fatal("invite code is empty")
	}
	if codeHash == "" {
		t.Fatal("invite code hash is empty")
	}
	if code == codeHash {
		t.Fatal("invite code equals its hash")
	}
	if hashInviteCode(code) != codeHash {
		t.Fatal("returned hash does not match hashInviteCode(code)")
	}
}

func TestNewInviteCodeIsUnique(t *testing.T) {
	const n = 1000
	seen := make(map[string]struct{}, n)
	for i := 0; i < n; i++ {
		code, _, err := newInviteCode()
		if err != nil {
			t.Fatalf("newInviteCode: %v", err)
		}
		if _, dup := seen[code]; dup {
			t.Fatalf("duplicate invite code generated: %q", code)
		}
		seen[code] = struct{}{}
	}
}

func TestInviteCodeHasEnoughEntropy(t *testing.T) {
	// 32 random bytes in base64url have no padding; require at least 32
	// characters so the code cannot be guessed or derived from an id.
	code, _, err := newInviteCode()
	if err != nil {
		t.Fatalf("newInviteCode: %v", err)
	}
	if len(code) < 32 {
		t.Errorf("invite code length = %d, want >= 32", len(code))
	}
}

func TestHashInviteCodeIsStable(t *testing.T) {
	if hashInviteCode("abc") != hashInviteCode("abc") {
		t.Fatal("hashInviteCode is not stable")
	}
	if hashInviteCode("abc") == hashInviteCode("abd") {
		t.Fatal("distinct codes hash to the same value")
	}
}

func TestValidateName(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "plain", input: "Cozy Cinema", want: "Cozy Cinema"},
		{name: "trimmed", input: "  Cozy Cinema  ", want: "Cozy Cinema"},
		{name: "empty", input: "", wantErr: true},
		{name: "only spaces", input: "   ", wantErr: true},
		{name: "max length", input: strings.Repeat("a", maxRoomNameLength), want: strings.Repeat("a", maxRoomNameLength)},
		{name: "too long", input: strings.Repeat("a", maxRoomNameLength+1), wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateName(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("name = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestConfigDefaults(t *testing.T) {
	if DefaultInviteTTL != 7*24*time.Hour {
		t.Errorf("DefaultInviteTTL = %v, want 7 days", DefaultInviteTTL)
	}
}

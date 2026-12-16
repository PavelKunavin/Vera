package identity

import (
	"strings"
	"testing"
)

func TestHashPasswordProducesVerifiableHash(t *testing.T) {
	const password = "correct horse battery staple"

	encoded, err := hashPassword(password)
	if err != nil {
		t.Fatalf("hashPassword: %v", err)
	}

	if !strings.HasPrefix(encoded, "$argon2id$") {
		t.Errorf("hash %q does not use the argon2id scheme", encoded)
	}
	if strings.Contains(encoded, password) {
		t.Error("encoded hash contains the plaintext password")
	}

	ok, err := verifyPassword(password, encoded)
	if err != nil {
		t.Fatalf("verifyPassword: %v", err)
	}
	if !ok {
		t.Error("verifyPassword rejected the correct password")
	}
}

func TestVerifyPasswordRejectsWrongPassword(t *testing.T) {
	encoded, err := hashPassword("right-password")
	if err != nil {
		t.Fatalf("hashPassword: %v", err)
	}

	ok, err := verifyPassword("wrong-password", encoded)
	if err != nil {
		t.Fatalf("verifyPassword: %v", err)
	}
	if ok {
		t.Error("verifyPassword accepted a wrong password")
	}
}

func TestHashPasswordUsesDistinctSalts(t *testing.T) {
	const password = "same-password"

	first, err := hashPassword(password)
	if err != nil {
		t.Fatalf("first hash: %v", err)
	}
	second, err := hashPassword(password)
	if err != nil {
		t.Fatalf("second hash: %v", err)
	}

	if first == second {
		t.Error("two hashes of the same password are identical; salt is not random")
	}

	// Both must still verify.
	for i, h := range []string{first, second} {
		ok, err := verifyPassword(password, h)
		if err != nil {
			t.Fatalf("verify hash %d: %v", i, err)
		}
		if !ok {
			t.Errorf("hash %d did not verify", i)
		}
	}
}

func TestVerifyPasswordRejectsMalformedHash(t *testing.T) {
	cases := []string{
		"",
		"not-a-hash",
		"$argon2id$v=19$m=32768,t=2,p=1$onlyfiveparts",
		"$argon2id$v=19$m=32768,t=2,p=1$c2FsdA$",
		"$bcrypt$v=19$m=32768,t=2,p=1$c2FsdA$aGFzaA",
	}

	for _, encoded := range cases {
		if _, err := verifyPassword("whatever", encoded); err == nil {
			t.Errorf("verifyPassword accepted malformed hash %q", encoded)
		}
	}
}

// validSaltB64 / validKeyB64 are well-formed raw-base64 fields that satisfy the
// length bounds, used to isolate the parameter being tested in the cases below.
const (
	validSaltB64 = "MDEyMzQ1Njc4OWFiY2RlZg"                      // 16 bytes
	validKeyB64  = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY" // 32 bytes
)

// knownGoodHash is an Argon2id hash of "correct horse battery staple" produced
// with the current m=32768,t=2,p=1 parameters. It must keep verifying.
const knownGoodHash = "$argon2id$v=19$m=32768,t=2,p=1$MDEyMzQ1Njc4OWFiY2RlZg$phVIyLhnrhao1KWAQKEZ8MS07VQoFL9oD8G+oyD6+x4"

// TestDecodeHashRejectsUnsafeParameters drives decodeHash with parameter fields
// that must never reach argon2.IDKey, because doing so could allocate an
// unbounded amount of memory or burn unbounded CPU.
func TestDecodeHashRejectsUnsafeParameters(t *testing.T) {
	cases := []struct {
		name   string
		params string
	}{
		{"memory too large", "m=262145,t=2,p=1"},
		{"memory way too large", "m=4294967295,t=2,p=1"},
		{"iterations too large", "m=32768,t=11,p=1"},
		{"iterations huge", "m=32768,t=4294967295,p=1"},
		{"parallelism too large", "m=32768,t=2,p=17"},
		{"parallelism way too large", "m=32768,t=2,p=255"},
		{"zero memory", "m=0,t=2,p=1"},
		{"zero iterations", "m=32768,t=0,p=1"},
		{"zero parallelism", "m=32768,t=2,p=0"},
		{"all zero", "m=0,t=0,p=0"},
		{"memory below minimum", "m=1,t=2,p=1"},
		{"memory too small for parallelism", "m=8,t=2,p=16"},
		{"missing field", "m=32768,t=2"},
		{"extra field", "m=32768,t=2,p=1,x=9"},
		{"extra trailing comma", "m=32768,t=2,p=1,"},
		{"non-numeric memory", "m=abc,t=2,p=1"},
		{"non-numeric iterations", "m=32768,t=x,p=1"},
		{"non-numeric parallelism", "m=32768,t=2,p=y"},
		{"signed memory", "m=+32768,t=2,p=1"},
		{"negative iterations", "m=32768,t=-2,p=1"},
		{"trailing garbage in memory", "m=32768x,t=2,p=1"},
		{"trailing garbage in iterations", "m=32768,t=2x,p=1"},
		{"wrong field order", "t=2,m=32768,p=1"},
		{"whitespace in field", "m=32768 ,t=2,p=1"},
	}

	for _, tc := range cases {
		encoded := "$argon2id$v=19$" + tc.params + "$" + validSaltB64 + "$" + validKeyB64
		if _, _, _, err := decodeHash(encoded); err == nil {
			t.Errorf("%s: decodeHash accepted unsafe params %q", tc.name, tc.params)
		}
	}
}

// TestDecodeHashRejectsInvalidVersion covers unknown and malformed versions.
func TestDecodeHashRejectsInvalidVersion(t *testing.T) {
	cases := []string{
		"v=16", // old Argon2 version
		"v=18", // other known Argon2 version
		"v=20", // future/unknown version
		"v=0",
		"v=-1",
		"v=19x",
		"v=abc",
		"v=",
		"19",
	}

	for _, version := range cases {
		encoded := "$argon2id$" + version + "$m=32768,t=2,p=1$" + validSaltB64 + "$" + validKeyB64
		if _, _, _, err := decodeHash(encoded); err == nil {
			t.Errorf("decodeHash accepted version %q", version)
		}
	}
}

// TestDecodeHashRejectsInvalidFieldLengths covers salt and hash lengths that are
// outside the accepted range, as well as non-base64 content.
func TestDecodeHashRejectsInvalidFieldLengths(t *testing.T) {
	cases := []struct {
		name string
		salt string
		key  string
	}{
		{"empty salt", "", validKeyB64},
		{"empty hash", validSaltB64, ""},
		{"salt too short", "AAAA", validKeyB64},                  // 3 bytes
		{"salt too long", strings.Repeat("A", 88), validKeyB64},  // 66 bytes
		{"hash too short", validSaltB64, "AAAA"},                 // 3 bytes
		{"hash too long", validSaltB64, strings.Repeat("A", 88)}, // 66 bytes
		{"salt not base64", "!!!!", validKeyB64},
		{"hash not base64", validSaltB64, "!!!!"},
	}

	for _, tc := range cases {
		encoded := "$argon2id$v=19$m=32768,t=2,p=1$" + tc.salt + "$" + tc.key
		if _, _, _, err := decodeHash(encoded); err == nil {
			t.Errorf("%s: decodeHash accepted the field", tc.name)
		}
	}
}

// TestDecodeHashAcceptsKnownGoodHash proves the hardened parser still accepts a
// hash produced by the current parameters.
func TestDecodeHashAcceptsKnownGoodHash(t *testing.T) {
	params, salt, key, err := decodeHash(knownGoodHash)
	if err != nil {
		t.Fatalf("decodeHash(known good hash): %v", err)
	}
	if params.memoryKiB != 32768 || params.iterations != 2 || params.parallelism != 1 {
		t.Errorf("decoded params = %+v, want m=32768 t=2 p=1", params)
	}
	if len(salt) != 16 {
		t.Errorf("salt length = %d, want 16", len(salt))
	}
	if len(key) != 32 {
		t.Errorf("key length = %d, want 32", len(key))
	}
}

// TestVerifyPasswordAcceptsKnownGoodHash proves a previously created correct
// hash continues to verify end to end after the parser hardening.
func TestVerifyPasswordAcceptsKnownGoodHash(t *testing.T) {
	ok, err := verifyPassword("correct horse battery staple", knownGoodHash)
	if err != nil {
		t.Fatalf("verifyPassword(known good hash): %v", err)
	}
	if !ok {
		t.Error("verifyPassword rejected a known good hash")
	}

	ok, err = verifyPassword("the wrong password", knownGoodHash)
	if err != nil {
		t.Fatalf("verifyPassword(wrong password): %v", err)
	}
	if ok {
		t.Error("verifyPassword accepted the wrong password against a known good hash")
	}
}

func TestNormalizeEmail(t *testing.T) {
	cases := map[string]string{
		"User@Example.COM":     "user@example.com",
		"  user@example.com  ": "user@example.com",
		"USER@EXAMPLE.COM":     "user@example.com",
	}
	for in, want := range cases {
		if got := normalizeEmail(in); got != want {
			t.Errorf("normalizeEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

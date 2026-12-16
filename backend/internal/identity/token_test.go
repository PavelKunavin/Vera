package identity

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func TestNewSessionTokenIsRandomAndHashed(t *testing.T) {
	seen := make(map[string]struct{})
	for i := 0; i < 100; i++ {
		token, hash, err := newSessionToken()
		if err != nil {
			t.Fatalf("newSessionToken: %v", err)
		}
		if token == "" || hash == "" {
			t.Fatal("empty token or hash")
		}
		if _, dup := seen[token]; dup {
			t.Fatal("newSessionToken returned a duplicate token")
		}
		seen[token] = struct{}{}

		// The stored hash must be the SHA-256 of the base64 token string.
		sum := sha256.Sum256([]byte(token))
		want := hex.EncodeToString(sum[:])
		if hash != want {
			t.Errorf("token hash mismatch: got %s want %s", hash, want)
		}
	}
}

func TestSessionTokenHasEnoughEntropy(t *testing.T) {
	token, _, err := newSessionToken()
	if err != nil {
		t.Fatalf("newSessionToken: %v", err)
	}

	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		t.Fatalf("token is not valid base64url: %v", err)
	}
	if len(raw) < 32 {
		t.Errorf("token carries %d bytes of entropy, want at least 32", len(raw))
	}
}

func TestHashTokenStringIsStable(t *testing.T) {
	const token = "some-token"
	if hashTokenString(token) != hashTokenString(token) {
		t.Error("hashTokenString is not deterministic")
	}
	if hashTokenString(token) == hashTokenString(token+"x") {
		t.Error("hashTokenString collided for different inputs")
	}
}

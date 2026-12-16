package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// sessionTokenBytes is the number of random bytes in a session token. 32
// bytes (256 bits) of entropy is well above the minimum required and makes
// guessing infeasible.
const sessionTokenBytes = 32

// newSessionToken returns a fresh cryptographically random token in URL-safe
// base64 form, together with the SHA-256 hex hash that is stored in the
// database. The raw token is returned to the client once and never persisted.
//
// The hash is taken over the base64 string, because that is exactly what the
// client sends back in the Authorization header, so verification can hash the
// header value directly.
func newSessionToken() (token string, tokenHash string, err error) {
	raw := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate session token: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, hashTokenString(token), nil
}

// hashTokenString returns the SHA-256 hex digest of a token string. SHA-256 is
// appropriate here because the token is random and high-entropy, so it needs
// no slow password-style KDF.
func hashTokenString(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

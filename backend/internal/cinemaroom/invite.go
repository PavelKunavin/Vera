package cinemaroom

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// inviteCodeBytes is the number of random bytes in an invite code. 32 bytes
// (256 bits) of entropy makes guessing infeasible; the code is generated with
// crypto/rand and is never derived from a predictable identifier.
const inviteCodeBytes = 32

// newInviteCode returns a fresh cryptographically random invite code in
// URL-safe base64 form, together with the SHA-256 hex hash that is stored in
// the database. The raw code is returned to the creator once and never
// persisted.
//
// The hash is taken over the base64 string, because that is exactly what the
// joiner sends back, so verification can hash the submitted code directly.
func newInviteCode() (code string, codeHash string, err error) {
	raw := make([]byte, inviteCodeBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate invite code: %w", err)
	}
	code = base64.RawURLEncoding.EncodeToString(raw)
	return code, hashInviteCode(code), nil
}

// hashInviteCode returns the SHA-256 hex digest of an invite code. SHA-256 is
// appropriate because the code is random and high-entropy, so it needs no
// slow password-style KDF.
func hashInviteCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

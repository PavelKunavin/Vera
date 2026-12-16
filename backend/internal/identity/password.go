package identity

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters.
//
// These are chosen for the target environment (Android/Termux on ARM64 with
// limited memory) rather than for a large server. They follow the task's
// starting point of roughly 32 MiB, two passes and parallelism 1: strong
// enough for a portfolio backend while keeping the memory footprint bounded.
//
// They are deliberately not the OWASP maximum (64 MiB, 3 passes). Raising
// them is a one-line change and should be revisited on the production host.
const (
	argonMemoryKiB   uint32 = 32 * 1024 // 32 MiB
	argonIterations  uint32 = 2
	argonParallelism uint8  = 1
	argonSaltLen     uint32 = 16
	argonKeyLen      uint32 = 32
)

// passwordHashPrefix identifies the encoding scheme of a stored hash, so the
// format can evolve without invalidating existing rows.
const passwordHashPrefix = "argon2id"

// Bounds applied to the parameters read from a stored hash before they are
// handed to argon2.IDKey(). A stored hash is untrusted input: a corrupted or
// tampered row must never be able to make verification allocate an unbounded
// amount of memory or burn an unbounded amount of CPU.
//
// The lower bounds are the smallest values that still satisfy the Argon2
// specification; the upper bounds are deliberately generous but finite. The
// values actually produced by hashPassword (m=32768, t=2, p=1) sit well inside
// these ranges.
const (
	minArgonMemoryKiB   uint32 = 8          // absolute minimum accepted by argon2
	maxArgonMemoryKiB   uint32 = 256 * 1024 // 256 MiB
	minArgonIterations  uint32 = 1
	maxArgonIterations  uint32 = 10
	minArgonParallelism uint8  = 1
	maxArgonParallelism uint8  = 16
	minArgonSaltLen     int    = 8
	maxArgonSaltLen     int    = 64
	minArgonKeyLen      int    = 16
	maxArgonKeyLen      int    = 64
	// argonMinMemoryPerLane is the memory argon2 requires per parallel lane
	// (2 * syncPoints, where syncPoints is 4). memory must be at least
	// parallelism * argonMinMemoryPerLane.
	argonMinMemoryPerLane uint32 = 8
)

// errInvalidHashFormat is returned when a stored hash cannot be parsed.
var errInvalidHashFormat = errors.New("identity: malformed password hash")

// hashPassword derives an Argon2id hash from password and a fresh random salt
// and returns it in the standard encoded form:
//
//	$argon2id$v=19$m=32768,t=2,p=1$<base64-salt>$<base64-hash>
//
// The salt and parameters are embedded so verification needs no external
// state.
func hashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}

	key := argon2.IDKey(
		[]byte(password),
		salt,
		argonIterations,
		argonMemoryKiB,
		argonParallelism,
		argonKeyLen,
	)

	encoded := fmt.Sprintf(
		"$%s$v=%d$m=%d,t=%d,p=%d$%s$%s",
		passwordHashPrefix,
		argon2.Version,
		argonMemoryKiB,
		argonIterations,
		argonParallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	)
	return encoded, nil
}

// verifyPassword reports whether password matches the encoded hash. The
// comparison is constant-time in the derived-key comparison step.
func verifyPassword(password, encoded string) (bool, error) {
	params, salt, want, err := decodeHash(encoded)
	if err != nil {
		return false, err
	}

	got := argon2.IDKey(
		[]byte(password),
		salt,
		params.iterations,
		params.memoryKiB,
		params.parallelism,
		uint32(len(want)),
	)

	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// argonParams is the subset of encoded hashing parameters needed to verify a
// password.
type argonParams struct {
	memoryKiB   uint32
	iterations  uint32
	parallelism uint8
}

// decodeHash parses an encoded Argon2id hash into its parameters, salt and
// derived key. Every field is validated strictly: the version must be known,
// the parameter syntax must match exactly, and the numeric parameters must lie
// within the bounds above. Anything unexpected yields errInvalidHashFormat and
// no derived key is computed.
func decodeHash(encoded string) (argonParams, []byte, []byte, error) {
	var zero argonParams

	parts := strings.Split(encoded, "$")
	// Leading empty segment, algorithm, version, params, salt, hash.
	if len(parts) != 6 || parts[0] != "" {
		return zero, nil, nil, errInvalidHashFormat
	}
	if parts[1] != passwordHashPrefix {
		return zero, nil, nil, errInvalidHashFormat
	}

	version, err := parseVersion(parts[2])
	if err != nil {
		return zero, nil, nil, errInvalidHashFormat
	}
	// Reject any Argon2 version other than the one this package implements.
	if version != argon2.Version {
		return zero, nil, nil, errInvalidHashFormat
	}

	params, err := parseParams(parts[3])
	if err != nil {
		return zero, nil, nil, errInvalidHashFormat
	}

	salt, err := decodeBase64Field(parts[4], minArgonSaltLen, maxArgonSaltLen)
	if err != nil {
		return zero, nil, nil, errInvalidHashFormat
	}
	key, err := decodeBase64Field(parts[5], minArgonKeyLen, maxArgonKeyLen)
	if err != nil {
		return zero, nil, nil, errInvalidHashFormat
	}

	return params, salt, key, nil
}

// parseVersion parses a "v=<decimal>" version field. It rejects any trailing
// or leading characters, signs and non-decimal digits.
func parseVersion(field string) (int, error) {
	const prefix = "v="
	if !strings.HasPrefix(field, prefix) {
		return 0, errInvalidHashFormat
	}
	n, err := parseDecimalUint32(field[len(prefix):])
	if err != nil {
		return 0, errInvalidHashFormat
	}
	return int(n), nil
}

// parseParams parses a "m=<decimal>,t=<decimal>,p=<decimal>" parameter field
// in exactly that order, with no extra or missing fields, and validates every
// value against the accepted bounds.
func parseParams(field string) (argonParams, error) {
	var zero argonParams

	fields := strings.Split(field, ",")
	if len(fields) != 3 {
		return zero, errInvalidHashFormat
	}

	memory, err := parseField(fields[0], "m=")
	if err != nil {
		return zero, errInvalidHashFormat
	}
	iterations, err := parseField(fields[1], "t=")
	if err != nil {
		return zero, errInvalidHashFormat
	}
	parallelism, err := parseField(fields[2], "p=")
	if err != nil {
		return zero, errInvalidHashFormat
	}

	if memory < minArgonMemoryKiB || memory > maxArgonMemoryKiB {
		return zero, errInvalidHashFormat
	}
	if iterations < minArgonIterations || iterations > maxArgonIterations {
		return zero, errInvalidHashFormat
	}
	// parallelism is parsed as uint32 and must fit in a uint8.
	if parallelism < uint32(minArgonParallelism) || parallelism > uint32(maxArgonParallelism) {
		return zero, errInvalidHashFormat
	}
	// argon2 requires memory >= parallelism * argonMinMemoryPerLane; checking
	// it here avoids relying on the clamping inside argon2.IDKey.
	if uint64(memory) < uint64(parallelism)*uint64(argonMinMemoryPerLane) {
		return zero, errInvalidHashFormat
	}

	return argonParams{
		memoryKiB:   memory,
		iterations:  iterations,
		parallelism: uint8(parallelism),
	}, nil
}

// parseField parses "<prefix><decimal>" and rejects any trailing characters,
// signs or empty digits.
func parseField(field, prefix string) (uint32, error) {
	if !strings.HasPrefix(field, prefix) {
		return 0, errInvalidHashFormat
	}
	return parseDecimalUint32(field[len(prefix):])
}

// parseDecimalUint32 parses an unsigned base-10 integer that consists only of
// ASCII digits, rejecting empty strings, signs, whitespace and overflow.
func parseDecimalUint32(s string) (uint32, error) {
	if s == "" {
		return 0, errInvalidHashFormat
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errInvalidHashFormat
		}
	}
	v, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return 0, errInvalidHashFormat
	}
	return uint32(v), nil
}

// decodeBase64Field decodes a raw (unpadded) standard-base64 field and enforces
// a sane length range, so a stored hash cannot carry an absurdly large blob.
func decodeBase64Field(field string, minLen, maxLen int) ([]byte, error) {
	if len(field) == 0 {
		return nil, errInvalidHashFormat
	}
	decoded, err := base64.RawStdEncoding.DecodeString(field)
	if err != nil {
		return nil, errInvalidHashFormat
	}
	if len(decoded) < minLen || len(decoded) > maxLen {
		return nil, errInvalidHashFormat
	}
	return decoded, nil
}

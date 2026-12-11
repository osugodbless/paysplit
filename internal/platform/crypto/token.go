package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
)

// TokenBytes is the entropy of a token from NewToken: 256 bits.
const TokenBytes = 32

// NewTokenBytes returns n bytes from the operating system's secure random
// source. crypto/rand never fails on supported platforms (Go 1.24+); if
// it ever cannot read, the program crashes rather than return weak bytes.
func NewTokenBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // documented to never return an error since Go 1.24
	return b
}

// NewToken returns a random URL-safe token with 256 bits of entropy, for
// email verification links, password resets and sessions. Send it to the
// user; store only HashToken(token).
func NewToken() string {
	return base64.RawURLEncoding.EncodeToString(NewTokenBytes(TokenBytes))
}

// HashToken returns the hex SHA-256 of token, for storage and lookup. A
// plain hash (no salt, no bcrypt) is enough because tokens are random and
// long: there is nothing to guess.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// EqualTokenHash compares two token hashes in constant time.
func EqualTokenHash(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

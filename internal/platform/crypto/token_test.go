package crypto

import (
	"encoding/base64"
	"regexp"
	"testing"
)

func TestNewToken(t *testing.T) {
	t.Parallel()
	urlSafe := regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	seen := map[string]bool{}
	for range 1000 {
		tok := NewToken()
		if !urlSafe.MatchString(tok) {
			t.Fatalf("token %q is not 43 URL-safe characters", tok)
		}
		raw, err := base64.RawURLEncoding.DecodeString(tok)
		if err != nil || len(raw) != TokenBytes {
			t.Fatalf("token decodes to %d bytes, %v; want %d", len(raw), err, TokenBytes)
		}
		if seen[tok] {
			t.Fatalf("duplicate token %q", tok)
		}
		seen[tok] = true
	}
}

func TestNewTokenBytesLength(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 12, 32, 64} {
		if got := len(NewTokenBytes(n)); got != n {
			t.Errorf("len(NewTokenBytes(%d)) = %d", n, got)
		}
	}
}

func TestHashTokenKnownVectors(t *testing.T) {
	t.Parallel()
	// Computed independently with Python hashlib and openssl dgst -sha256.
	tests := map[string]string{
		"":    "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"abc": "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
	}
	for in, want := range tests {
		if got := HashToken(in); got != want {
			t.Errorf("HashToken(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestEqualTokenHash(t *testing.T) {
	t.Parallel()
	a := HashToken("token-a")
	tests := []struct {
		x, y string
		want bool
	}{
		{a, a, true},
		{a, HashToken("token-b"), false},
		{a, a[:len(a)-1], false},
		{a, "", false},
		{"", "", true},
	}
	for _, tc := range tests {
		if got := EqualTokenHash(tc.x, tc.y); got != tc.want {
			t.Errorf("EqualTokenHash(%q, %q) = %v, want %v", tc.x, tc.y, got, tc.want)
		}
	}
}

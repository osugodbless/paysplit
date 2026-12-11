package crypto

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testCipher(t *testing.T) *Cipher {
	t.Helper()
	c, err := NewCipher(bytes.Repeat([]byte{7}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// GCM specification test cases 13, 14 and 16 (AES-256), confirmed with the
// Python cryptography library. The expected value is ciphertext || tag;
// Seal adds the version byte and nonce in front.
func TestSealKnownVectors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, key, nonce, plain, aad, want string
	}{
		{
			"case 13 empty plaintext",
			strings.Repeat("00", 32), strings.Repeat("00", 12), "", "",
			"530f8afbc74536b9a963b4f1c4cb738b",
		},
		{
			"case 14 one zero block",
			strings.Repeat("00", 32), strings.Repeat("00", 12), strings.Repeat("00", 16), "",
			"cea7403d4d606b6e074ec5d3baf39d18d0d1c8a799996bf0265b98b5d48ab919",
		},
		{
			"case 16 with associated data",
			"feffe9928665731c6d6a8f9467308308feffe9928665731c6d6a8f9467308308",
			"cafebabefacedbaddecaf888",
			"d9313225f88406e5a55909c5aff5269a86a7a9531534f7da2e4c303d8a318a721c3c0c95956809532fcf0e2449a6b525b16aedf5aa0de657ba637b39",
			"feedfacedeadbeeffeedfacedeadbeefabaddad2",
			"522dc1f099567d07f47f37a32a84427d643a8cdcbfe5c0c97598a2bd2555d1aa8cb08e48590dbb3da7b08b1056828838c5f61e6393ba7a0abcc9f66276fc6ece0f4e1768cddf8853bb2d551b",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, err := NewCipher(mustHex(t, tc.key))
			if err != nil {
				t.Fatal(err)
			}
			nonce, plain, aad := mustHex(t, tc.nonce), mustHex(t, tc.plain), mustHex(t, tc.aad)
			sealed := c.sealWithNonce(nonce, plain, aad)

			if sealed[0] != sealedVersion {
				t.Errorf("version byte = %d, want %d", sealed[0], sealedVersion)
			}
			if !bytes.Equal(sealed[1:13], nonce) {
				t.Error("nonce not stored after the version byte")
			}
			if got := hex.EncodeToString(sealed[13:]); got != tc.want {
				t.Errorf("ciphertext||tag = %s\nwant %s", got, tc.want)
			}
			opened, err := c.Open(sealed, aad)
			if err != nil || !bytes.Equal(opened, plain) {
				t.Errorf("Open() = %x, %v; want %x", opened, err, plain)
			}
		})
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	t.Parallel()
	c := testCipher(t)
	aad := []byte("users.bvn:018f0000-0000-7000-8000-000000000001")
	for _, plain := range [][]byte{nil, {}, []byte("22212345678"), bytes.Repeat([]byte("x"), 10_000)} {
		sealed := c.Seal(plain, aad)
		if len(plain) > 0 && bytes.Contains(sealed, plain) {
			t.Error("sealed value contains the plaintext")
		}
		got, err := c.Open(sealed, aad)
		if err != nil || !bytes.Equal(got, plain) {
			t.Errorf("round trip of %d bytes: %v", len(plain), err)
		}
	}
}

func TestSealUsesFreshNonce(t *testing.T) {
	t.Parallel()
	c := testCipher(t)
	a, b := c.Seal([]byte("22212345678"), nil), c.Seal([]byte("22212345678"), nil)
	if bytes.Equal(a, b) || bytes.Equal(a[1:13], b[1:13]) {
		t.Error("sealing the same value twice gave the same output or nonce")
	}
}

func TestOpenRejects(t *testing.T) {
	t.Parallel()
	c := testCipher(t)
	aad := []byte("users.nin:user-1")
	sealed := c.Seal([]byte("12345678901"), aad)

	other, err := NewCipher(bytes.Repeat([]byte{8}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Open(sealed, aad); !errors.Is(err, ErrDecrypt) {
		t.Errorf("wrong key: %v", err)
	}
	if _, err := c.Open(sealed, []byte("users.nin:user-2")); !errors.Is(err, ErrDecrypt) {
		t.Errorf("value moved to another row (aad): %v", err)
	}
	if _, err := c.Open(sealed, nil); !errors.Is(err, ErrDecrypt) {
		t.Errorf("missing aad: %v", err)
	}

	// Every single-byte change anywhere must be caught.
	for i := range sealed {
		tampered := bytes.Clone(sealed)
		tampered[i] ^= 0x01
		if _, err := c.Open(tampered, aad); !errors.Is(err, ErrDecrypt) {
			t.Errorf("byte %d flipped: %v", i, err)
		}
	}

	for _, n := range []int{0, 1, 13, 28, len(sealed) - 1} {
		if _, err := c.Open(sealed[:n], aad); !errors.Is(err, ErrDecrypt) {
			t.Errorf("truncated to %d bytes: %v", n, err)
		}
	}
	if _, err := c.Open(append(bytes.Clone(sealed), 0), aad); !errors.Is(err, ErrDecrypt) {
		t.Errorf("extra byte: %v", err)
	}
}

func TestNewCipherKeySize(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 16, 24, 31, 33, 64} {
		if _, err := NewCipher(make([]byte, n)); err == nil {
			t.Errorf("NewCipher(%d-byte key) = nil error; only AES-256 is allowed", n)
		}
	}
}

func TestKeyFromBase64(t *testing.T) {
	t.Parallel()
	key := bytes.Repeat([]byte{0xab}, KeySize)
	got, err := KeyFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("KeyFromBase64(valid) = %x, %v", got, err)
	}
	short := base64.StdEncoding.EncodeToString(key[:16])
	bad := "not base64 !! secret-material"
	for _, in := range []string{"", short, bad} {
		_, err := KeyFromBase64(in)
		if err == nil {
			t.Errorf("KeyFromBase64(%q) = nil error", in)
			continue
		}
		if in != "" && strings.Contains(err.Error(), in) {
			t.Errorf("error echoes the key: %v", err)
		}
	}
}

func TestCipherConcurrent(t *testing.T) {
	t.Parallel()
	c := testCipher(t)
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			plain := []byte(strconv.Itoa(i))
			got, err := c.Open(c.Seal(plain, nil), nil)
			if err != nil || !bytes.Equal(got, plain) {
				t.Errorf("goroutine %d: %v", i, err)
			}
		})
	}
	wg.Wait()
}

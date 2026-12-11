package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
)

// KeySize is the AES-256 key length in bytes.
const KeySize = 32

// sealedVersion is the first byte of every sealed value, so the format (or
// the key) can change later without guessing what old rows hold.
const sealedVersion byte = 1

// ErrDecrypt means a sealed value could not be opened: wrong key, wrong
// associated data, tampered, truncated or not produced by Seal. The causes
// are not told apart on purpose.
var ErrDecrypt = errors.New("cannot decrypt value")

// Cipher encrypts personal data (BVN, NIN, account details) for storage with
// AES-256-GCM. It is safe for concurrent use.
type Cipher struct {
	aead cipher.AEAD
}

// NewCipher returns a Cipher for a 32-byte key.
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("encryption key is %d bytes, want %d", len(key), KeySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("new aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("new gcm: %w", err)
	}
	return &Cipher{aead: aead}, nil
}

// KeyFromBase64 decodes a standard base64 key, as kept in an environment
// variable, and checks its length. Generate one with `openssl rand -base64 32`.
func KeyFromBase64(s string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, errors.New("encryption key is not valid base64") // never echo the key
	}
	if len(key) != KeySize {
		return nil, fmt.Errorf("encryption key is %d bytes, want %d", len(key), KeySize)
	}
	return key, nil
}

// Seal encrypts plaintext. The result is version (1 byte) || nonce (12) ||
// ciphertext and tag, with a fresh random nonce each call, so sealing the
// same value twice gives different output.
//
// aad (associated data) is authenticated but not stored: pass something that
// ties the value to its place, such as "users.bvn:" + userID, and Open needs
// the same aad. Then a ciphertext copied onto another row will not open.
func (c *Cipher) Seal(plaintext, aad []byte) []byte {
	return c.sealWithNonce(NewTokenBytes(c.aead.NonceSize()), plaintext, aad)
}

func (c *Cipher) sealWithNonce(nonce, plaintext, aad []byte) []byte {
	out := make([]byte, 0, 1+len(nonce)+len(plaintext)+c.aead.Overhead())
	out = append(out, sealedVersion)
	out = append(out, nonce...)
	return c.aead.Seal(out, nonce, plaintext, aad)
}

// Open decrypts a value from Seal, given the same aad.
func (c *Cipher) Open(sealed, aad []byte) ([]byte, error) {
	ns := c.aead.NonceSize()
	if len(sealed) < 1+ns+c.aead.Overhead() || sealed[0] != sealedVersion {
		return nil, ErrDecrypt
	}
	plain, err := c.aead.Open(nil, sealed[1:1+ns], sealed[1+ns:], aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plain, nil
}

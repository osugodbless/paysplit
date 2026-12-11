package crypto

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// fastHasher uses the lowest bcrypt cost so tests stay fast; cost-specific
// behavior is tested separately.
func fastHasher(t *testing.T) *PasswordHasher {
	t.Helper()
	h, err := NewPasswordHasher(bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestDefaultCostIs12(t *testing.T) {
	t.Parallel()
	if DefaultBcryptCost != 12 {
		t.Fatalf("DefaultBcryptCost = %d, want 12", DefaultBcryptCost)
	}
	h, err := NewPasswordHasher(DefaultBcryptCost)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := h.Hash("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"hash": []byte(hash), "dummy": h.dummy} {
		cost, err := bcrypt.Cost(b)
		if err != nil || cost != 12 {
			t.Errorf("%s cost = %d, %v; want 12", name, cost, err)
		}
	}
}

// The dummy hash must cost the same as real hashes, or unknown users answer
// faster than wrong passwords.
func TestDummyHashMatchesCost(t *testing.T) {
	t.Parallel()
	for _, cost := range []int{bcrypt.MinCost, 6} {
		h, err := NewPasswordHasher(cost)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := bcrypt.Cost(h.dummy); got != cost {
			t.Errorf("dummy cost = %d, want %d", got, cost)
		}
	}
}

func TestNewPasswordHasherRejectsBadCost(t *testing.T) {
	t.Parallel()
	for _, cost := range []int{0, bcrypt.MinCost - 1, bcrypt.MaxCost + 1, -12} {
		if _, err := NewPasswordHasher(cost); err == nil {
			t.Errorf("NewPasswordHasher(%d) = nil error", cost)
		}
	}
}

func TestHashAndVerify(t *testing.T) {
	t.Parallel()
	h := fastHasher(t)
	hash, err := h.Hash("s3cret-Pass")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(hash, "s3cret-Pass") {
		t.Fatal("hash contains the password")
	}
	tests := []struct {
		pw   string
		want bool
	}{
		{"s3cret-Pass", true},
		{"s3cret-pass", false},
		{"s3cret-Pass ", false},
		{"", false},
	}
	for _, tc := range tests {
		ok, err := h.Verify(hash, tc.pw)
		if err != nil || ok != tc.want {
			t.Errorf("Verify(%q) = %v, %v; want %v, nil", tc.pw, ok, err, tc.want)
		}
	}

	other, _ := h.Hash("s3cret-Pass")
	if other == hash {
		t.Error("two hashes of one password are equal; salt missing")
	}
}

func TestVerifyMalformedHash(t *testing.T) {
	t.Parallel()
	h := fastHasher(t)
	for _, bad := range []string{"", "not-a-hash", "$2a$04$short"} {
		ok, err := h.Verify(bad, "password")
		if ok || err == nil {
			t.Errorf("Verify(%q) = %v, %v; want false and an error", bad, ok, err)
		}
	}
}

func TestPasswordLengthEdge(t *testing.T) {
	t.Parallel()
	h := fastHasher(t)
	euro72 := strings.Repeat("€", 24) // 24 x 3 bytes = 72 bytes, 24 characters
	tests := []struct {
		name    string
		pw      string
		wantErr error
	}{
		{"empty", "", ErrPasswordEmpty},
		{"1 byte", "a", nil},
		{"71 bytes", strings.Repeat("a", 71), nil},
		{"72 bytes", strings.Repeat("a", 72), nil},
		{"73 bytes", strings.Repeat("a", 73), ErrPasswordTooLong},
		{"72 bytes of multibyte runes", euro72, nil},
		{"73 bytes, only 25 runes", euro72 + "a", ErrPasswordTooLong},
		{"1000 bytes", strings.Repeat("a", 1000), ErrPasswordTooLong},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hash, err := h.Hash(tc.pw)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Hash() error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil {
				if hash != "" {
					t.Error("Hash() returned a hash with an error")
				}
				return
			}
			if ok, err := h.Verify(hash, tc.pw); !ok || err != nil {
				t.Errorf("Verify(own hash) = %v, %v", ok, err)
			}
		})
	}
}

// bcrypt reads only 72 bytes. A longer password must never match the hash
// of its first 72 bytes.
func TestOverlongPasswordNeverMatchesTruncation(t *testing.T) {
	t.Parallel()
	h := fastHasher(t)
	first72 := strings.Repeat("k", 72)
	hash, err := h.Hash(first72)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := h.Verify(hash, first72+"anything")
	if ok || err != nil {
		t.Errorf("Verify(72 bytes + more) = %v, %v; want false, nil", ok, err)
	}
	// And the raw library would have matched: the guard is what stops it.
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(first72)) != nil {
		t.Fatal("sanity: hash should match its own password")
	}
}

func TestVerifyUnknownUserDoesNotPanic(t *testing.T) {
	t.Parallel()
	h := fastHasher(t)
	for _, pw := range []string{"", "x", strings.Repeat("y", 500)} {
		h.VerifyUnknownUser(pw)
	}
}

func TestPasswordHasherConcurrent(t *testing.T) {
	t.Parallel()
	h := fastHasher(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			hash, err := h.Hash("same password")
			if err != nil {
				t.Error(err)
				return
			}
			if ok, err := h.Verify(hash, "same password"); !ok || err != nil {
				t.Error("concurrent verify failed")
			}
			h.VerifyUnknownUser("x")
		})
	}
	wg.Wait()
}

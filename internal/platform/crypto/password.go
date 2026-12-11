package crypto

import (
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

// DefaultBcryptCost is the bcrypt cost for production password hashes.
const DefaultBcryptCost = 12

// MaxPasswordBytes is the most bcrypt reads. Longer input would be silently
// truncated, so two passwords sharing their first 72 bytes would match.
const MaxPasswordBytes = 72

var (
	// ErrPasswordEmpty means the password is empty.
	ErrPasswordEmpty = errors.New("password is empty")
	// ErrPasswordTooLong means the password is over MaxPasswordBytes bytes
	// of UTF-8 (not characters: "€" is 3 bytes).
	ErrPasswordTooLong = fmt.Errorf("password is longer than %d bytes", MaxPasswordBytes)
)

// PasswordHasher hashes and checks passwords with bcrypt.
type PasswordHasher struct {
	cost  int
	dummy []byte // a hash at the same cost, compared against for unknown users
}

// NewPasswordHasher returns a hasher at the given bcrypt cost (use
// DefaultBcryptCost in production). It computes one hash up front for
// VerifyUnknownUser, so it takes as long as one Hash call.
func NewPasswordHasher(cost int) (*PasswordHasher, error) {
	if cost < bcrypt.MinCost || cost > bcrypt.MaxCost {
		return nil, fmt.Errorf("bcrypt cost %d outside %d..%d", cost, bcrypt.MinCost, bcrypt.MaxCost)
	}
	dummy, err := bcrypt.GenerateFromPassword(NewTokenBytes(32), cost)
	if err != nil {
		return nil, fmt.Errorf("generate dummy hash: %w", err)
	}
	return &PasswordHasher{cost: cost, dummy: dummy}, nil
}

// Hash returns the bcrypt hash of password.
func (h *PasswordHasher) Hash(password string) (string, error) {
	if err := checkLength(password); err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), h.cost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hash), nil
}

// Verify reports whether password matches hash. A wrong password returns
// false and a nil error; an error means hash is not a usable bcrypt hash. A
// password that Hash would refuse never matches, and still costs a full
// comparison so its timing gives nothing away.
func (h *PasswordHasher) Verify(hash, password string) (bool, error) {
	if password == "" || len(password) > MaxPasswordBytes {
		h.VerifyUnknownUser(password)
		return false, nil
	}
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, bcrypt.ErrMismatchedHashAndPassword):
		return false, nil
	default:
		return false, fmt.Errorf("verify password: %w", err)
	}
}

// VerifyUnknownUser does the work of a failed Verify without a stored hash.
// Call it when no account matches the login, so the response takes as long
// as a wrong password and does not reveal which accounts exist.
func (h *PasswordHasher) VerifyUnknownUser(password string) {
	p := []byte(password)
	if len(p) > MaxPasswordBytes {
		p = p[:MaxPasswordBytes]
	}
	// The result is meaningless by design; only the time spent matters.
	_ = bcrypt.CompareHashAndPassword(h.dummy, p)
}

func checkLength(password string) error {
	switch {
	case password == "":
		return ErrPasswordEmpty
	case len(password) > MaxPasswordBytes:
		return ErrPasswordTooLong
	}
	return nil
}

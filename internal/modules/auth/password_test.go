package auth

import (
	"strings"
	"testing"
)

func TestPasswordProblem(t *testing.T) {
	t.Parallel()
	const email = "ada@example.com"
	tests := []struct {
		name, password, want string
	}{
		{"ok", "correct-horse-battery", ""},
		{"empty", "", "Password is required"},
		{"seven characters", "abcdefg", "Password must be at least 8 characters"},
		{"eight characters", "kq7#vz2!", ""},
		{"multibyte counts characters", "ñandú-ñu", ""},
		{"72 bytes", strings.Repeat("x", 71) + "y", ""},
		{"73 bytes", strings.Repeat("x", 72) + "y", "Password must be at most 72 bytes"},
		{"72 bytes of multibyte plus one", strings.Repeat("€", 24) + "a", "Password must be at most 72 bytes"},
		{"email", "Ada@Example.com", "Password must not be your email address"},
		{"email local part", "ADA", "Password must be at least 8 characters"},
		{"common", "password", "Password is too common"},
		{"common any case", "PassWord1", "Password is too common"},
		{"common with digits", "12345678", "Password is too common"},
	}
	for _, tt := range tests {
		if got := passwordProblem(tt.password, email); got != tt.want {
			t.Errorf("%s: passwordProblem(%q) = %q, want %q", tt.name, tt.password, got, tt.want)
		}
	}
	if got := passwordProblem("adalovelace", "adalovelace@example.com"); got != "Password must not be your email address" {
		t.Errorf("local part as password: %q", got)
	}
}

func TestCommonPasswordList(t *testing.T) {
	t.Parallel()
	if n := len(commonPasswords); n < 2000 {
		t.Fatalf("loaded %d common passwords, want the full list", n)
	}
	for p := range commonPasswords {
		if p != strings.ToLower(p) || len(p) < minPasswordChars || len(p) > 72 || strings.TrimSpace(p) != p {
			t.Errorf("entry %q breaks the list's format", p)
		}
	}
}

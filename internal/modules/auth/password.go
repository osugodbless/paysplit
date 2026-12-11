package auth

import (
	_ "embed"
	"strings"
	"unicode/utf8"

	"github.com/osugodbless/paysplit/internal/platform/crypto"
)

const minPasswordChars = 8

// common_passwords.txt holds the entries of SecLists'
// Passwords/Common-Credentials/10k-most-common.txt (MIT licence) that are
// 8 to 72 bytes long, lowercased.
//
//go:embed common_passwords.txt
var commonPasswordList string

var commonPasswords = func() map[string]struct{} {
	set := make(map[string]struct{})
	for line := range strings.SplitSeq(commonPasswordList, "\n") {
		if line != "" {
			set[line] = struct{}{}
		}
	}
	return set
}()

// passwordProblem returns why password can't be used, or "" if it can.
func passwordProblem(password, email string) string {
	lower := strings.ToLower(password)
	local, _, _ := strings.Cut(email, "@")
	switch {
	case password == "":
		return "Password is required"
	case utf8.RuneCountInString(password) < minPasswordChars:
		return "Password must be at least 8 characters"
	case len(password) > crypto.MaxPasswordBytes:
		return "Password must be at most 72 bytes"
	case lower == email || lower == local:
		return "Password must not be your email address"
	}
	if _, ok := commonPasswords[lower]; ok {
		return "Password is too common"
	}
	return ""
}

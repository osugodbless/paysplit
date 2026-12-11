// Package logx builds the application logger: JSON lines through log/slog,
// with secrets and personal data removed before anything is written.
//
// Redaction works on attribute keys, at any group depth:
//
//   - Every attribute inside a group with a secret name is redacted.
//   - Secret keys (passwords, tokens, API keys, signatures, cookies,
//     authorization headers, database URLs, BVN, NIN, OTP, PIN, CVV) are
//     replaced with "[REDACTED]".
//   - Account number keys keep only their last four digits ("******7890").
//
// It cannot see inside values it does not walk: a struct passed with
// slog.Any, a map, or text inside an error message. Log individual fields,
// and give types that hold sensitive data a LogValue method.
package logx

import (
	"io"
	"log/slog"
	"strings"
)

// Redacted replaces the value of a secret attribute.
const Redacted = "[REDACTED]"

// New returns a JSON logger that writes to w at the given level and
// redacts sensitive attributes.
func New(w io.Writer, level slog.Leveler) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: ReplaceAttr,
	}))
}

// secretKeys are matched exactly, after normalizeKey.
var secretKeys = map[string]bool{
	"authorization": true, "proxyauthorization": true,
	"cookie": true, "setcookie": true,
	"apikey": true, "xapikey": true,
	"signature": true, "xpaystacksignature": true,
	"dsn": true, "dburl": true, "databaseurl": true,
	"bvn": true, "nin": true,
	"otp": true, "pin": true, "cvv": true,
	"cardnumber": true, "pan": true,
}

// secretParts are matched anywhere in the normalized key, so
// "new_password", "refreshToken" and "paystack_secret_key" are caught.
var secretParts = []string{"password", "passwd", "secret", "token", "privatekey"}

// accountKeys are masked to their last four characters.
var accountKeys = map[string]bool{
	"accountnumber": true, "accountno": true, "acctno": true, "nuban": true,
	"bankaccount": true, "bankaccountnumber": true,
}

// ReplaceAttr is the slog.HandlerOptions.ReplaceAttr that New installs. It
// is exported so other handlers (a text handler in a CLI, a test handler)
// can redact the same way.
func ReplaceAttr(groups []string, a slog.Attr) slog.Attr {
	if a.Value.Kind() == slog.KindGroup {
		return a // slog calls ReplaceAttr again for each attribute inside
	}
	// Everything under a secret group is secret: {"password": {"hash": ...}}.
	for _, g := range groups {
		if isSecret(normalizeKey(g)) {
			return slog.String(a.Key, Redacted)
		}
	}
	key := normalizeKey(a.Key)
	switch {
	case isSecret(key):
		return slog.String(a.Key, Redacted)
	case accountKeys[key]:
		return slog.String(a.Key, maskAccount(a.Value.Resolve().String()))
	}
	return a
}

func isSecret(key string) bool {
	if secretKeys[key] {
		return true
	}
	for _, part := range secretParts {
		if strings.Contains(key, part) {
			return true
		}
	}
	return false
}

// normalizeKey lowercases k and drops everything but letters and digits, so
// "X-Paystack-Signature", "account_number" and "accountNumber" all match.
func normalizeKey(k string) string {
	var b strings.Builder
	b.Grow(len(k))
	for _, r := range strings.ToLower(k) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// maskAccount keeps the last four characters of v and stars out the rest.
// Values of four characters or fewer are fully masked, since showing them
// would show the whole number.
func maskAccount(v string) string {
	r := []rune(v)
	if len(r) <= 4 {
		return strings.Repeat("*", len(r))
	}
	return strings.Repeat("*", len(r)-4) + string(r[len(r)-4:])
}

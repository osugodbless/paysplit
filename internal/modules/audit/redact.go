package audit

import (
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/logx"
)

// secretWords redact a metadata value when any word of its key (keys are
// snake case, so the words are what lies between underscores) is one of
// them: "customer_bvn", "pin_code", "access_key".
var secretWords = map[string]bool{
	"bvn": true, "nin": true, "otp": true, "pin": true, "cvv": true, "pan": true,
	"password": true, "passwd": true, "secret": true, "token": true,
	"credential": true, "credentials": true, "key": true, "signature": true,
	"cookie": true, "authorization": true, "dsn": true,
}

// accountWords mask a metadata value to its last four characters when any
// word of its key is one of them: "recipient_account_number",
// "destination_account", "bank_acct_no".
var accountWords = map[string]bool{
	"account": true, "acct": true, "nuban": true, "accountnumber": true,
}

// amountWords mark keys whose numeric values are money, which the digit
// backstop leaves alone: a 10-digit kobo amount is not an account number.
var amountWords = map[string]bool{"amount": true, "kobo": true}

// redact returns a cleaned copy of metadata. In order, for each value:
//
//  1. Invalid UTF-8 and NUL become U+FFFD. PostgreSQL rejects both in
//     jsonb, and values are often user-entered text: one bad byte must not
//     stop the audited action. The value is then cut to
//     contracts.MaxAuditMetadataValueLen bytes on a character boundary.
//  2. A key with a secret word, or one the log rules call secret, gives
//     "[REDACTED]".
//  3. A key with an account word, or one the log rules mask, keeps the last
//     four characters.
//  4. Backstop: a value that is 10 or 11 digits on its own (NUBAN, BVN, NIN,
//     phone number) is masked under any key except an amount key.
//
// It never returns nil, so the column always holds a JSON object.
func redact(md map[string]string) map[string]string {
	out := make(map[string]string, len(md))
	for k, v := range md {
		v = strings.ReplaceAll(strings.ToValidUTF8(v, "\uFFFD"), "\x00", "\uFFFD")
		out[k] = redactValue(k, cut(v, contracts.MaxAuditMetadataValueLen))
	}
	return out
}

func redactValue(key, value string) string {
	words := strings.Split(key, "_")
	if hasAny(words, secretWords) {
		return logx.Redacted
	}
	if hasAny(words, accountWords) {
		return mask(value)
	}
	if logged := logx.ReplaceAttr(nil, slog.String(key, value)).Value.String(); logged != value {
		return logged
	}
	if looksLikeIdentityNumber(value) && !hasAny(words, amountWords) {
		return mask(strings.TrimSpace(value))
	}
	return value
}

func hasAny(words []string, set map[string]bool) bool {
	for _, w := range words {
		if set[w] {
			return true
		}
	}
	return false
}

// looksLikeIdentityNumber reports whether v, ignoring surrounding spaces,
// is 10 or 11 digits: the length of a NUBAN, a BVN, a NIN or a Nigerian
// phone number.
func looksLikeIdentityNumber(v string) bool {
	v = strings.TrimSpace(v)
	if len(v) != 10 && len(v) != 11 {
		return false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// cut shortens s to at most n bytes without splitting a UTF-8 character.
// s must be valid UTF-8.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// mask keeps the last four characters of v and stars out the rest; a value
// of four characters or fewer is fully masked.
func mask(v string) string {
	r := []rune(v)
	if len(r) <= 4 {
		return strings.Repeat("*", len(r))
	}
	return strings.Repeat("*", len(r)-4) + string(r[len(r)-4:])
}

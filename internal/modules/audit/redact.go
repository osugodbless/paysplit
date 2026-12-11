package audit

import (
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/logx"
)

// Redaction looks at the key with its underscores removed ("transactionpin"
// for both "transaction_pin" and "transactionpin"), so one-word spellings
// are caught too. Losing a harmless value to a false match is the accepted
// cost: an audit row can never be changed, so a leaked secret stays.

// secretStems redact a value when they appear anywhere in the key. They are
// long or rare enough not to turn up inside ordinary words.
var secretStems = []string{
	"password", "passwd", "passcode", "passphrase", "secret", "token",
	"credential", "privatekey", "apikey", "accesskey", "authkey",
	"bvn", "otp", "cvv", "cvc", "jwt", "bearer", "session", "signature",
	"cookie", "authorization", "dsn", "mfa",
	"cardno", "cardnumber", "securitycode", "verificationcode",
	"pwd", "onetime", "tfa", "twofa", "2fa",
}

// edgeStems are short, so they redact a value only when a word of the key
// (between underscores, trailing digits ignored) starts or ends with them:
// "transactionpin", "pincode", "pin2" and "keys", but not "shipping",
// "remaining" or "company".
var edgeStems = []string{"pin", "nin", "pan", "key", "card", "pass", "pw"}

// codeContexts redact a key that ends in "code" when it also names one of
// them: "auth_code", "sms_code", "reset_code", "confirmation_code". Other
// codes ("bank_code", "error_code") are kept.
var codeContexts = []string{
	"auth", "verif", "confirm", "reset", "recover", "sms", "login", "signin",
	"security", "access", "activat", "backup", "email", "phone", "otp", "mfa",
}

// accountStems mask a value to its last four characters when they appear
// anywhere in the key; accountEnds do when the key ends with them. Other
// keys that only mention an account ("account_id", "account_name") are
// left alone.
var (
	accountStems = []string{
		"accountnumber", "accountnum", "accountno", "acctnumber", "acctno",
		"accnumber", "accnum", "accno", "nuban", "iban",
	}
	accountEnds = []string{"account", "acct"}
)

// moneyWords mark keys whose plain-digit values are money, which the
// number backstop leaves alone: a 10-digit kobo amount is not an account
// number. A key word must be one of them or end in "amount" or "kobo"
// ("total_amount", "amountkobo"), so "feedback" and "subtotal_ref" are not
// money keys. maxAmountDigits caps the exemption: no kobo amount PaySplit
// handles has more than 12 digits (₦10,000,000,000.00), and a card number
// has 16.
var (
	moneyWords      = []string{"amount", "amounts", "kobo", "balance", "salary", "price", "total", "fee", "fees", "cost"}
	moneyWordEnds   = []string{"amount", "kobo"}
	maxAmountDigits = 12
)

// longNumberRX finds numbers of 10 or more digits, with single spaces or
// dashes between digits and an optional leading plus: a NUBAN, BVN, NIN,
// phone or card number ("0123456789", "222-333-44455", "+2348012345678",
// "4084 0840 8408 4081"), alone or inside text.
var longNumberRX = regexp.MustCompile(`\+?\d(?:[ -]?\d){9,}`)

// uuidRX finds UUIDs, whose last group can be twelve digits that are not an
// identity number.
var uuidRX = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// redact returns a cleaned copy of metadata. In order, for each value:
//
//  1. Invalid UTF-8 and NUL become U+FFFD. PostgreSQL rejects both in
//     jsonb, and values are often user-entered text: one bad byte must not
//     stop the audited action. The value is then cut to
//     contracts.MaxAuditMetadataValueLen bytes on a character boundary.
//  2. A key with a secret stem gives "[REDACTED]" (see secretStems and
//     edgeStems), as does a key the log rules call secret.
//  3. A number-shaped account key keeps the last four characters (see
//     accountStems), as does a key the log rules mask.
//  4. Backstop: every number of 10 or more digits (account, BVN, NIN,
//     phone, card), alone or inside text, keeps only its last four
//     characters, unless the whole value is a plain amount of at most 12
//     digits under a money key. Digits inside a UUID are kept.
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
	joined := strings.ReplaceAll(key, "_", "")
	if containsAny(joined, secretStems) || wordEdgeMatch(key, edgeStems) ||
		(strings.HasSuffix(joined, "code") && containsAny(joined, codeContexts)) {
		return logx.Redacted
	}
	if containsAny(joined, accountStems) || endsWithAny(joined, accountEnds) {
		return mask(strings.TrimSpace(value))
	}
	if logged := logx.ReplaceAttr(nil, slog.String(key, value)).Value.String(); logged != value {
		return logged
	}
	if isAmount(key, value) {
		return value
	}
	return maskLongNumbers(value)
}

// isAmount reports whether value is a plain-digit amount of at most
// maxAmountDigits under a money key.
func isAmount(key, value string) bool {
	if !plainDigits(value) || len(value) > maxAmountDigits {
		return false
	}
	for word := range strings.SplitSeq(key, "_") {
		word = strings.TrimRight(word, "0123456789")
		if slices.Contains(moneyWords, word) || endsWithAny(word, moneyWordEnds) {
			return true
		}
	}
	return false
}

// maskLongNumbers masks every long number in v (see longNumberRX) to its
// last four characters, except digits that are part of a UUID.
func maskLongNumbers(v string) string {
	matches := longNumberRX.FindAllStringIndex(v, -1)
	if matches == nil {
		return v
	}
	uuids := uuidRX.FindAllStringIndex(v, -1)
	var b strings.Builder
	last := 0
	for _, m := range matches {
		if within(m, uuids) {
			continue
		}
		b.WriteString(v[last:m[0]])
		b.WriteString(mask(v[m[0]:m[1]]))
		last = m[1]
	}
	b.WriteString(v[last:])
	return b.String()
}

// within reports whether span m lies inside one of spans.
func within(m []int, spans [][]int) bool {
	for _, s := range spans {
		if m[0] >= s[0] && m[1] <= s[1] {
			return true
		}
	}
	return false
}

func containsAny(s string, stems []string) bool {
	for _, stem := range stems {
		if strings.Contains(s, stem) {
			return true
		}
	}
	return false
}

func endsWithAny(s string, stems []string) bool {
	for _, stem := range stems {
		if strings.HasSuffix(s, stem) {
			return true
		}
	}
	return false
}

// wordEdgeMatch reports whether a word of key, without trailing digits,
// starts or ends with one of stems.
func wordEdgeMatch(key string, stems []string) bool {
	for word := range strings.SplitSeq(key, "_") {
		word = strings.TrimRight(word, "0123456789")

		for _, stem := range stems {
			if strings.HasPrefix(word, stem) || strings.HasSuffix(word, stem) {
				return true
			}
		}
	}
	return false
}

// plainDigits reports whether v is only digits, as an amount in kobo is.
func plainDigits(v string) bool {
	if v == "" {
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

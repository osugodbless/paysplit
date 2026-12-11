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

// Keys are matched with underscores removed, so "transaction_pin" and
// "transactionpin" both hit. Over-redacting is preferred: rows are immutable.

// secretStems redact when found anywhere in the key.
var secretStems = []string{
	"password", "passwd", "passcode", "passphrase", "secret", "token",
	"credential", "privatekey", "apikey", "accesskey", "authkey",
	"bvn", "otp", "cvv", "cvc", "jwt", "bearer", "session", "signature",
	"cookie", "authorization", "dsn", "mfa",
	"cardno", "cardnumber", "securitycode", "verificationcode",
	"pwd", "onetime", "tfa", "twofa", "2fa",
}

// edgeStems redact when a key word starts or ends with them, so
// "transactionpin" hits but "shipping" does not.
var edgeStems = []string{"pin", "nin", "pan", "key", "card", "pass", "pw"}

// codeContexts redact "...code" keys such as "sms_code", not "bank_code".
var codeContexts = []string{
	"auth", "verif", "confirm", "reset", "recover", "sms", "login", "signin",
	"security", "access", "activat", "backup", "email", "phone", "otp", "mfa",
}

// Account-number keys are masked; "account_id" and "account_name" are not.
var (
	accountStems = []string{
		"accountnumber", "accountnum", "accountno", "acctnumber", "acctno",
		"accnumber", "accnum", "accno", "nuban", "iban",
	}
	accountEnds = []string{"account", "acct"}
)

// Plain-digit amounts under a money word are not masked as long numbers.
// Amounts never exceed 12 digits; card numbers have 16.
var (
	moneyWords      = []string{"amount", "amounts", "kobo", "balance", "salary", "price", "total", "fee", "fees", "cost"}
	moneyWordEnds   = []string{"amount", "kobo"}
	maxAmountDigits = 12
)

// longNumberRX matches NUBAN, BVN, NIN, phone and card numbers, e.g.
// "222-333-44455" or "+2348012345678".
var longNumberRX = regexp.MustCompile(`\+?\d(?:[ -]?\d){9,}`)

// A UUID's last group can be all digits; it is not masked.
var uuidRX = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// redact makes values valid UTF-8 without NUL (jsonb rejects both), cuts
// them to the size limit, then redacts. It never returns nil.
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

// wordEdgeMatch ignores trailing digits ("pin2").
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

// cut shortens valid UTF-8 to n bytes without splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// mask keeps the last four characters; four or fewer are fully masked.
func mask(v string) string {
	r := []rune(v)
	if len(r) <= 4 {
		return strings.Repeat("*", len(r))
	}
	return strings.Repeat("*", len(r)-4) + string(r[len(r)-4:])
}

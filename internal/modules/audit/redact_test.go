package audit

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// A long value is cut, not rejected, and never mid-character.
func TestRedactCutsLongValues(t *testing.T) {
	t.Parallel()
	const n = contracts.MaxAuditMetadataValueLen
	for _, v := range []string{
		strings.Repeat("x", 3*n),
		strings.Repeat("x", n-1) + "\u1ecd\u0300\u1ecd\u0300", // multi-byte characters across the cut
		strings.Repeat("\u20ac", n),
		strings.Repeat("\xffa", n), // each lone bad byte grows to 3 bytes when repaired
	} {
		got := redact(map[string]string{"note": v})["note"]
		if len(got) > n || !utf8.ValidString(got) || len(got) < n-3 {
			t.Errorf("cut %d bytes to %d (valid %v)", len(v), len(got), utf8.ValidString(got))
		}
	}
	if got := redact(map[string]string{"note": "short"})["note"]; got != "short" {
		t.Errorf("short value changed to %q", got)
	}
}

func TestRedact(t *testing.T) {
	t.Parallel()
	const r = "[REDACTED]"
	tests := []struct{ key, value, want string }{
		// Secret words anywhere in the key, including the spellings the log
		// rules miss because they match whole keys only.
		{"password", "hunter2", r},
		{"new_password", "hunter2", r},
		{"bvn", "22222222222", r},
		{"customer_bvn", "22222222222", r},
		{"bvn_number", "22222222222", r},
		{"user_nin", "11111111111", r},
		{"nin_number", "11111111111", r},
		{"otp_code", "123456", r},
		{"pin_code", "1234", r},
		{"card_pan", "4084084084084081", r},
		{"credentials", "user:pass", r},
		{"access_key", "AKIA...", r},
		{"refresh_token", "eyJ...", r},
		{"paystack_secret_key", "sk_test_x", r},
		{"webhook_signature", "abc", r},
		// Account words mask to the last four characters.
		{"account_number", "0123456789", "******6789"},
		{"recipient_account_number", "0123456789", "******6789"},
		{"destination_account", "0123456789", "******6789"},
		{"bank_account_no", "0123456789", "******6789"},
		{"bank_acct_no", "0123456789", "******6789"},
		{"account", "0123456789", "******6789"},
		{"nuban", "0123456789", "******6789"},
		{"account", "12", "**"},
		// Backstop: a bare 10 or 11 digit value under any other key.
		{"note", "0123456789", "******6789"},
		{"phone", "08012345678", "*******5678"},
		{"value", " 22222222222 ", "*******2222"},
		// Kept: ordinary values, words that only contain a secret word,
		// amounts, and numbers of other lengths.
		{"name", "Rent", "Rent"},
		{"pinned", "true", "true"},
		{"company", "Acme", "Acme"},
		{"spinner", "x", "x"},
		{"amount_kobo", "5000000000", "5000000000"},
		{"amount", "50000000000", "50000000000"},
		{"count", "123456789", "123456789"},
		{"rule_id", "0193f0a2-7c1e-7b55-9d2a-000000000001", "0193f0a2-7c1e-7b55-9d2a-000000000001"},
		{"reference", "PS_0123456789", "PS_0123456789"},
		{"total", "123456789012", "123456789012"},
		// Cleaning happens before the rules.
		{"name", "a\x00b", "a�b"},
		{"note", "caf\xe9", "caf�"},
	}
	for _, tt := range tests {
		got := redact(map[string]string{tt.key: tt.value})[tt.key]
		if got != tt.want {
			t.Errorf("%s=%q: got %q, want %q", tt.key, tt.value, got, tt.want)
		}
	}
	if md := redact(nil); md == nil || len(md) != 0 {
		t.Errorf("redact(nil) = %v, want an empty map", md)
	}
}

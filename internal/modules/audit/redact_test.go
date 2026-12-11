package audit

import "testing"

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

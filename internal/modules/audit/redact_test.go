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
	type c struct{ key, value, want string }
	var tests []c

	// Secret keys, in snake case, one word, plural and numbered spellings.
	for _, key := range []string{
		"password", "new_password", "passcode", "pass_code", "passphrase", "passwd",
		"bvn", "customer_bvn", "customerbvn", "bvn_number", "bvnnumber", "bvns", "bvn2",
		"nin", "user_nin", "nin_number", "ninnumber", "nins",
		"otp", "otp_code", "otpcode", "otps", "totp", "mfa_code", "verification_code",
		"pin", "pin_code", "pincode", "pins", "pin1", "pin2", "transaction_pin", "transactionpin", "transactionpin2", "newpin", "backup_card1",
		"card", "card_no", "cardno", "card_number", "card_pan", "pan", "cvv", "cvv2", "cvc", "security_code",
		"credentials", "access_key", "accesskey", "authkey", "api_key", "keys", "idempotency_key",
		"refresh_token", "jwt", "bearer", "session_id", "sessionid", "paystack_secret_key", "webhook_signature",
		"pwd", "new_pwd", "user_pw", "pw", "old_pw2",
		"auth_code", "one_time_code", "onetimecode", "verify_code", "sms_code", "confirmation_code",
		"tfa_code", "twofa_code", "2fa_code", "reset_code", "recovery_code", "backup_code", "login_code",
		"email_code", "activation_code", "access_code",
	} {
		for _, v := range []string{"1234", "4084084084084081", "222-333-44455", "hunter2"} {
			tests = append(tests, c{key, v, r})
		}
	}
	// Account-number keys keep the last four characters.
	for _, key := range []string{
		"account", "account_number", "recipient_account_number", "destination_account",
		"recipientaccount", "bank_account_no", "bank_acct_no", "acct", "acc_number",
		"accno", "nuban", "iban",
	} {
		tests = append(tests, c{key, "0123456789", "******6789"})
	}
	tests = append(tests,
		c{"account", "12", "**"},
		c{"account_number", " 0123456789 ", "******6789"},

		// Keys that only mention an account keep their value.
		c{"account_id", "0193f0a2-7c1e-7b55-9d2a-3f4e5a6b7c8d", "0193f0a2-7c1e-7b55-9d2a-3f4e5a6b7c8d"},
		c{"account_name", "Ada Obi", "Ada Obi"},
		c{"account_status", "active", "active"},

		// Backstop: long numbers under any other key, in any common format.
		c{"note", "0123456789", "******6789"},
		c{"phone", "08012345678", "*******5678"},
		c{"phone", "+2348012345678", "**********5678"},
		c{"value", " 22222222222 ", " *******2222 "},
		c{"value", "222-333-44455", "*********4455"},
		c{"ref", "4084 0840 8408 4081", "***************4081"},
		c{"amount", "4084-0840-8408-4081", "***************4081"}, // not plain digits, so not money

		// Numbers inside text are masked; digits inside a UUID are not.
		c{"narration", "sent to 0123456789", "sent to ******6789"},
		c{"label", "Ada Obi (0123456789)", "Ada Obi (******6789)"},
		c{"label", "Rent 0123456789 GTB", "Rent ******6789 GTB"},
		c{"bank", "058/0123456789", "058/******6789"},
		c{"note", "0123456789.", "******6789."},
		c{"bank", "0123456789,9876543210", "******6789,******3210"},
		c{"note", "acct0123456789", "acct******6789"},
		c{"note", "call +2348012345678 now", "call **********5678 now"},
		c{"note", "rule 0193f0a2-7c1e-7b55-9d2a-000000000001 ran", "rule 0193f0a2-7c1e-7b55-9d2a-000000000001 ran"},
		c{"note", "on 2026-12-11 at 09:30, ₦5,000,000.00", "on 2026-12-11 at 09:30, ₦5,000,000.00"},

		// Codes that are not credentials are kept.
		c{"bank_code", "058", "058"},
		c{"error_code", "E123", "E123"},

		// Money words must be whole words, and amounts have at most 12 digits.
		c{"feedback", "0123456789", "******6789"},
		c{"feedback_phone", "08012345678", "*******5678"},
		c{"subtotal_ref", "22222222222", "*******2222"},
		c{"coffee", "0123456789", "******6789"},
		c{"amount", "4084084084084081", "************4081"},
		c{"amount", "1000000000000", "*********0000"},
		c{"total_amount", "999999999999", "999999999999"},

		// Money keys keep plain-digit amounts.
		c{"amount", "50000000000", "50000000000"},
		c{"amount_kobo", "5000000000", "5000000000"},
		c{"balance", "1500000000", "1500000000"},
		c{"salary", "1500000000", "1500000000"},
		c{"fee", "1500000000", "1500000000"},
		c{"total_kobo_due", "1500000000", "1500000000"},

		// Ordinary values, and words that only contain a short stem inside.
		c{"name", "Rent", "Rent"},
		c{"shipping", "express", "express"},
		c{"remaining", "3", "3"},
		c{"company", "Acme", "Acme"},
		c{"count", "123456789", "123456789"},
		c{"rule_id", "0193f0a2-7c1e-7b55-9d2a-000000000001", "0193f0a2-7c1e-7b55-9d2a-000000000001"},
		c{"reference", "PS_0123456789", "PS_******6789"},
		c{"reference", "PS_REF_42", "PS_REF_42"},
		c{"status", "pending", "pending"},

		// Cleaning happens before the rules.
		c{"name", "a\x00b", "a\uFFFDb"},
		c{"note", "caf\xe9", "caf\uFFFD"},
	)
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

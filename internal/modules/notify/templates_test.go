package notify

import (
	"errors"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestRender(t *testing.T) {
	t.Parallel()
	tests := []struct {
		typ         contracts.NotificationType
		data        map[string]string
		title, body string
	}{
		{contracts.NotifyWelcome, nil, "Welcome to PaySplit",
			"Your PaySplit account is ready. Verify your identity to get your salary account."},
		{contracts.NotifyVerificationResult, map[string]string{"result": "approved", "message": "Your identity is verified."},
			"Identity verification approved", "Your identity is verified."},
		{contracts.NotifySalaryReceived, map[string]string{"amount_kobo": "50000000"},
			"Salary received", "We received ₦500,000.00 in your salary account."},
		{contracts.NotifyDisbursementReceipt, map[string]string{"amount_kobo": "500050", "recipient": "Mum"},
			"Transfer sent", "₦5,000.50 was sent to Mum."},
		{contracts.NotifyTransferFailed, map[string]string{"amount_kobo": "2000000", "recipient": "Landlord", "reason": "the bank reversed it"},
			"Transfer failed", "₦20,000.00 to Landlord didn't go through: the bank reversed it. The money is back in your salary account."},
		{contracts.NotifyTransferRetrying, map[string]string{"amount_kobo": "2000000", "attempt": "2", "max_attempts": "3"},
			"Sending a transfer again",
			"A transfer of ₦20,000.00 didn't reach the bank, so we're sending it again (attempt 2 of 3). It can only be paid once."},
		{contracts.NotifySplitExecuted, map[string]string{"base_kobo": "10000000", "allocated_kobo": "5000000",
			"remainder_kobo": "5000000", "pending": "1"}, "Your salary was split",
			"₦50,000.00 of ₦100,000.00 went to your wallets and beneficiaries, and ₦50,000.00 stays in your salary account. Your beneficiary transfers are on their way."},
		{contracts.NotifySplitInsufficientFunds, map[string]string{"base_kobo": "10000000", "rules": "Holiday, Car"},
			"Some split rules were skipped",
			"There wasn't enough left of ₦100,000.00 for Holiday, Car, so nothing was paid to them. That money stays in your salary account."},
		{contracts.NotifySplitReminder, map[string]string{"date": "Friday 25 December"}, "Your salary split is coming up",
			"Your salary is expected on Friday 25 December. When it arrives, PaySplit will split it by your active rules, so check them today if anything has changed."},
		{contracts.NotifyMonthlySummary, map[string]string{"month": "November 2026", "received_kobo": "100", "allocated_kobo": "99"},
			"Your November 2026 summary", "In November 2026 you received ₦1.00 and split ₦0.99."},
		{contracts.NotifySecurityAlert, map[string]string{"message": "New sign-in from Lagos."},
			"Security alert", "New sign-in from Lagos."},
		{contracts.NotifyPasswordReset, map[string]string{"code": "042917", "minutes": "15"},
			"Your PaySplit password reset code",
			"Your code is 042917. It expires in 15 minutes. If you didn't ask to reset your password, ignore this email: your password is unchanged."},
		{contracts.NotifyEmailVerification, map[string]string{"code": "042917", "minutes": "15"},
			"Your PaySplit verification code",
			"Your code is 042917. It expires in 15 minutes. If you didn't create a PaySplit account, ignore this email."},
	}
	if len(tests) != len(templateText) {
		t.Fatalf("%d cases for %d templates: test every type", len(tests), len(templateText))
	}
	for _, tt := range tests {
		got, err := render(tt.typ, tt.data)
		if err != nil || got.title != tt.title || got.body != tt.body {
			t.Errorf("%s: got %q / %q, %v", tt.typ, got.title, got.body, err)
		}
	}
}

func TestRenderRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		typ  contracts.NotificationType
		data map[string]string
	}{
		{"unknown type", "birthday", nil},
		{"missing key", contracts.NotifySalaryReceived, nil},
		{"code without expiry", contracts.NotifyEmailVerification, map[string]string{"code": "042917"}},
		{"amount not a number", contracts.NotifySalaryReceived, map[string]string{"amount_kobo": "5k"}},
		{"negative amount", contracts.NotifySalaryReceived, map[string]string{"amount_kobo": "-1"}},
		{"amount in naira format", contracts.NotifySalaryReceived, map[string]string{"amount_kobo": "5,000.00"}},
		{"split without pending", contracts.NotifySplitExecuted, map[string]string{"base_kobo": "1", "allocated_kobo": "1", "remainder_kobo": "0"}},
	}
	for _, tt := range tests {
		if _, err := render(tt.typ, tt.data); !errors.Is(err, contracts.ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", tt.name, err)
		}
	}
}

func TestSplitExecutedWithoutTransfers(t *testing.T) {
	t.Parallel()
	got, err := render(contracts.NotifySplitExecuted, map[string]string{"base_kobo": "10000000", "allocated_kobo": "0",
		"remainder_kobo": "10000000", "pending": "0"})
	want := "₦0.00 of ₦100,000.00 went to your wallets and beneficiaries, and ₦100,000.00 stays in your salary account."
	if err != nil || got.body != want {
		t.Errorf("got %q, %v", got.body, err)
	}
}

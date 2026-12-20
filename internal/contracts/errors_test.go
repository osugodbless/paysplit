package contracts_test

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// domainErrors is the registry of every *contracts.Error sentinel. The guard
// test below fails if a sentinel is declared in the package but missing here,
// so each new error gets its kind and code checked.
var domainErrors = []struct {
	name    string
	err     *contracts.Error
	kind    error
	code    string
	message string
}{
	{"ErrUserNotFound", contracts.ErrUserNotFound, contracts.ErrNotFound, "user_not_found", "user not found"},
	{"ErrUserAlreadyExists", contracts.ErrUserAlreadyExists, contracts.ErrConflict, "email_already_in_use", "email already in use"},
	{"ErrInvalidCredentials", contracts.ErrInvalidCredentials, contracts.ErrUnauthenticated, "invalid_credentials", "invalid email or password"},
	{"ErrEmailNotVerified", contracts.ErrEmailNotVerified, contracts.ErrForbidden, "email_not_verified", "verify your email to continue"},
	{"ErrInvalidVerificationCode", contracts.ErrInvalidVerificationCode, contracts.ErrInvalidInput, "invalid_verification_code", "the code is wrong or has expired; request a new one"},
	{"ErrInvalidResetCode", contracts.ErrInvalidResetCode, contracts.ErrInvalidInput, "invalid_reset_code", "the code is wrong or has expired; request a new one"},
	{"ErrIdempotencyKeyRequired", contracts.ErrIdempotencyKeyRequired, contracts.ErrInvalidInput, "idempotency_key_required", "send an Idempotency-Key header: 1 to 255 visible ASCII characters, unique per operation"},
	{"ErrIdempotencyKeyReused", contracts.ErrIdempotencyKeyReused, contracts.ErrBusinessRule, "idempotency_key_reused", "this Idempotency-Key was already used for a different request"},
	{"ErrIdempotencyInProgress", contracts.ErrIdempotencyInProgress, contracts.ErrConflict, "idempotency_in_progress", "a request with this Idempotency-Key is still running; retry shortly"},
	{"ErrInsufficientFunds", contracts.ErrInsufficientFunds, contracts.ErrBusinessRule, "insufficient_funds", "the balance is too low for this"},
	{"ErrJournalConflict", contracts.ErrJournalConflict, contracts.ErrConflict, "journal_reference_conflict", "this reference was already posted with different entries"},
	{"ErrJournalAlreadyReversed", contracts.ErrJournalAlreadyReversed, contracts.ErrConflict, "journal_already_reversed", "this transaction was already reversed"},
	{"ErrLedgerAccountNotFound", contracts.ErrLedgerAccountNotFound, contracts.ErrNotFound, "ledger_account_not_found", "ledger account not found"},
	{"ErrJournalNotFound", contracts.ErrJournalNotFound, contracts.ErrNotFound, "journal_not_found", "journal not found"},
	{"ErrWalletNotFound", contracts.ErrWalletNotFound, contracts.ErrNotFound, "wallet_not_found", "wallet not found"},
	{"ErrWalletNameTaken", contracts.ErrWalletNameTaken, contracts.ErrConflict, "wallet_name_taken", "you already have a wallet with this name"},
	{"ErrWalletNotEmpty", contracts.ErrWalletNotEmpty, contracts.ErrBusinessRule, "wallet_not_empty", "move the balance out of this wallet before deleting it"},
	{"ErrWalletInUse", contracts.ErrWalletInUse, contracts.ErrBusinessRule, "wallet_in_use", "this wallet has an active split rule or a pending transfer"},
	{"ErrWalletLimitReached", contracts.ErrWalletLimitReached, contracts.ErrBusinessRule, "wallet_limit_reached", "you have reached the limit of 20 wallets"},
	{"ErrBeneficiaryNotFound", contracts.ErrBeneficiaryNotFound, contracts.ErrNotFound, "beneficiary_not_found", "beneficiary not found"},
	{"ErrBeneficiaryExists", contracts.ErrBeneficiaryExists, contracts.ErrConflict, "beneficiary_exists", "you already saved a beneficiary with this bank account"},
	{"ErrBeneficiaryInUse", contracts.ErrBeneficiaryInUse, contracts.ErrBusinessRule, "beneficiary_in_use", "this beneficiary has an active split rule or a pending transfer"},
	{"ErrBeneficiaryLimitReached", contracts.ErrBeneficiaryLimitReached, contracts.ErrBusinessRule, "beneficiary_limit_reached", "you have reached the limit of 100 beneficiaries"},
	{"ErrUnsupportedCountry", contracts.ErrUnsupportedCountry, contracts.ErrBusinessRule, "unsupported_country", "identity verification isn't available for your country yet"},
	{"ErrIdentityNotFound", contracts.ErrIdentityNotFound, contracts.ErrBusinessRule, "identity_not_found", "we couldn't find a record for that number; check it and try again"},
	{"ErrVerificationUnavailable", contracts.ErrVerificationUnavailable, contracts.ErrBusinessRule, "verification_unavailable", "identity verification isn't available right now; try again later"},
	{"ErrInvalidSignature", contracts.ErrInvalidSignature, contracts.ErrUnauthenticated, "invalid_signature", "the webhook signature did not verify"},
	{"ErrIdentityInUse", contracts.ErrIdentityInUse, contracts.ErrConflict, "identity_in_use", "this BVN or NIN is already verified on another account"},
	{"ErrKYCAttemptsExceeded", contracts.ErrKYCAttemptsExceeded, contracts.ErrBusinessRule, "kyc_attempts_exceeded", "too many identity checks; try again in 24 hours"},
	{"ErrProfileIncomplete", contracts.ErrProfileIncomplete, contracts.ErrBusinessRule, "profile_incomplete", "set your country and phone number on your profile first"},
	{"ErrKYCRequired", contracts.ErrKYCRequired, contracts.ErrForbidden, "kyc_required", "verify your identity before doing this; see GET /v1/kyc/status for the next step"},
	{"ErrKYCTransitionNotAllowed", contracts.ErrKYCTransitionNotAllowed, contracts.ErrConflict, "kyc_transition_not_allowed", "your verification can't move to that status from where it is"},
	{"ErrAccountNotResolved", contracts.ErrAccountNotResolved, contracts.ErrBusinessRule, "account_not_resolved", "we couldn't verify this account number with the bank; check the number and bank"},
	{"ErrPaymentNotFound", contracts.ErrPaymentNotFound, contracts.ErrNotFound, "payment_not_found", "the payment provider has no payment with this reference"},
	{"ErrRuleNotFound", contracts.ErrRuleNotFound, contracts.ErrNotFound, "rule_not_found", "split rule not found"},
	{"ErrRuleExists", contracts.ErrRuleExists, contracts.ErrConflict, "rule_exists", "this destination already has a split rule; change that rule instead"},
	{"ErrRulePercentOver", contracts.ErrRulePercentOver, contracts.ErrBusinessRule, "rule_percentages_over_100", "your percentage rules would add up to more than 100%"},
	{"ErrRuleStatusConflict", contracts.ErrRuleStatusConflict, contracts.ErrConflict, "rule_status_conflict", "this rule can't do that from its current status: activate a draft, pause an active rule, resume a paused one"},
	{"ErrRuleDestinationGone", contracts.ErrRuleDestinationGone, contracts.ErrBusinessRule, "rule_destination_deleted", "this rule's wallet or beneficiary was deleted; delete the rule and make a new one"},
	{"ErrNoActiveRules", contracts.ErrNoActiveRules, contracts.ErrBusinessRule, "no_active_rules", "activate a split rule before splitting your salary"},
	{"ErrSalaryIncomeNotFound", contracts.ErrSalaryIncomeNotFound, contracts.ErrNotFound, "salary_income_not_found", "salary payment not found"},
	{"ErrIncomeAlreadySplit", contracts.ErrIncomeAlreadySplit, contracts.ErrConflict, "income_already_split", "this salary payment was already split"},
	{"ErrNothingToSplit", contracts.ErrNothingToSplit, contracts.ErrBusinessRule, "nothing_to_split", "no salary payment is waiting to be split"},
	{"ErrSplitRunNotFound", contracts.ErrSplitRunNotFound, contracts.ErrNotFound, "split_run_not_found", "split not found"},
	{"ErrTransactionNotFound", contracts.ErrTransactionNotFound, contracts.ErrNotFound, "transaction_not_found", "transaction not found"},
	{"ErrReceiptUnavailable", contracts.ErrReceiptUnavailable, contracts.ErrBusinessRule, "receipt_unavailable",
		"a receipt is available only for a successful transaction"},
	{"ErrNotificationMandatory", contracts.ErrNotificationMandatory, contracts.ErrBusinessRule, "notification_mandatory",
		"this notification is mandatory and can't be turned off"},
	{"ErrStatementTooLarge", contracts.ErrStatementTooLarge, contracts.ErrBusinessRule, "statement_too_large",
		"this period has more than 5,000 transactions; choose a shorter period"},
	{"ErrTransferRejected", contracts.ErrTransferRejected, contracts.ErrBusinessRule, "transfer_rejected", "the payment provider refused this transfer"},
	{"ErrTransferNotFound", contracts.ErrTransferNotFound, contracts.ErrNotFound, "transfer_not_found", "the payment provider has no transfer with this reference"},
	{"ErrTooManyRules", contracts.ErrTooManyRules, contracts.ErrBusinessRule, "too_many_rules", "you have reached the limit of 50 split rules"},
	{"ErrPayinNotFound", contracts.ErrPayinNotFound, contracts.ErrNotFound, "payin_not_found", "pay-in not found"},
	{"ErrPayinKYCRequired", contracts.ErrPayinKYCRequired, contracts.ErrBusinessRule, "payin_kyc_required", "this user hasn't passed identity verification"},
	{"ErrPayinNoSalaryAccount", contracts.ErrPayinNoSalaryAccount, contracts.ErrBusinessRule, "payin_no_salary_account", "this user has no active salary account"},
	{"ErrAdminRequired", contracts.ErrAdminRequired, contracts.ErrForbidden, "admin_required", "this needs an admin account"},
	{"ErrReconciliationRunning", contracts.ErrReconciliationRunning, contracts.ErrConflict, "reconciliation_running", "a reconciliation is already running"},
	{"ErrProviderUnavailable", contracts.ErrProviderUnavailable, contracts.ErrUnavailable, "provider_unavailable",
		"the payment provider isn't available right now; try again later"},
	{"ErrRecipientRefused", contracts.ErrRecipientRefused, contracts.ErrBusinessRule, "recipient_refused",
		"the payment provider won't send transfers to this account right now; try again later or use another account"},
	{"ErrCustomerRequired", contracts.ErrCustomerRequired, contracts.ErrForbidden, "customer_required", "this needs a customer account"},
	{"ErrPasswordAttemptsLocked", contracts.ErrPasswordAttemptsLocked, contracts.ErrRateLimited, "too_many_password_attempts",
		"too many wrong passwords; try again in 15 minutes"},
	{"ErrAccountNotEmpty", contracts.ErrAccountNotEmpty, contracts.ErrBusinessRule, "account_not_empty",
		"your account still holds money or payments in progress, so it can't be closed yet"},
	{"ErrAccountAlreadyClosed", contracts.ErrAccountAlreadyClosed, contracts.ErrConflict, "account_already_closed", "this account is already closed"},
	{"ErrAccountNotClosed", contracts.ErrAccountNotClosed, contracts.ErrConflict, "account_not_closed", "this account isn't closed"},
	{"ErrAccountClosed", contracts.ErrAccountClosed, contracts.ErrForbidden, "account_closed", "this account is closed"},
	{"ErrTooManyRequests", contracts.ErrTooManyRequests, contracts.ErrRateLimited, "too_many_requests", "too many requests; try again after the Retry-After delay"},
	{"ErrTokenNotFound", contracts.ErrTokenNotFound, contracts.ErrNotFound, "token_not_found", "token not found"},
	{"ErrInvalidSession", contracts.ErrInvalidSession, contracts.ErrUnauthenticated, "invalid_session", "the session is invalid or has expired; log in again"},
	{"ErrNotificationNotFound", contracts.ErrNotificationNotFound, contracts.ErrNotFound, "notification_not_found", "notification not found"},
	{"ErrSessionNotFound", contracts.ErrSessionNotFound, contracts.ErrNotFound, "session_not_found", "session not found"},
	{"ErrLiveTokenExists", contracts.ErrLiveTokenExists, contracts.ErrConflict, "live_token_exists", "a live token already exists"},
}

// kindTable pins every kind in KindOf order, with the code and message that
// reach API clients. Reordering, renaming or rewording a kind is a contract
// change and must fail here.
var kindTable = []struct {
	name    string
	kind    error
	code    string
	message string
}{
	{"ErrUnauthenticated", contracts.ErrUnauthenticated, "unauthenticated", "unauthenticated"},
	{"ErrForbidden", contracts.ErrForbidden, "forbidden", "forbidden"},
	{"ErrRateLimited", contracts.ErrRateLimited, "rate_limited", "rate limited"},
	{"ErrInvalidInput", contracts.ErrInvalidInput, "invalid_input", "invalid input"},
	{"ErrNotFound", contracts.ErrNotFound, "not_found", "not found"},
	{"ErrConflict", contracts.ErrConflict, "conflict", "conflict"},
	{"ErrBusinessRule", contracts.ErrBusinessRule, "business_rule_violated", "business rule violated"},
	{"ErrUnavailable", contracts.ErrUnavailable, "unavailable", "unavailable"},
}

func TestKinds(t *testing.T) {
	t.Parallel()
	for _, tc := range kindTable {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ce, ok := errors.AsType[*contracts.Error](tc.kind)
			if !ok {
				t.Fatalf("%s is %T, want *contracts.Error", tc.name, tc.kind)
			}
			if got := ce.Code(); got != tc.code {
				t.Errorf("Code() = %q, want %q", got, tc.code)
			}
			if got := ce.Error(); got != tc.message {
				t.Errorf("Error() = %q, want %q", got, tc.message)
			}
			if got := ce.Kind(); got != tc.kind {
				t.Errorf("Kind() = %v, want itself", got)
			}
			if got := errors.Unwrap(tc.kind); got != nil {
				t.Errorf("Unwrap() = %v, want nil", got)
			}
		})
	}
}

func TestDomainErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range domainErrors {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.err.Kind(); got != tc.kind {
				t.Errorf("Kind() = %v, want %v", got, tc.kind)
			}
			if got := tc.err.Code(); got != tc.code {
				t.Errorf("Code() = %q, want %q", got, tc.code)
			}
			// The message reaches API clients; changing it is a contract change.
			if got := tc.err.Error(); got != tc.message {
				t.Errorf("Error() = %q, want %q", got, tc.message)
			}
			if !errors.Is(tc.err, tc.kind) {
				t.Errorf("errors.Is(%s, its kind) = false", tc.name)
			}
			for _, other := range contracts.Kinds() {
				if other != tc.kind && errors.Is(tc.err, other) {
					t.Errorf("%s also matches kind %v", tc.name, other)
				}
			}
		})
	}
}

func TestDomainErrorsWrappedKeepIdentityAndKind(t *testing.T) {
	t.Parallel()
	for _, tc := range domainErrors {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			wrapped := fmt.Errorf("store: op: %w", fmt.Errorf("service: %w", tc.err))
			if !errors.Is(wrapped, tc.err) {
				t.Error("wrapped error lost the sentinel identity")
			}
			if !errors.Is(wrapped, tc.kind) {
				t.Error("wrapped error lost the kind")
			}
			got, ok := errors.AsType[*contracts.Error](wrapped)
			if !ok || got != tc.err {
				t.Errorf("errors.AsType = %v, %v; want the sentinel", got, ok)
			}
		})
	}
}

func TestDomainErrorsAreDistinct(t *testing.T) {
	t.Parallel()
	for i, a := range domainErrors {
		for j, b := range domainErrors {
			if i != j && errors.Is(a.err, b.err) {
				t.Errorf("errors.Is(%s, %s) = true, want false", a.name, b.name)
			}
		}
	}
}

var codeRX = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

func TestDomainErrorCodesAreUniqueSnakeCase(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for _, k := range kindTable {
		seen[k.code] = k.name
	}
	for _, tc := range domainErrors {
		code := tc.err.Code()
		if !codeRX.MatchString(code) {
			t.Errorf("%s: code %q is not snake_case", tc.name, code)
		}
		if prev, dup := seen[code]; dup {
			t.Errorf("%s and %s share code %q", prev, tc.name, code)
		}
		seen[code] = tc.name
	}
}

func TestDomainErrorsHaveKnownKind(t *testing.T) {
	t.Parallel()
	kinds := contracts.Kinds()
	for _, tc := range domainErrors {
		if !slices.Contains(kinds, tc.err.Kind()) {
			t.Errorf("%s: kind %v is not one of contracts.Kinds()", tc.name, tc.err.Kind())
		}
	}
}

func TestKindsAreDistinctAndStable(t *testing.T) {
	t.Parallel()
	want := make([]error, len(kindTable))
	for i, k := range kindTable {
		want[i] = k.kind
	}
	kinds := contracts.Kinds()
	if !slices.Equal(kinds, want) {
		t.Fatalf("Kinds() = %v, want %v (order is KindOf precedence)", kinds, want)
	}
	for i, a := range kinds {
		for j, b := range kinds {
			if i != j && errors.Is(a, b) {
				t.Errorf("kind %v matches kind %v", a, b)
			}
		}
	}

	// Changing the returned slice must not change the package's list.
	kinds[0] = errors.New("tampered")
	if !slices.Equal(contracts.Kinds(), want) {
		t.Error("Kinds() exposed the internal list")
	}
}

func TestKindOf(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want error
	}{
		{"nil", nil, nil},
		{"plain error is internal", errors.New("boom"), nil},
		{"wrapped plain error is internal", fmt.Errorf("op: %w", errors.New("boom")), nil},
		{"kind itself", contracts.ErrForbidden, contracts.ErrForbidden},
		{"wrapped kind", fmt.Errorf("op: %w", contracts.ErrRateLimited), contracts.ErrRateLimited},
		{"domain error", contracts.ErrUserNotFound, contracts.ErrNotFound},
		{"wrapped domain error", fmt.Errorf("a: %w", fmt.Errorf("b: %w", contracts.ErrUserAlreadyExists)), contracts.ErrConflict},
		{"ad hoc domain error", contracts.NewError(contracts.ErrBusinessRule, "split_over_100", "split over 100%"), contracts.ErrBusinessRule},
		{"joined with internal error", errors.Join(errors.New("boom"), contracts.ErrInvalidCredentials), contracts.ErrUnauthenticated},
		{"joined kinds: first in Kinds order wins", errors.Join(contracts.ErrConflict, contracts.ErrInvalidInput), contracts.ErrInvalidInput},
		{"joined kinds: access control beats input", errors.Join(contracts.ErrInvalidInput, contracts.ErrForbidden), contracts.ErrForbidden},
		{"joined kinds: authentication beats everything", errors.Join(contracts.ErrBusinessRule, contracts.ErrRateLimited, contracts.ErrUnauthenticated), contracts.ErrUnauthenticated},
		{"%v drops the chain", fmt.Errorf("op: %v", contracts.ErrUserNotFound), nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := contracts.KindOf(tc.err); got != tc.want {
				t.Errorf("KindOf() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestKindOfCoversEveryKind(t *testing.T) {
	t.Parallel()
	for _, k := range contracts.Kinds() {
		if got := contracts.KindOf(fmt.Errorf("op: %w", k)); got != k {
			t.Errorf("KindOf(wrapped %v) = %v", k, got)
		}
	}
}

// TestEverySentinelIsRegistered parses the package source and fails when an
// exported Err* variable is neither a kind nor listed in domainErrors. Without
// it a new sentinel could ship with no kind and silently become a 500.
func TestEverySentinelIsRegistered(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}

	known := map[string]bool{}
	for _, k := range kindTable {
		known[k.name] = true
	}
	for _, tc := range domainErrors {
		known[tc.name] = true
	}

	fset := token.NewFileSet()
	var declared []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				for _, id := range spec.(*ast.ValueSpec).Names {
					if id.IsExported() && strings.HasPrefix(id.Name, "Err") {
						declared = append(declared, id.Name)
					}
				}
			}
		}
	}

	if len(declared) == 0 {
		t.Fatal("found no Err* sentinels; the parser is not reading the package")
	}
	for _, name := range declared {
		if !known[name] {
			t.Errorf("%s is declared but not registered in domainErrors (or kindTable) in errors_test.go", name)
		}
	}
	if len(declared) != len(known) {
		t.Errorf("declared %d sentinels, registry has %d: %v", len(declared), len(known), declared)
	}
}

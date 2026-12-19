package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/config"
)

// identityStub approves every claim, as the provider would for a matching
// record.
type identityStub struct{}

func (identityStub) VerifyIdentity(context.Context, contracts.IdentityClaim) (contracts.IdentityMatch, error) {
	return contracts.IdentityMatch{FirstName: true, LastName: true}, nil
}

// auditCoverage is every sensitive action the sweep confirms is audited:
// who it is recorded as, and whose account it is about ("customer",
// "admin", "closed" for the account an admin closed and reopened, or ""
// for money movements found by their own entity).
var auditCoverage = []struct{ action, actor, about string }{
	{"auth.user_registered", "user", "customer"},
	{"auth.login", "user", "customer"},
	{"auth.login_failed", "anonymous", "customer"},
	{"auth.profile_updated", "user", "customer"},
	{"auth.password_changed", "user", "customer"},
	{"auth.logout", "user", "customer"},
	{"kyc.identity_submitted", "user", "customer"},
	{"salary_account.active", "system", "customer"},
	{"wallet.created", "user", "customer"},
	{"wallet.updated", "user", "customer"},
	{"wallet.deleted", "user", "customer"},
	{"beneficiary.created", "user", "customer"},
	{"beneficiary.updated", "user", "customer"},
	{"beneficiary.deleted", "user", "customer"},
	{"rule.created", "user", "customer"},
	{"rule.activated", "user", "customer"},
	{"rule.paused", "user", "customer"},
	{"rule.resumed", "user", "customer"},
	{"rule.priority_changed", "user", "customer"},
	{"rule.deleted", "user", "customer"},
	{"salary.received", "system", ""},
	{"split.executed", "system", ""},
	{"transfer.submitted", "system", ""},
	{"transfer.successful", "system", ""},
	{"auth.login", "admin", "admin"},
	{"auth.login_failed", "anonymous", "admin"},
	{"auth.profile_updated", "admin", "admin"},
	{"payin.initiated", "admin", "admin"},
	{"transfers.reconciled", "admin", "admin"},
	{"notices.sent", "admin", "admin"},
	{"auth.account_closed", "admin", "closed"},
	{"auth.account_reopened", "admin", "closed"},
	{"auth.logout", "admin", "admin"},
}

// Rule changes, disbursements, verification, sign-ins and admin actions
// each leave an audit record naming who did it, with the request's id and
// client address.
func TestSensitiveActionsAreAudited(t *testing.T) {
	t.Parallel()
	f := newFlowWith(t, identityStub{}, config.KYCConfig{IdentityHashKey: config.Secret(strings.Repeat("ab", 32))})
	const email, password = "ada.audit@example.com", "correct-horse-battery"
	f.must(http.StatusAccepted, http.MethodPost, "/v1/auth/signup", "", map[string]string{"first_name": "Ada", "last_name": "Lovelace",
		"email": email, "password": password, "confirm_password": password})
	f.exec(`UPDATE auth.users SET email_verified_at = now(), phone = '+2348031234567', country = 'NG' WHERE email = $1`, email)
	if status, _ := f.send(http.MethodPost, "/v1/auth/login", "", map[string]string{"email": email, "password": "wrong-horse-battery"}); status != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", status)
	}
	var login struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodPost, "/v1/auth/login", "", map[string]string{"email": email, "password": password}), &login)
	tok := login.AccessToken
	f.must(http.StatusOK, http.MethodPatch, "/v1/me", tok, map[string]string{"last_name": "King"})
	f.must(http.StatusOK, http.MethodPost, "/v1/kyc/identity", tok, map[string]string{"method": "bvn", "number": "22222222222"})
	f.must(http.StatusOK, http.MethodPost, "/v1/salary-account", tok, nil)
	var customer string
	f.scan(`SELECT a.customer_code FROM salary.accounts a JOIN auth.users u ON u.id = a.user_id WHERE u.email = $1`, []any{email}, &customer)

	rent := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Rent", "category": "rent"}))
	f.must(http.StatusOK, http.MethodPatch, "/v1/wallets/"+rent, tok, map[string]string{"name": "Housing"})
	spare := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Spare", "category": "other"}))
	f.must(http.StatusNoContent, http.MethodDelete, "/v1/wallets/"+spare, tok, nil)
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	f.must(http.StatusOK, http.MethodPatch, "/v1/beneficiaries/"+mum, tok, map[string]string{"name": "Mother"})
	old := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Old",
		"category": "family", "bank_code": "058", "account_number": "0987654321"}))
	f.must(http.StatusNoContent, http.MethodDelete, "/v1/beneficiaries/"+old, tok, nil)

	toRent := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Rent",
		"destination_type": "wallet", "destination_id": rent, "method": "fixed", "amount": 3_000_000, "priority": 2}))
	toMum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Mum",
		"destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 2_000_000, "priority": 2}))
	for _, r := range []string{toRent, toMum} {
		f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	}
	f.must(http.StatusOK, http.MethodPatch, "/v1/rules/"+toRent+"/priority", tok, map[string]int{"priority": 1})
	spareRule := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Spare",
		"destination_type": "wallet", "destination_id": id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok,
			map[string]string{"name": "Later", "category": "other"})), "method": "fixed", "amount": 100, "priority": 5}))
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+spareRule+"/activate", tok, nil)
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+spareRule+"/pause", tok, nil)
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+spareRule+"/resume", tok, nil)
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+spareRule+"/pause", tok, nil)
	f.must(http.StatusNoContent, http.MethodDelete, "/v1/rules/"+spareRule, tok, nil)

	f.payIn(customer, "T-audit-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)
	var ref string
	f.scan(`SELECT reference FROM transfers.transfers`, nil, &ref)
	f.payments.SetTransferStatus(ref, "success")
	f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
		map[string]any{"event": "transfer.success", "data": map[string]any{"reference": ref, "status": "success", "amount": 2_000_000}})
	f.waitFor(`SELECT status = 'successful' FROM transfers.transfers`)
	f.must(http.StatusNoContent, http.MethodPost, "/v1/auth/password/change", tok, map[string]string{"current_password": password,
		"new_password": "staple-battery-horse", "confirm_password": "staple-battery-horse"})

	admin := f.adminToken("grace.audit@paysplit.test")
	if status, _ := f.send(http.MethodPost, "/v1/admin/auth/login", "", map[string]string{"email": "grace.audit@paysplit.test", "password": "wrong-horse-battery"}); status != http.StatusUnauthorized {
		t.Fatalf("admin wrong password: %d", status)
	}
	f.must(http.StatusOK, http.MethodPatch, "/v1/admin/me", admin, map[string]string{"first_name": "Grace"})
	var userID string
	f.scan(`SELECT id::text FROM auth.users WHERE email = $1`, []any{email}, &userID)
	f.key = "audit-payin-1"
	f.must(http.StatusCreated, http.MethodPost, "/v1/admin/payins", admin, map[string]any{"user_id": userID, "amount": 10_000})
	f.key = ""
	f.must(http.StatusOK, http.MethodPost, "/v1/admin/transfers/reconcile", admin, nil)
	f.must(http.StatusOK, http.MethodPost, "/v1/admin/notices/run", admin, nil)

	f.verifiedUser("ada.quiet@example.com")
	var quietID string
	f.scan(`SELECT id::text FROM auth.users WHERE email = 'ada.quiet@example.com'`, nil, &quietID)
	reason := map[string]string{"reason": "Customer asked by email", "current_password": "correct-horse-battery"}
	f.must(http.StatusNoContent, http.MethodPost, "/v1/admin/users/"+quietID+"/close", admin, reason)
	f.must(http.StatusNoContent, http.MethodPost, "/v1/admin/users/"+quietID+"/reopen", admin, reason)
	f.must(http.StatusNoContent, http.MethodPost, "/v1/auth/logout", tok, nil)
	f.must(http.StatusNoContent, http.MethodPost, "/v1/admin/auth/logout", admin, nil)

	var adminID string
	f.scan(`SELECT id::text FROM auth.users WHERE email = 'grace.audit@paysplit.test'`, nil, &adminID)
	about := map[string]*string{"customer": &userID, "admin": &adminID, "closed": &quietID, "": nil}
	for _, c := range auditCoverage {
		var n, withContext int
		var whose *string
		if p := about[c.about]; p != nil {
			whose = p
		}
		f.scan(`SELECT count(*), count(*) FILTER (WHERE request_id IS NOT NULL AND ip IS NOT NULL)
			FROM audit.audit_logs WHERE action = $1 AND actor_type = $2
			 AND ($3::uuid IS NULL OR actor_id = $3 OR entity_id = $3 OR metadata->>'user_id' = $3::text)`,
			[]any{c.action, c.actor, whose}, &n, &withContext)
		if n == 0 {
			t.Errorf("%s by %s about %q: not audited", c.action, c.actor, c.about)
		} else if withContext == 0 && c.actor != "system" {
			t.Errorf("%s by %s: audited without the request id and client address", c.action, c.actor)
		}
	}
	// Verification's outcome is on the submission's record.
	var to string
	f.scan(`SELECT metadata->>'to' FROM audit.audit_logs WHERE action = 'kyc.identity_submitted' AND actor_id = $1`, []any{userID}, &to)
	if to != "approved" {
		t.Errorf("verification audited as moving to %q, want approved", to)
	}
}

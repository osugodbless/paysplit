package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Admin views on the real modules: totals count customers only, the list
// shows each customer's verification and pay-in eligibility as the pay-in
// itself would decide it, and the detail masks the phone.
func TestAdminUserViews(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	admin := f.adminToken("grace.views@paysplit.test")
	tok, customer := f.verifiedUser("ada.views@example.com")
	f.must(http.StatusAccepted, http.MethodPost, "/v1/auth/signup", "", map[string]string{"first_name": "Bola", "last_name": "Ade",
		"email": "bola.views@example.com", "password": "correct-horse-battery", "confirm_password": "correct-horse-battery"})
	f.payIn(customer, "T-views-1", 25_000_000, "")
	f.payIn(customer, "T-views-2", 5_000_000, "")

	f.must(http.StatusForbidden, http.MethodGet, "/v1/admin/stats", tok, nil)
	var stats contracts.AdminStatsResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/stats", admin, nil), &stats)
	want := contracts.AdminStatsResponse{RegisteredUsers: 2, VerifiedUsers: 1, UnverifiedUsers: 1, SalaryPaid: 30_000_000, SalaryPayments: 2}
	if stats != want {
		t.Errorf("stats %+v, want %+v", stats, want)
	}

	var list contracts.AdminUserListResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/users?limit=1", admin, nil), &list)
	if len(list.Users) != 1 || list.Users[0].Email != "bola.views@example.com" || list.Users[0].Verified ||
		list.Users[0].Payin.Eligible || list.Users[0].Payin.Block.Code != "payin_kyc_required" || list.NextBefore == nil {
		t.Fatalf("first page: %+v", list)
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/users?limit=1&before="+list.NextBefore.String(), admin, nil), &list)
	if len(list.Users) != 1 || list.Users[0].Email != "ada.views@example.com" || !list.Users[0].Verified ||
		!list.Users[0].Payin.Eligible || list.NextBefore != nil {
		t.Fatalf("second page: %+v", list)
	}
	ada := list.Users[0].ID
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/users?search=ADA%20LOVE", admin, nil), &list)
	if len(list.Users) != 1 || list.Users[0].ID != ada {
		t.Errorf("search: %+v", list.Users)
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/users?search=grace", admin, nil), &list)
	if len(list.Users) != 0 {
		t.Errorf("an admin was listed: %+v", list.Users)
	}

	// The list and the pay-in review agree.
	var review contracts.PayinEligibilityResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/users/"+ada.String()+"/payin-eligibility", admin, nil), &review)
	raw := f.must(http.StatusOK, http.MethodGet, "/v1/admin/users/"+ada.String(), admin, nil)
	var detail contracts.AdminUserDetail
	_ = json.Unmarshal(raw, &detail)
	if !review.Eligible || detail.Payin.Eligible != review.Eligible || detail.Verification.Status != contracts.KYCApproved ||
		detail.SalaryAccount.Status != contracts.SalaryAccountActive || detail.SalaryAccount.Balance != 30_000_000 {
		t.Errorf("detail %+v, review eligible %v", detail, review.Eligible)
	}
	if detail.Phone == nil || *detail.Phone != "+234******4567" || strings.Contains(string(raw), "8031234567") ||
		strings.Contains(string(raw), "1234\"") {
		t.Errorf("unmasked data in %s", raw)
	}
	var adminID string
	f.scan(`SELECT id::text FROM auth.users WHERE email = 'grace.views@paysplit.test'`, nil, &adminID)
	f.must(http.StatusNotFound, http.MethodGet, "/v1/admin/users/"+adminID, admin, nil)
}

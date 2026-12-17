package app

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// An admin's test pay-in on the real modules shows the split it started:
// pending, never successful, while Paystack hasn't confirmed the
// beneficiary transfer, with each rule's amounts and skip reason and the
// remainder left in the salary account.
func TestAdminPayinShowsItsSplit(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	admin := f.adminToken("grace.payinruns@paysplit.test")
	tok, _ := f.splitUser("ada.payinruns@example.com")
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	car := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Car", "category": "travel"}))
	for _, r := range []map[string]any{
		{"name": "Mum", "destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 2_000_000, "priority": 2},
		{"name": "Car", "destination_type": "wallet", "destination_id": car, "method": "fixed", "amount": 100_000_000, "priority": 3},
	} {
		rule := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, r))
		f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+rule+"/activate", tok, nil)
	}
	var userID string
	f.scan(`SELECT id::text FROM auth.users WHERE email = 'ada.payinruns@example.com'`, nil, &userID)

	f.key = "payin-runs-1"
	var p contracts.PayinResponse
	_ = json.Unmarshal(f.must(http.StatusCreated, http.MethodPost, "/v1/admin/payins", admin,
		map[string]any{"user_id": userID, "amount": 10_000_000}), &p)
	f.key = ""
	f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
		map[string]any{"event": "charge.success", "data": map[string]any{"reference": p.Reference, "amount": 10_000_000}})
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)

	detail := func() contracts.PayinDetailResponse {
		var d contracts.PayinDetailResponse
		_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/payins/"+p.ID.String(), admin, nil), &d)
		return d
	}
	d := detail()
	if d.Status != contracts.PayinConfirmed || d.Split == nil || len(d.SplitItems) != 3 {
		t.Fatalf("pay-in %+v", d)
	}
	if d.Split.Status != "pending" || d.Split.Base != 10_000_000 || d.Split.ToWallets != 3_000_000 ||
		d.Split.ToBeneficiaries != 2_000_000 || d.Split.Remainder != 5_000_000 ||
		d.Split.Counts != (contracts.SplitItemCounts{Successful: 1, Pending: 1, Skipped: 1}) {
		t.Errorf("split while the transfer is unconfirmed %+v", d.Split)
	}
	rent, mumItem, carItem := d.SplitItems[0], d.SplitItems[1], d.SplitItems[2]
	if rent.Status != "successful" || rent.Requested != 3_000_000 || rent.Actual != 3_000_000 {
		t.Errorf("rent %+v", rent)
	}
	if mumItem.Status != "pending" || mumItem.Transfer == nil || mumItem.Transfer.Status == "successful" || mumItem.Actual != 2_000_000 {
		t.Errorf("unconfirmed transfer shown as %+v, transfer %+v", mumItem, mumItem.Transfer)
	}
	if carItem.Status != "skipped" || carItem.SkipReason == nil || *carItem.SkipReason != "insufficient_funds" ||
		carItem.Requested != 100_000_000 || carItem.Available != 5_000_000 || carItem.Actual != 0 {
		t.Errorf("car %+v", carItem)
	}
	var list contracts.PayinListResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/payins?user_id="+userID, admin, nil), &list)
	if len(list.Payins) != 1 || list.Payins[0].Split == nil || list.Payins[0].Split.Status != "pending" {
		t.Errorf("list %+v", list.Payins)
	}

	// Paystack confirms the transfer: only now does the split finish, as
	// partially completed because one rule was skipped.
	var ref string
	f.scan(`SELECT reference FROM transfers.transfers`, nil, &ref)
	f.payments.SetTransferStatus(ref, "success")
	f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
		map[string]any{"event": "transfer.success", "data": map[string]any{"reference": ref, "status": "success", "amount": 2_000_000}})
	f.waitFor(`SELECT status = 'partially_completed' FROM splits.runs`)
	d = detail()
	if d.Split.Status != "partially_completed" || d.SplitItems[1].Status != "successful" || d.Split.Counts.Pending != 0 {
		t.Errorf("after confirmation %+v %+v", d.Split, d.SplitItems[1])
	}
}

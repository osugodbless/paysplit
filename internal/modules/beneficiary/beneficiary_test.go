package beneficiary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/platform/validator"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

var start = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

const (
	adaAccount   = "0123456789" // at Access Bank (044)
	graceAccount = "0987654321" // at Guaranty Trust Bank (058)
)

// verifier treats the bearer token as the user id.
type verifier struct{}

func (verifier) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	id, err := uuid.Parse(token)
	if err != nil {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	return contracts.Principal{UserID: id, Role: contracts.RoleUser}, nil
}

type guardFunc func(ctx context.Context, userID, id uuid.UUID) error

func (g guardFunc) CheckBeneficiaryDelete(ctx context.Context, userID, id uuid.UUID) error {
	return g(ctx, userID, id)
}

type env struct {
	t        *testing.T
	m        *Module
	svc      *Service
	payments *fakes.PaymentProvider
	auditor  *fakes.Auditor
	mux      *http.ServeMux
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := &env{t: t, payments: fakes.NewPaymentProvider(), auditor: &fakes.Auditor{}}
	e.m = New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Payments: e.payments, Auditor: e.auditor,
		Clock: fakes.NewClock(start.Add(123456789 * time.Nanosecond)), IDs: uuid.NewV7, Verifier: verifier{},
		Responder: httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))})
	e.svc = e.m.service
	e.mux = http.NewServeMux()
	e.m.RegisterRoutes(e.mux)
	return e
}

func user() contracts.Principal { return contracts.Principal{UserID: uuid.Must(uuid.NewV7())} }

func ada(name string) contracts.CreateBeneficiaryRequest {
	return contracts.CreateBeneficiaryRequest{Name: name, Category: "family", BankCode: "044", AccountNumber: adaAccount}
}

func (e *env) create(p contracts.Principal, in contracts.CreateBeneficiaryRequest) contracts.Beneficiary {
	e.t.Helper()
	b, err := e.svc.Create(e.t.Context(), p, in)
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

func (e *env) send(p contracts.Principal, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+p.UserID.String())
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func fieldOf(err error) string {
	var v *validator.Validator
	if !errors.As(err, &v) {
		return ""
	}
	keys := make([]string, 0, len(v.Errors))
	for k := range v.Errors {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return strings.Join(keys, ",")
}

func TestCreate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := user()
	b, err := e.svc.Create(t.Context(), p, contracts.CreateBeneficiaryRequest{Name: "  Mum ", Category: "FAMILY",
		BankCode: "044", AccountNumber: " " + adaAccount + " ", Narration: " Upkeep "})
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "Mum" || b.Category != "family" || b.AccountName != "ADA LOVELACE" || b.BankName != "Access Bank" ||
		b.AccountNumber != adaAccount || b.RecipientCode == "" || b.Narration != "Upkeep" || b.CreatedAt.Nanosecond()%1000 != 0 {
		t.Errorf("created %+v", b)
	}
	if calls := e.payments.Calls(); !slices.Equal(calls, []string{"ListBanks", "ResolveAccount", "CreateRecipient"}) {
		t.Errorf("provider calls %v", calls)
	}
	ev := e.auditor.Events()
	if len(ev) != 1 || ev[0].Action != "beneficiary.created" || ev[0].Metadata["account"] != "******6789" {
		t.Errorf("audit %+v", ev)
	}
	for _, v := range ev[0].Metadata {
		if strings.Contains(v, adaAccount) {
			t.Error("the audit log holds the full account number")
		}
	}
	got, err := e.svc.Get(t.Context(), p.UserID, b.ID)
	if err == nil && got.CreatedAt.Equal(b.CreatedAt) && got.UpdatedAt.Equal(b.UpdatedAt) {
		got.CreatedAt, got.UpdatedAt = b.CreatedAt, b.UpdatedAt
	}
	if err != nil || got != b {
		t.Errorf("stored %+v, %v", got, err)
	}
}

func TestCreateRejects(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tests := []struct {
		name  string
		in    contracts.CreateBeneficiaryRequest
		field string
		calls bool
	}{
		{"no name", contracts.CreateBeneficiaryRequest{Category: "family", BankCode: "044", AccountNumber: adaAccount}, "name", false},
		{"long name", contracts.CreateBeneficiaryRequest{Name: strings.Repeat("n", 61), Category: "family", BankCode: "044", AccountNumber: adaAccount}, "name", false},
		{"unknown category", contracts.CreateBeneficiaryRequest{Name: "Mum", Category: "friends", BankCode: "044", AccountNumber: adaAccount}, "category", false},
		{"long narration", contracts.CreateBeneficiaryRequest{Name: "Mum", Category: "family", BankCode: "044", AccountNumber: adaAccount, Narration: strings.Repeat("x", 101)}, "narration", false},
		{"no bank", contracts.CreateBeneficiaryRequest{Name: "Mum", Category: "family", AccountNumber: adaAccount}, "bank_code", false},
		{"short account number", contracts.CreateBeneficiaryRequest{Name: "Mum", Category: "family", BankCode: "044", AccountNumber: "12345"}, "account_number", false},
		{"letters in the account number", contracts.CreateBeneficiaryRequest{Name: "Mum", Category: "family", BankCode: "044", AccountNumber: "01234567a9"}, "account_number", false},
		{"unsupported bank", contracts.CreateBeneficiaryRequest{Name: "Mum", Category: "family", BankCode: "999", AccountNumber: adaAccount}, "bank_code", true},
	}
	for _, tt := range tests {
		before := len(e.payments.Calls())
		_, err := e.svc.Create(t.Context(), user(), tt.in)
		if !errors.Is(err, contracts.ErrInvalidInput) || fieldOf(err) != tt.field {
			t.Errorf("%s: %v (fields %q)", tt.name, err, fieldOf(err))
		}
		if called := len(e.payments.Calls()) > before; called != tt.calls {
			t.Errorf("%s: provider called = %v", tt.name, called)
		}
	}
	// A bank that can't find the account.
	in := ada("Mum")
	in.BankCode = "058"
	if _, err := e.svc.Create(t.Context(), user(), in); !errors.Is(err, contracts.ErrAccountNotResolved) {
		t.Errorf("unresolved account: %v", err)
	}
	// The provider failing is not the user's fault and saves nothing.
	boom := errors.New("paystack down")
	e.payments.Fail = func(op string) error {
		if op == "CreateRecipient" {
			return boom
		}
		return nil
	}
	p := user()
	if _, err := e.svc.Create(t.Context(), p, ada("Mum")); !errors.Is(err, boom) || contracts.KindOf(err) != nil {
		t.Errorf("provider failure: %v", err)
	}
	if list, _ := e.svc.List(t.Context(), p); len(list) != 0 || len(e.auditor.Events()) != 0 {
		t.Errorf("a failed create saved %v", list)
	}
}

func TestDuplicates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := user()
	first := e.create(p, ada("Mum"))
	before := len(e.payments.Calls())
	if _, err := e.svc.Create(t.Context(), p, ada("Mother")); !errors.Is(err, contracts.ErrBeneficiaryExists) {
		t.Errorf("same account again: %v", err)
	}
	if len(e.payments.Calls()) != before {
		t.Error("a duplicate reached the provider")
	}
	if _, err := e.svc.Create(t.Context(), user(), ada("Mum")); err != nil {
		t.Errorf("same account, another user: %v", err)
	}
	if err := e.svc.Delete(t.Context(), p, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Create(t.Context(), p, ada("Mum")); err != nil {
		t.Errorf("re-adding a deleted account: %v", err)
	}
}

func TestUpdateRevalidatesAccountChanges(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := user()
	b := e.create(p, ada("Mum"))
	other := e.create(p, contracts.CreateBeneficiaryRequest{Name: "Grace", Category: "personal", BankCode: "058", AccountNumber: graceAccount})

	// Name, category and narration don't touch the provider.
	before := len(e.payments.Calls())
	name, narration := "Mother", "Rent help"
	got, err := e.svc.Update(t.Context(), p, b.ID, contracts.UpdateBeneficiaryRequest{Name: &name, Narration: &narration})
	if err != nil || got.Name != "Mother" || got.Narration != "Rent help" || got.AccountName != "ADA LOVELACE" || len(e.payments.Calls()) != before {
		t.Fatalf("plain edit: %+v, %v, calls %v", got, err, e.payments.Calls()[before:])
	}

	// A new account is looked up and registered again.
	e.payments.Accounts["058/1112223334"] = "ADA L. BYRON"
	bank, number := "058", "1112223334"
	got, err = e.svc.Update(t.Context(), p, b.ID, contracts.UpdateBeneficiaryRequest{BankCode: &bank, AccountNumber: &number})
	if err != nil || got.AccountName != "ADA L. BYRON" || got.BankName != "Guaranty Trust Bank" || got.RecipientCode == b.RecipientCode {
		t.Fatalf("account change: %+v, %v", got, err)
	}
	if calls := e.payments.Calls()[before:]; !slices.Equal(calls, []string{"ListBanks", "ResolveAccount", "CreateRecipient"}) {
		t.Errorf("revalidation calls %v", calls)
	}
	if ev := e.auditor.Events(); ev[len(ev)-1].Metadata["fields"] != "bank_code,account_number" || ev[len(ev)-1].Metadata["account"] != "******3334" {
		t.Errorf("audit %+v", ev[len(ev)-1])
	}

	// A lookup that fails changes nothing.
	bad := "5555555555"
	if _, err := e.svc.Update(t.Context(), p, b.ID, contracts.UpdateBeneficiaryRequest{AccountNumber: &bad}); !errors.Is(err, contracts.ErrAccountNotResolved) {
		t.Errorf("unresolvable account: %v", err)
	}
	short := "123"
	if _, err := e.svc.Update(t.Context(), p, b.ID, contracts.UpdateBeneficiaryRequest{AccountNumber: &short}); fieldOf(err) != "account_number" {
		t.Errorf("short account: %v", err)
	}
	if stored, _ := e.svc.Get(t.Context(), p.UserID, b.ID); stored.AccountNumber != "1112223334" || stored.AccountName != "ADA L. BYRON" {
		t.Errorf("a failed change was saved: %+v", stored)
	}

	// Moving onto another beneficiary's account is a duplicate.
	if _, err := e.svc.Update(t.Context(), p, b.ID, contracts.UpdateBeneficiaryRequest{AccountNumber: &other.AccountNumber}); !errors.Is(err, contracts.ErrBeneficiaryExists) {
		t.Errorf("onto another beneficiary's account: %v", err)
	}
	if _, err := e.svc.Update(t.Context(), p, b.ID, contracts.UpdateBeneficiaryRequest{}); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("empty update: %v", err)
	}
	if _, err := e.svc.Update(t.Context(), user(), b.ID, contracts.UpdateBeneficiaryRequest{Name: &name}); !errors.Is(err, contracts.ErrBeneficiaryNotFound) {
		t.Errorf("another user's beneficiary: %v", err)
	}
}

func TestHistorySurvivesDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := user()
	b := e.create(p, ada("Mum"))
	if rec := e.send(p, http.MethodDelete, "/v1/beneficiaries/"+b.ID.String(), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if _, err := e.svc.Get(t.Context(), p.UserID, b.ID); !errors.Is(err, contracts.ErrBeneficiaryNotFound) {
		t.Errorf("deleted beneficiary still live: %v", err)
	}
	snap, err := e.svc.Snapshot(t.Context(), p.UserID, b.ID)
	if err != nil || snap.DeletedAt == nil || snap.AccountName != "ADA LOVELACE" || snap.RecipientCode != b.RecipientCode {
		t.Errorf("history lost the beneficiary: %+v, %v", snap, err)
	}
	if _, err := e.svc.Snapshot(t.Context(), user().UserID, b.ID); !errors.Is(err, contracts.ErrBeneficiaryNotFound) {
		t.Errorf("another user's history: %v", err)
	}
	if err := e.svc.Delete(t.Context(), p, b.ID); !errors.Is(err, contracts.ErrBeneficiaryNotFound) {
		t.Errorf("delete twice: %v", err)
	}
	if ev := e.auditor.Events(); ev[len(ev)-1].Action != "beneficiary.deleted" {
		t.Errorf("audit %+v", ev)
	}
}

func TestDeleteGuard(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := user()
	b := e.create(p, ada("Mum"))
	e.m.AddDeleteGuard(guardFunc(func(_ context.Context, _, id uuid.UUID) error {
		if id == b.ID {
			return contracts.ErrBeneficiaryInUse
		}
		return nil
	}))
	if rec := e.send(p, http.MethodDelete, "/v1/beneficiaries/"+b.ID.String(), ""); rec.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(rec.Body.String(), `"beneficiary_in_use"`) {
		t.Errorf("guarded delete: %d %s", rec.Code, rec.Body)
	}
	if _, err := e.svc.Get(t.Context(), p.UserID, b.ID); err != nil {
		t.Errorf("guarded beneficiary deleted: %v", err)
	}
}

func TestLimitHoldsUnderConcurrency(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for i := range maxBeneficiaries + 5 {
		e.payments.Accounts[fmt.Sprintf("044/%010d", 5_000_000+i)] = fmt.Sprintf("PERSON %d", i)
	}
	p := user()
	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		ok, refused int
	)
	for i := range maxBeneficiaries + 5 {
		wg.Go(func() {
			_, err := e.svc.Create(context.Background(), p, contracts.CreateBeneficiaryRequest{
				Name: fmt.Sprintf("P%d", i), Category: "other", BankCode: "044", AccountNumber: fmt.Sprintf("%010d", 5_000_000+i)})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, contracts.ErrBeneficiaryLimitReached):
				refused++
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ok != maxBeneficiaries || refused != 5 {
		t.Errorf("created %d, refused %d", ok, refused)
	}
}

func TestHandlers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := user()
	rec := e.send(p, http.MethodPost, "/v1/beneficiaries/resolve", `{"bank_code":"044","account_number":"`+adaAccount+`"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"account_name":"ADA LOVELACE"`) || !strings.Contains(rec.Body.String(), `"account_number":"******6789"`) {
		t.Errorf("resolve: %d %s", rec.Code, rec.Body)
	}
	rec = e.send(p, http.MethodPost, "/v1/beneficiaries", `{"name":"Mum","category":"family","bank_code":"044","account_number":"`+adaAccount+`","narration":"Upkeep"}`)
	var created struct {
		Data contracts.BeneficiaryResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); rec.Code != 201 || err != nil ||
		rec.Header().Get("Location") != "/v1/beneficiaries/"+created.Data.ID.String() || created.Data.AccountNumber != "******6789" {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	id := created.Data.ID.String()
	for _, tt := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"GET", "/v1/banks", "", 200, ""},
		{"GET", "/v1/beneficiaries/categories", "", 200, ""},
		{"GET", "/v1/beneficiaries", "", 200, ""},
		{"GET", "/v1/beneficiaries/" + id, "", 200, ""},
		{"PATCH", "/v1/beneficiaries/" + id, `{"narration":""}`, 200, ""},
		{"POST", "/v1/beneficiaries", `{"name":"Mum","category":"family","bank_code":"044","account_number":"` + adaAccount + `"}`, 409, "beneficiary_exists"},
		{"POST", "/v1/beneficiaries/resolve", `{"bank_code":"058","account_number":"` + adaAccount + `"}`, 422, "account_not_resolved"},
		{"POST", "/v1/beneficiaries/resolve", `{"bank_code":"999","account_number":"` + adaAccount + `"}`, 400, "invalid_input"},
		{"POST", "/v1/beneficiaries/resolve", `{"bank_code":"044","account_number":"` + adaAccount + `","extra":1}`, 400, "malformed_body"},
		{"GET", "/v1/beneficiaries/nope", "", 404, "beneficiary_not_found"},
		{"GET", "/v1/beneficiaries/" + uuid.NewString(), "", 404, "beneficiary_not_found"},
	} {
		rec := e.send(p, tt.method, tt.path, tt.body)
		if rec.Code != tt.status || (tt.code != "" && !strings.Contains(rec.Body.String(), `"`+tt.code+`"`)) {
			t.Errorf("%s %s: %d %s", tt.method, tt.path, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), adaAccount) {
			t.Errorf("%s %s: the response holds the full account number", tt.method, tt.path)
		}
	}
	if rec := e.send(p, "GET", "/v1/beneficiaries/categories", ""); !strings.Contains(rec.Body.String(), `"family","personal","rent","utilities","education","bills","other"`) {
		t.Errorf("categories: %s", rec.Body)
	}
	if rec := e.send(p, "GET", "/v1/beneficiaries/"+id, ""); !strings.Contains(rec.Body.String(), `"narration":""`) {
		t.Errorf("narration not cleared: %s", rec.Body)
	}
	for _, route := range []string{"GET /v1/banks", "GET /v1/beneficiaries/categories", "POST /v1/beneficiaries/resolve", "POST /v1/beneficiaries",
		"GET /v1/beneficiaries", "GET /v1/beneficiaries/" + id, "PATCH /v1/beneficiaries/" + id, "DELETE /v1/beneficiaries/" + id} {
		method, path, _ := strings.Cut(route, " ")
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a token: %d", route, rec.Code)
		}
	}
}

func TestMask(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"0123456789": "******6789", "1234": "****", "": "", "12345": "*2345"} {
		if got := mask(in); got != want {
			t.Errorf("mask(%q) = %q, want %q", in, got, want)
		}
	}
}

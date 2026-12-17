package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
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

// fakeLedger keeps balances in memory.
type fakeLedger struct {
	contracts.Ledger
	mu       sync.Mutex
	accounts map[uuid.UUID]contracts.LedgerAccount
	entries  []contracts.LedgerEntry
}

func (l *fakeLedger) OpenAccount(_ context.Context, in contracts.OpenAccountInput) (contracts.LedgerAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	owner := in.OwnerID
	a := contracts.LedgerAccount{ID: uuid.Must(uuid.NewV7()), OwnerID: &owner, Kind: in.Kind, Name: in.Name, Currency: "NGN"}
	l.accounts[a.ID] = a
	return a, nil
}

func (l *fakeLedger) Account(_ context.Context, id uuid.UUID) (contracts.LedgerAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.accounts[id]
	if !ok {
		return a, contracts.ErrLedgerAccountNotFound
	}
	return a, nil
}

// post adds one entry to an account, as the other side of a journal
// would; kind "reversal" marks a reversal journal.
func (l *fakeLedger) post(id uuid.UUID, amount int64, kind, description string) contracts.LedgerEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.accounts[id]
	a.Balance += amount
	l.accounts[id] = a
	e := contracts.LedgerEntry{ID: uuid.Must(uuid.NewV7()), AccountID: id, Amount: amount, Balance: a.Balance,
		CreatedAt: start.Add(time.Duration(len(l.entries)) * time.Minute), JournalKind: kind, JournalDescription: description}
	l.entries = append(l.entries, e)
	return e
}

func (l *fakeLedger) setBalance(id uuid.UUID, b int64) {
	l.mu.Lock()
	diff := b - l.accounts[id].Balance
	l.mu.Unlock()
	l.post(id, diff, "split_allocation", "")
}

func (l *fakeLedger) Totals(_ context.Context, id uuid.UUID) (contracts.AccountTotals, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.accounts[id]; !ok {
		return contracts.AccountTotals{}, contracts.ErrLedgerAccountNotFound
	}
	var t contracts.AccountTotals
	for _, e := range l.entries {
		if e.AccountID != id {
			continue
		}
		t.Balance += e.Amount
		switch rev := e.JournalKind == "reversal"; {
		case e.Amount > 0 && !rev:
			t.In += e.Amount
		case e.Amount < 0 && !rev:
			t.Out -= e.Amount
		case e.Amount > 0:
			t.ReversalIn += e.Amount
		default:
			t.ReversalOut -= e.Amount
		}
	}
	return t, nil
}

func (l *fakeLedger) Entries(_ context.Context, id uuid.UUID, before *uuid.UUID, limit int) ([]contracts.LedgerEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []contracts.LedgerEntry
	skipping := before != nil
	for i := len(l.entries) - 1; i >= 0 && len(out) < limit; i-- {
		e := l.entries[i]
		if e.AccountID != id {
			continue
		}
		if skipping {
			skipping = e.ID != *before
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

type guardFunc func(ctx context.Context, userID, walletID uuid.UUID) error

func (g guardFunc) CheckWalletDelete(ctx context.Context, userID, walletID uuid.UUID) error {
	return g(ctx, userID, walletID)
}

// verifier treats the bearer token as the user id.
type verifier struct{}

func (verifier) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	id, err := uuid.Parse(token)
	if err != nil {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	return contracts.Principal{UserID: id, Role: contracts.RoleUser}, nil
}

type env struct {
	t       *testing.T
	m       *Module
	svc     *Service
	ledger  *fakeLedger
	auditor *fakes.Auditor
	mux     *http.ServeMux
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := &env{t: t, ledger: &fakeLedger{accounts: map[uuid.UUID]contracts.LedgerAccount{}}, auditor: &fakes.Auditor{}}
	e.m = New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Ledger: e.ledger, Auditor: e.auditor,
		Clock: fakes.NewClock(start), IDs: uuid.NewV7, Verifier: verifier{},
		Responder: httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))})
	e.svc = e.m.service
	e.mux = http.NewServeMux()
	e.m.RegisterRoutes(e.mux)
	return e
}

func user() contracts.Principal { return contracts.Principal{UserID: uuid.Must(uuid.NewV7())} }

func (e *env) create(p contracts.Principal, name string) contracts.Wallet {
	e.t.Helper()
	w, err := e.svc.Create(e.t.Context(), p, contracts.CreateWalletRequest{Name: name, Category: "savings"})
	if err != nil {
		e.t.Fatal(err)
	}
	return w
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

func TestCreate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := user()
	e.svc.clock = fakes.NewClock(start.Add(123456789 * time.Nanosecond))
	target := int64(50_000_000)
	w, err := e.svc.Create(t.Context(), ada, contracts.CreateWalletRequest{Name: "  Rent ", Category: "RENT", TargetAmount: &target, Description: " January "})
	if err != nil || w.Name != "Rent" || w.Category != "rent" || *w.TargetAmount != target || w.Description != "January" || w.Balance != 0 {
		t.Fatalf("create: %+v, %v", w, err)
	}
	if stored, err := e.svc.Get(t.Context(), ada.UserID, w.ID); err != nil || !stored.CreatedAt.Equal(w.CreatedAt) {
		t.Errorf("created_at %v, stored %v", w.CreatedAt, stored.CreatedAt)
	}
	acct, err := e.ledger.Account(t.Context(), w.LedgerAccountID)
	if err != nil || *acct.OwnerID != ada.UserID || acct.Kind != "wallet" {
		t.Errorf("ledger account: %+v, %v", acct, err)
	}
	if ev := e.auditor.Events(); len(ev) != 1 || ev[0].Action != "wallet.created" || ev[0].EntityID != w.ID {
		t.Errorf("audit: %+v", ev)
	}
	if _, err := e.svc.Create(t.Context(), ada, contracts.CreateWalletRequest{Name: "RENT", Category: "bills"}); !errors.Is(err, contracts.ErrWalletNameTaken) {
		t.Errorf("same name, other case: %v", err)
	}
	if _, err := e.svc.Create(t.Context(), user(), contracts.CreateWalletRequest{Name: "Rent", Category: "rent"}); err != nil {
		t.Errorf("same name, other user: %v", err)
	}
}

func TestCreateRejects(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	zero, neg, huge := int64(0), int64(-5), int64(maxTarget+1)
	tests := []struct {
		name  string
		in    contracts.CreateWalletRequest
		field string
	}{
		{"no name", contracts.CreateWalletRequest{Category: "rent"}, "name"},
		{"long name", contracts.CreateWalletRequest{Name: strings.Repeat("n", 61), Category: "rent"}, "name"},
		{"control character", contracts.CreateWalletRequest{Name: "Re\x07nt", Category: "rent"}, "name"},
		{"no category", contracts.CreateWalletRequest{Name: "Rent"}, "category"},
		{"unknown category", contracts.CreateWalletRequest{Name: "Rent", Category: "crypto"}, "category"},
		{"zero target", contracts.CreateWalletRequest{Name: "Rent", Category: "rent", TargetAmount: &zero}, "target_amount"},
		{"negative target", contracts.CreateWalletRequest{Name: "Rent", Category: "rent", TargetAmount: &neg}, "target_amount"},
		{"huge target", contracts.CreateWalletRequest{Name: "Rent", Category: "rent", TargetAmount: &huge}, "target_amount"},
		{"long description", contracts.CreateWalletRequest{Name: "Rent", Category: "rent", Description: strings.Repeat("d", 281)}, "description"},
	}
	for _, tt := range tests {
		_, err := e.svc.Create(t.Context(), user(), tt.in)
		if !errors.Is(err, contracts.ErrInvalidInput) || !strings.Contains(errorFields(err), tt.field) {
			t.Errorf("%s: %v, want a %s field error", tt.name, err, tt.field)
		}
	}
	if len(e.ledger.accounts) != 0 {
		t.Error("a rejected wallet opened a ledger account")
	}
}

// errorFields lists the fields a validation error names.
func errorFields(err error) string {
	var v *validator.Validator
	if !errors.As(err, &v) {
		return ""
	}
	var out []string
	for f := range v.Errors {
		out = append(out, f)
	}
	return strings.Join(out, ",")
}

func TestWalletLimitHoldsUnderConcurrency(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := user()
	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		ok, refused int
	)
	for i := range maxWallets + 5 {
		wg.Go(func() {
			_, err := e.svc.Create(context.Background(), ada, contracts.CreateWalletRequest{Name: "W" + strconv.Itoa(i), Category: "other"})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, contracts.ErrWalletLimitReached):
				refused++
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ok != maxWallets || refused != 5 {
		t.Errorf("created %d, refused %d; want %d and 5", ok, refused, maxWallets)
	}
}

func TestOwnership(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada, eve := user(), user()
	w := e.create(ada, "Rent")
	name := "Mine now"
	if _, err := e.svc.Get(t.Context(), eve.UserID, w.ID); !errors.Is(err, contracts.ErrWalletNotFound) {
		t.Errorf("get: %v", err)
	}
	if _, err := e.svc.Update(t.Context(), eve, w.ID, contracts.UpdateWalletRequest{Name: &name}); !errors.Is(err, contracts.ErrWalletNotFound) {
		t.Errorf("update: %v", err)
	}
	if err := e.svc.Delete(t.Context(), eve, w.ID); !errors.Is(err, contracts.ErrWalletNotFound) {
		t.Errorf("delete: %v", err)
	}
	if list, err := e.svc.List(t.Context(), eve); err != nil || len(list) != 0 {
		t.Errorf("list: %v %v", list, err)
	}
	for _, rec := range []*httptest.ResponseRecorder{
		e.send(eve, http.MethodGet, "/v1/wallets/"+w.ID.String(), ""),
		e.send(eve, http.MethodPatch, "/v1/wallets/"+w.ID.String(), `{"name":"x"}`),
		e.send(eve, http.MethodDelete, "/v1/wallets/"+w.ID.String(), ""),
		e.send(ada, http.MethodGet, "/v1/wallets/not-a-uuid", ""),
	} {
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"wallet_not_found"`) {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
	}
	if got, err := e.svc.Get(t.Context(), ada.UserID, w.ID); err != nil || got.Name != "Rent" {
		t.Errorf("owner's wallet changed: %+v, %v", got, err)
	}
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := user()
	target := int64(1000)
	w, _ := e.svc.Create(t.Context(), ada, contracts.CreateWalletRequest{Name: "Rent", Category: "rent", TargetAmount: &target, Description: "flat"})
	e.create(ada, "Bills")

	var req contracts.UpdateWalletRequest
	if err := json.Unmarshal([]byte(`{"target_amount": null, "description": "", "category": "bills"}`), &req); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Update(t.Context(), ada, w.ID, req)
	if err != nil || got.TargetAmount != nil || got.Description != "" || got.Category != "bills" || got.Name != "Rent" {
		t.Fatalf("clear: %+v, %v", got, err)
	}
	if ev := e.auditor.Events(); ev[len(ev)-1].Metadata["fields"] != "category,target_amount,description" {
		t.Errorf("audit: %+v", ev[len(ev)-1])
	}
	req = contracts.UpdateWalletRequest{}
	_ = json.Unmarshal([]byte(`{"target_amount": 2500}`), &req)
	if got, err := e.svc.Update(t.Context(), ada, w.ID, req); err != nil || got.TargetAmount == nil || *got.TargetAmount != 2500 {
		t.Errorf("set target: %+v, %v", got, err)
	}
	taken := "bills"
	if _, err := e.svc.Update(t.Context(), ada, w.ID, contracts.UpdateWalletRequest{Name: &taken}); !errors.Is(err, contracts.ErrWalletNameTaken) {
		t.Errorf("rename onto another wallet: %v", err)
	}
	same := "Rent"
	before := len(e.auditor.Events())
	if _, err := e.svc.Update(t.Context(), ada, w.ID, contracts.UpdateWalletRequest{Name: &same}); err != nil || len(e.auditor.Events()) != before {
		t.Errorf("no-op update: %v, audited %v", err, len(e.auditor.Events()) != before)
	}
	if _, err := e.svc.Update(t.Context(), ada, w.ID, contracts.UpdateWalletRequest{}); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("empty update: %v", err)
	}
	req = contracts.UpdateWalletRequest{TargetAmount: contracts.Nullable[int64]{Set: true, Value: 0}}
	if _, err := e.svc.Update(t.Context(), ada, w.ID, req); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("zero target: %v", err)
	}
}

func TestDeleteRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := user()
	full := e.create(ada, "Full")
	e.ledger.setBalance(full.LedgerAccountID, 1)
	if err := e.svc.Delete(t.Context(), ada, full.ID); !errors.Is(err, contracts.ErrWalletNotEmpty) {
		t.Errorf("wallet with a balance: %v", err)
	}

	busy := e.create(ada, "Busy")
	e.m.AddDeleteGuard(guardFunc(func(_ context.Context, _, walletID uuid.UUID) error {
		if walletID == busy.ID {
			return contracts.ErrWalletInUse
		}
		return nil
	}))
	if err := e.svc.Delete(t.Context(), ada, busy.ID); !errors.Is(err, contracts.ErrWalletInUse) {
		t.Errorf("guarded wallet: %v", err)
	}

	empty := e.create(ada, "Empty")
	if rec := e.send(ada, http.MethodDelete, "/v1/wallets/"+empty.ID.String(), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if _, err := e.svc.Get(t.Context(), ada.UserID, empty.ID); !errors.Is(err, contracts.ErrWalletNotFound) {
		t.Errorf("deleted wallet still served: %v", err)
	}
	if err := e.svc.Delete(t.Context(), ada, empty.ID); !errors.Is(err, contracts.ErrWalletNotFound) {
		t.Errorf("delete twice: %v", err)
	}
	if _, ok := e.ledger.accounts[empty.LedgerAccountID]; !ok {
		t.Error("the ledger account went with the wallet")
	}
	e.create(ada, "empty") // the name is free again
	list, _ := e.svc.List(t.Context(), ada)
	if len(list) != 3 || list[0].Name != "Full" || list[0].Balance != 1 {
		t.Errorf("list: %+v", list)
	}
	if other, err := e.m.Lister().ListWallets(t.Context(), ada.UserID); err != nil || !reflect.DeepEqual(other, list) {
		t.Errorf("listed for another module: %+v, %v", other, err)
	}
	if none, err := e.m.Lister().ListWallets(t.Context(), uuid.Must(uuid.NewV7())); err != nil || len(none) != 0 {
		t.Errorf("a stranger's wallets: %+v, %v", none, err)
	}
	if ev := e.auditor.Events(); ev[len(ev)-2].Action != "wallet.deleted" {
		t.Errorf("audit: %+v", ev)
	}
}

func TestHandlers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := user()
	rec := e.send(ada, http.MethodPost, "/v1/wallets", `{"name":"Rent","category":"rent","target_amount":50000000}`)
	var env struct {
		Data  contracts.WalletResponse `json:"data"`
		Error *httpx.ErrorBody         `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); rec.Code != http.StatusCreated || err != nil ||
		env.Data.Name != "Rent" || rec.Header().Get("Location") != "/v1/wallets/"+env.Data.ID.String() {
		t.Fatalf("create: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	for _, tt := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"POST", "/v1/wallets", `{"name":"Rent","category":"rent"}`, 409, "wallet_name_taken"},
		{"POST", "/v1/wallets", `{"name":"X","category":"rent","target_amount":"5"}`, 400, "malformed_body"},
		{"POST", "/v1/wallets", `{"name":"X","category":"rent","balance":5}`, 400, "malformed_body"},
		{"POST", "/v1/wallets", `{"name":"","category":"rent"}`, 400, "invalid_input"},
		{"GET", "/v1/wallets", "", 200, ""},
		{"GET", "/v1/wallets/categories", "", 200, ""},
		{"PATCH", "/v1/wallets/" + env.Data.ID.String(), `{"target_amount":null}`, 200, ""},
		{"GET", "/v1/wallets/" + uuid.NewString(), "", 404, "wallet_not_found"},
	} {
		rec := e.send(ada, tt.method, tt.path, tt.body)
		if rec.Code != tt.status || (tt.code != "" && !strings.Contains(rec.Body.String(), `"`+tt.code+`"`)) {
			t.Errorf("%s %s %s: %d %s", tt.method, tt.path, tt.body, rec.Code, rec.Body)
		}
	}
	rec = e.send(ada, http.MethodGet, "/v1/wallets/categories", "")
	if !strings.Contains(rec.Body.String(), `"savings","emergency","rent","bills","education","travel","investment","other"`) {
		t.Errorf("categories: %s", rec.Body)
	}
	rec = e.send(ada, http.MethodGet, "/v1/wallets/"+env.Data.ID.String(), "")
	if !strings.Contains(rec.Body.String(), `"target_amount":null`) || !strings.Contains(rec.Body.String(), `"balance":0`) {
		t.Errorf("get after clearing the target: %s", rec.Body)
	}
	for _, route := range []string{"GET /v1/wallets", "POST /v1/wallets", "GET /v1/wallets/categories", "GET /v1/wallets/" + env.Data.ID.String(),
		"PATCH /v1/wallets/" + env.Data.ID.String(), "DELETE /v1/wallets/" + env.Data.ID.String()} {
		method, path, _ := strings.Cut(route, " ")
		req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a token: %d", route, rec.Code)
		}
	}
}

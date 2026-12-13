package reporting

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type tokens map[string]uuid.UUID

func (tk tokens) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	id, ok := tk[token]
	if !ok {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	return contracts.Principal{UserID: id, Role: contracts.RoleUser}, nil
}

type envelope struct {
	Data  contracts.TransactionListResponse `json:"data"`
	Error *struct {
		Code   string            `json:"code"`
		Fields map[string]string `json:"fields"`
	} `json:"error"`
}

func (e *env) get(target, token string, users tokens) (int, envelope) {
	e.t.Helper()
	rec := e.serve(target, token, users)
	var out envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatalf("body %q: %v", rec.Body, err)
	}
	return rec.Code, out
}

func (e *env) serve(target, token string, users tokens) *httptest.ResponseRecorder {
	e.t.Helper()
	res := httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	m := New(Deps{DB: e.pool, Ledger: e.ledger, UoW: database.NewUnitOfWork(e.pool), Clock: e.clock, IDs: uuid.NewV7,
		Sessions: users, Responder: res})
	m.SetSources(e.src.all())
	mux := http.NewServeMux()
	m.RegisterRoutes(mux)
	req := httptest.NewRequestWithContext(e.t.Context(), http.MethodGet, target, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestHandleList(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada, grace := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	users := tokens{"ada": ada, "grace": grace}
	mum := uuid.Must(uuid.NewV7())
	e.record(salary(ada, 50_000_000, "T-1", start), payout(ada, mum, "Mum", 2_000_000, start.Add(time.Minute)),
		salary(grace, 1, "T-grace", start))

	code, out := e.get("/v1/transactions?type=beneficiary_transfer&from=2026-12-13&to=2026-12-13&search=mum&limit=1", "ada", users)
	if code != http.StatusOK || len(out.Data.Transactions) != 1 || out.Data.NextBefore != nil {
		t.Fatalf("%d %+v", code, out)
	}
	if got := out.Data.Transactions[0]; got.Destination != "Mum" || *got.DestinationID != mum || *got.Category != "family" ||
		got.Amount != 2_000_000 || got.Status != contracts.TransactionPending {
		t.Errorf("row %+v", got)
	}
	if code, out := e.get("/v1/transactions", "grace", users); code != http.StatusOK || len(out.Data.Transactions) != 1 ||
		out.Data.Transactions[0].Reference != "T-grace" {
		t.Errorf("grace sees %d %+v", code, out.Data)
	}
	if code, _ := e.get("/v1/transactions", "", users); code != http.StatusUnauthorized {
		t.Errorf("no token: %d", code)
	}
}

func TestHandleListRejects(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	users := tokens{"ada": uuid.Must(uuid.NewV7())}
	tests := []struct{ query, field string }{
		{"type=fee", "type"},
		{"status=done", "status"},
		{"destination_id=mum", "destination_id"},
		{"before=1", "before"},
		{"from=13-12-2026", "from"},
		{"to=2026-02-30", "to"},
		{"from=2026-12-13&to=2026-12-12", "to"},
		{"search=", "search"},
		{"search=" + strings.Repeat("a", 101), "search"},
		{"limit=0", "limit"},
		{"limit=101", "limit"},
		{"limit=ten", "limit"},
	}
	for _, tt := range tests {
		code, out := e.get("/v1/transactions?"+tt.query, "ada", users)
		if code != http.StatusBadRequest || out.Error == nil || out.Error.Code != "invalid_input" || out.Error.Fields[tt.field] == "" {
			t.Errorf("%s: %d %+v", tt.query, code, out.Error)
		}
	}
	if code, out := e.get("/v1/transactions?from=2026-12-13&to=2026-12-13&search="+strings.Repeat("é", 100), "ada", users); code != http.StatusOK {
		t.Errorf("one day and a 100-character search: %d %+v", code, out.Error)
	}
}

func TestHandleGetAndReceipt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := uuid.Must(uuid.NewV7())
	users := tokens{"ada": ada, "grace": uuid.Must(uuid.NewV7())}
	x := salary(ada, 50_000_000, "T-1", start)
	x.Settlement = e.journal(uuid.Must(uuid.NewV7()), 50_000_000)
	pending := payout(ada, uuid.Must(uuid.NewV7()), "Mum", 1_000, start)
	e.record(x, pending)
	byRef := map[string]uuid.UUID{}
	for _, r := range e.list(ada, contracts.TransactionFilter{}).Transactions {
		byRef[r.Reference] = r.ID
	}
	tests := []struct {
		path, token string
		code        int
		errCode     string
	}{
		{"/v1/transactions/" + byRef["T-1"].String(), "ada", http.StatusOK, ""},
		{"/v1/transactions/" + byRef["T-1"].String() + "/receipt", "ada", http.StatusOK, ""},
		{"/v1/transactions/" + byRef[pending.Reference].String() + "/receipt", "ada", http.StatusUnprocessableEntity, "receipt_unavailable"},
		{"/v1/transactions/" + byRef["T-1"].String(), "grace", http.StatusNotFound, "transaction_not_found"},
		{"/v1/transactions/" + byRef["T-1"].String() + "/receipt", "grace", http.StatusNotFound, "transaction_not_found"},
		{"/v1/transactions/not-an-id", "ada", http.StatusNotFound, "transaction_not_found"},
		{"/v1/transactions/not-an-id/receipt", "ada", http.StatusNotFound, "transaction_not_found"},
		{"/v1/transactions/" + byRef["T-1"].String(), "", http.StatusUnauthorized, "unauthenticated"},
	}
	for _, tt := range tests {
		code, out := e.get(tt.path, tt.token, users)
		got := ""
		if out.Error != nil {
			got = out.Error.Code
		}
		if code != tt.code || got != tt.errCode {
			t.Errorf("%s as %q: %d %s", tt.path, tt.token, code, got)
		}
	}
}

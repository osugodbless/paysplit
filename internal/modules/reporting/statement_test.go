package reporting

import (
	"bytes"
	"encoding/csv"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func day(s string) *time.Time {
	d, err := time.ParseInLocation(time.DateOnly, s, lagos)
	if err != nil {
		panic(err)
	}
	return &d
}

// csvOf renders the statement and reads it back as a spreadsheet would.
func csvOf(t *testing.T, st statement) [][]string {
	t.Helper()
	var b bytes.Buffer
	if err := st.writeCSV(&b); err != nil {
		t.Fatal(err)
	}
	r := csv.NewReader(&b)
	recs, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// settled records x as successful and paid by a journal crediting its
// amount to a fresh account.
func (e *env) settled(x contracts.HistoryEntry) contracts.HistoryEntry {
	e.t.Helper()
	x.Status, x.Settlement = contracts.TransactionSuccessful, e.journal(uuid.Must(uuid.NewV7()), x.Amount)
	e.record(x)
	return x
}

func TestStatement(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, mum := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	nov30 := time.Date(2026, 11, 30, 22, 59, 0, 0, time.UTC) // 23:59 Lagos, still November
	dec1 := time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC)   // 00:00 Lagos on 1 December
	e.settled(salary(u, 30_000_000, "T-nov", nov30))
	e.settled(salary(u, 50_000_001, "T-dec", dec1))
	e.settled(allocation(u, 10_000_000, start))
	paid := payout(u, mum, "Mum", 2_000_000, start.Add(time.Minute))
	paid.Status, paid.Settlement = contracts.TransactionSuccessful, e.journal(uuid.Must(uuid.NewV7()), 2_000_000)
	waiting, failed := payout(u, mum, "Mum", 700_000, start.Add(2*time.Minute)), payout(u, mum, "Mum", 1_000, start.Add(3*time.Minute))
	e.record(paid, waiting, failed, salary(uuid.Must(uuid.NewV7()), 99_000_000, "T-someone-else", start))
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: failed.Source, SourceID: failed.SourceID,
		Status: contracts.TransactionFailed, FailureReason: "Paystack refused it. The money is back in your salary account."}); err != nil {
		t.Fatal(err)
	}

	st, err := e.svc.Statement(t.Context(), u, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.filename("csv") != "paysplit-statement-2026-12-01-to-2026-12-13.csv" {
		t.Errorf("default period %s", st.filename("csv"))
	}
	recs := csvOf(t, st)
	if !slices.Equal(recs[0], csvHeader) || len(recs) != 1+5+5 {
		t.Fatalf("statement %q", recs)
	}
	lines := recs[1:6]
	if lines[0][0] != "2026-12-01" || lines[0][1] != "00:00:00" || lines[0][2] != "T-dec" || lines[0][9] != "50000001" ||
		lines[0][10] != "500000.01" || lines[0][14] == "" {
		t.Errorf("first line %q", lines[0])
	}
	if lines[4][4] != "failed" || lines[4][13] != "Paystack refused it. The money is back in your salary account." || lines[4][14] != "" {
		t.Errorf("failed line %q", lines[4])
	}
	totals := map[string][]string{}
	for _, l := range recs[6:] {
		if l[3] != "total" || l[0] != "2026-12-13" {
			t.Errorf("total line %q", l)
		}
		totals[l[5]] = l
	}
	for name, kobo := range map[string]string{"Salary received": "50000001", "Allocated to wallets": "10000000",
		"Sent to beneficiaries": "2000000", "Total allocated": "12000000", "Transfers waiting, not counted (1)": "700000"} {
		if totals[name] == nil || totals[name][9] != kobo {
			t.Errorf("%s: %q", name, totals[name])
		}
	}

	// The statement's totals are the dashboard's for the same month.
	d := e.dashboard(u, start)
	if st.totals.received != d.SalaryReceived || st.totals.toWallets != d.AllocatedToWallets ||
		st.totals.toBeneficiaries != d.SentToBeneficiaries {
		t.Errorf("statement %+v, dashboard %+v", st.totals, d)
	}
	nov, err := e.svc.Statement(t.Context(), u, day("2026-11-01"), day("2026-11-30"))
	if err != nil || len(nov.rows) != 1 || nov.rows[0].Reference != "T-nov" || nov.totals.received != 30_000_000 {
		t.Errorf("november %+v, %v", nov, err)
	}
}

// Every successful line must be matched by its own credit in the journal
// it names, or no statement is issued.
func TestStatementReconcilesWithTheLedger(t *testing.T) {
	t.Parallel()
	account := uuid.Must(uuid.NewV7())
	tests := []struct {
		name   string
		ledger func(e *env) []contracts.Settlement
		ok     bool
	}{
		{"each matches", func(e *env) []contracts.Settlement {
			return []contracts.Settlement{e.journal(account, 3_000_000), e.journal(account, 3_000_000)}
		}, true},
		{"two lines, one journal with two credits", func(e *env) []contracts.Settlement {
			s := e.journal(account, 3_000_000)
			j := e.ledger.by[*s.JournalID]
			j.Entries = append(j.Entries, contracts.LedgerEntry{AccountID: account, Amount: 3_000_000},
				contracts.LedgerEntry{AccountID: uuid.Must(uuid.NewV7()), Amount: -3_000_000})
			e.ledger.by[*s.JournalID] = j
			return []contracts.Settlement{s, s}
		}, true},
		{"two lines, one credit", func(e *env) []contracts.Settlement {
			s := e.journal(account, 3_000_000)
			return []contracts.Settlement{s, s}
		}, false},
		{"another amount", func(e *env) []contracts.Settlement {
			return []contracts.Settlement{e.journal(account, 3_000_000), e.journal(account, 2_999_999)}
		}, false},
		{"another account", func(e *env) []contracts.Settlement {
			s := e.journal(uuid.Must(uuid.NewV7()), 3_000_000)
			s.LedgerAccountID = &account
			return []contracts.Settlement{e.journal(account, 3_000_000), s}
		}, false},
		{"no such journal", func(e *env) []contracts.Settlement {
			j := uuid.Must(uuid.NewV7())
			return []contracts.Settlement{e.journal(account, 3_000_000), {JournalID: &j, LedgerAccountID: &account}}
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := uuid.Must(uuid.NewV7())
			for i, s := range tt.ledger(e) {
				x := allocation(u, 3_000_000, start.Add(time.Duration(i)*time.Minute))
				x.Settlement = s
				e.record(x)
			}
			st, err := e.svc.Statement(t.Context(), u, nil, nil)
			if tt.ok != (err == nil) || (err != nil && contracts.KindOf(err) != nil) {
				t.Errorf("statement %+v, err %v", st.totals, err)
			}
		})
	}
}

func TestStatementPeriod(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	tests := []struct {
		name      string
		from, to  *time.Time
		file, bad string
	}{
		{"one day", day("2026-12-13"), day("2026-12-13"), "paysplit-statement-2026-12-13-to-2026-12-13.csv", ""},
		{"366 days", day("2025-12-13"), day("2026-12-13"), "paysplit-statement-2025-12-13-to-2026-12-13.csv", ""},
		{"only from", day("2026-11-01"), nil, "paysplit-statement-2026-11-01-to-2026-12-13.csv", ""},
		{"367 days", day("2025-12-12"), day("2026-12-13"), "", "to"},
		{"to before from", day("2026-12-13"), day("2026-12-12"), "", "to"},
		{"only to, before this month", nil, day("2026-11-30"), "", "to"},
	}
	for _, tt := range tests {
		st, err := e.svc.Statement(t.Context(), u, tt.from, tt.to)
		if tt.bad == "" && (err != nil || st.filename("csv") != tt.file) {
			t.Errorf("%s: %s, %v", tt.name, st.filename("csv"), err)
		}
		if tt.bad != "" && !errors.Is(err, contracts.ErrInvalidInput) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}

func TestStatementTooLarge(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	insert := func(n int) {
		rows := make([][]any, n)
		for i := range rows {
			id := uuid.Must(uuid.NewV7())
			rows[i] = []any{id, u, "salary_income", id, "salary_received", "pending", int64(1), id.String(), "Salary received",
				"Salary pay-in", "salary_account", "Salary account", start, start}
		}
		if _, err := e.pool.CopyFrom(t.Context(), pgx.Identifier{"reporting", "transactions"},
			[]string{"id", "user_id", "source", "source_id", "type", "status", "amount", "reference", "description",
				"source_name", "destination_type", "destination_name", "occurred_at", "updated_at"}, pgx.CopyFromRows(rows)); err != nil {
			t.Fatal(err)
		}
	}
	insert(contracts.MaxStatementRows)
	if st, err := e.svc.Statement(t.Context(), u, nil, nil); err != nil || len(st.rows) != contracts.MaxStatementRows {
		t.Fatalf("at the limit: %d, %v", len(st.rows), err)
	}
	insert(1)
	if _, err := e.svc.Statement(t.Context(), u, nil, nil); !errors.Is(err, contracts.ErrStatementTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
}

// Names come from users; a spreadsheet must never run one as a formula.
func TestStatementCellsAreNeverFormulas(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"=HYPERLINK(\"http://x\")": "'=HYPERLINK(\"http://x\")", "+2348031234567": "'+2348031234567",
		"-1+1": "'-1+1", "@SUM(A1)": "'@SUM(A1)", "\tTab": "'\tTab", "\rCR": "'\rCR",
		"Rent": "Rent", "": "", "Mum = love": "Mum = love",
	} {
		if got := text(in); got != want {
			t.Errorf("text(%q) = %q, want %q", in, got, want)
		}
	}
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	x := allocation(u, 1, start)
	x.DestinationName, x.Description, x.Category = "=cmd|' /C calc'!A0", "Split to =cmd by rule @evil", "-other"
	e.record(x)
	st, err := e.svc.Statement(t.Context(), u, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	line := csvOf(t, st)[1]
	for _, cell := range line {
		if cell != "" && strings.ContainsRune("=+-@", rune(cell[0])) {
			t.Errorf("cell %q could run as a formula", cell)
		}
	}
}

func TestNaira(t *testing.T) {
	t.Parallel()
	for kobo, want := range map[int64]string{0: "0.00", 1: "0.01", 99: "0.99", 100: "1.00", 123_456: "1234.56",
		50_000_001: "500000.01", -5: "-0.05", -12_345: "-123.45"} {
		if got := naira(kobo); got != want {
			t.Errorf("naira(%d) = %q, want %q", kobo, got, want)
		}
	}
}

func TestHandleStatement(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := uuid.Must(uuid.NewV7())
	users := tokens{"ada": ada}
	e.settled(salary(ada, 50_000_000, "T-1", start))
	rec := e.serve("/v1/statements?from=2026-12-01&to=2026-12-31&format=csv", "ada", users)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/csv; charset=utf-8" ||
		rec.Header().Get("Content-Disposition") != `attachment; filename="paysplit-statement-2026-12-01-to-2026-12-31.csv"` ||
		rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Body.String(), "T-1,salary_received,successful") {
		t.Errorf("%d %v\n%s", rec.Code, rec.Header(), rec.Body)
	}
	tests := []struct {
		target, token string
		code          int
		errCode       string
		field         string
	}{
		{"/v1/statements?format=xlsx", "ada", http.StatusBadRequest, "invalid_input", "format"},
		{"/v1/statements?from=2026-02-30", "ada", http.StatusBadRequest, "invalid_input", "from"},
		{"/v1/statements?from=2026-12-02&to=2026-12-01", "ada", http.StatusBadRequest, "invalid_input", "to"},
		{"/v1/statements?from=2024-01-01&to=2026-12-01", "ada", http.StatusBadRequest, "invalid_input", "to"},
		{"/v1/statements", "", http.StatusUnauthorized, "unauthenticated", ""},
	}
	for _, tt := range tests {
		code, out := e.get(tt.target, tt.token, users)
		if code != tt.code || out.Error == nil || out.Error.Code != tt.errCode || (tt.field != "" && out.Error.Fields[tt.field] == "") {
			t.Errorf("%s: %d %+v", tt.target, code, out.Error)
		}
	}
}

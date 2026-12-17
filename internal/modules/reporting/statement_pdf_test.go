package reporting

import (
	"bytes"
	"compress/zlib"
	"encoding/csv"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var (
	pdfStream = regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\nendstream`)
	pdfText   = regexp.MustCompile(`\(((?:\\.|[^\\)])*)\) ?Tj`)
)

// pdfStrings returns the text a PDF draws, in order, by inflating its
// streams and reading their Tj operands.
func pdfStrings(t *testing.T, doc []byte) []string {
	t.Helper()
	if !bytes.HasPrefix(doc, []byte("%PDF-")) {
		t.Fatalf("not a PDF: %.20q", doc)
	}
	var out []string
	for _, m := range pdfStream.FindAllSubmatch(doc, -1) {
		r, err := zlib.NewReader(bytes.NewReader(m[1]))
		if err != nil {
			continue // not a deflated stream
		}
		content, err := io.ReadAll(r)
		if err != nil {
			continue
		}
		for _, s := range pdfText.FindAllSubmatch(content, -1) {
			out = append(out, strings.NewReplacer(`\(`, "(", `\)`, ")", `\\`, `\`).Replace(string(s[1])))
		}
	}
	return out
}

func pdfOf(t *testing.T, st statement) []string {
	t.Helper()
	var b bytes.Buffer
	if err := st.writePDF(&b); err != nil {
		t.Fatal(err)
	}
	return pdfStrings(t, b.Bytes())
}

// The PDF and the CSV for the same period list the same transactions and
// the same totals.
func TestStatementPDFMatchesCSV(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, mum := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	users := tokens{"ada": u}
	e.settled(salary(u, 50_000_001, "T-dec", start))
	e.settled(allocation(u, 10_000_000, start.Add(time.Minute)))
	paid := payout(u, mum, "Mum", 2_000_000, start.Add(2*time.Minute))
	paid.Status, paid.Settlement = contracts.TransactionSuccessful, e.journal(uuid.Must(uuid.NewV7()), 2_000_000)
	waiting, failed := payout(u, mum, "Mum", 700_000, start.Add(3*time.Minute)), payout(u, mum, "Mum", 1_000, start.Add(4*time.Minute))
	e.record(paid, waiting, failed, salary(uuid.Must(uuid.NewV7()), 99_000_000, "T-someone-else", start))
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: failed.Source, SourceID: failed.SourceID,
		Status: contracts.TransactionFailed, FailureReason: "Paystack refused it."}); err != nil {
		t.Fatal(err)
	}

	const period = "/v1/statements?from=2026-12-01&to=2026-12-31&format="
	csvRec := e.serve(period+"csv", "ada", users)
	pdfRec := e.serve(period+"pdf", "ada", users)
	if pdfRec.Code != http.StatusOK || pdfRec.Header().Get("Content-Type") != "application/pdf" ||
		pdfRec.Header().Get("Content-Disposition") != `attachment; filename="paysplit-statement-2026-12-01-to-2026-12-31.pdf"` ||
		pdfRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", pdfRec.Code, pdfRec.Header())
	}
	recs, err := csv.NewReader(csvRec.Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	text := pdfStrings(t, pdfRec.Body.Bytes())
	joined := strings.Join(text, "\n")

	var transactions, totals [][]string
	for _, r := range recs[1:] {
		if r[3] == "total" {
			totals = append(totals, r)
		} else {
			transactions = append(transactions, r)
		}
	}
	if len(transactions) != 5 || len(totals) != 5 {
		t.Fatalf("csv has %d transactions and %d totals", len(transactions), len(totals))
	}
	for _, r := range transactions {
		kobo, _ := strconv.ParseInt(r[9], 10, 64)
		i := indexOf(text, r[2])
		if i < 0 || i+4 >= len(text) || text[i+4] != r[4] && text[i+4] != r[4]+"*" || text[i+5] != ngn(kobo) {
			t.Errorf("transaction %s (%s, %s) not in the PDF as %q", r[2], r[4], ngn(kobo), text[max(i, 0):min(max(i, 0)+6, len(text))])
		}
	}
	if strings.Contains(joined, "T-someone-else") {
		t.Error("another user's transaction is in the PDF")
	}
	at := indexOf(text, "Totals")
	if at < 0 {
		t.Fatalf("no totals in %q", text)
	}
	for k, r := range totals {
		kobo, _ := strconv.ParseInt(r[9], 10, 64)
		name, amount := text[at+1+2*k], text[at+2+2*k]
		if name != r[5] || amount != ngn(kobo) {
			t.Errorf("total %d: PDF %q %q, CSV %q %s", k, name, amount, r[5], ngn(kobo))
		}
	}
	if !strings.Contains(joined, "1 December 2026 to 31 December 2026") || !strings.Contains(joined, "Page 1 of 1") {
		t.Errorf("heading or page number missing from %q", text)
	}
}

func indexOf(xs []string, x string) int {
	for i, s := range xs {
		if s == x {
			return i
		}
	}
	return -1
}

// A long statement breaks across pages with the column titles on each, keeps
// every reference whole, shortens long descriptions and is the same bytes
// every time it is made.
func TestStatementPDFLayout(t *testing.T) {
	t.Parallel()
	st := statement{from: *day("2026-12-01"), to: *day("2026-12-14"), issued: start}
	for i := range 60 {
		desc := "Split to Rent by rule Rent"
		if i == 0 {
			desc = strings.Repeat("A very long description ", 10) + "Ọ₦"
		}
		st.rows = append(st.rows, row{HistoryEntry: contracts.HistoryEntry{Type: contracts.TransactionWalletAllocation,
			Status: contracts.TransactionSuccessful, Amount: int64(100_000_000_00 + i), Reference: uuid.NewString(),
			Description: desc, DestinationName: "Rent", OccurredAt: start.Add(time.Duration(i) * time.Minute)}})
		st.totals.toWallets += int64(100_000_000_00 + i)
	}
	text := pdfOf(t, st)
	joined := strings.Join(text, "\n")
	pages := strings.Count(joined, "Reference")
	if pages < 2 || !strings.Contains(joined, "Page 1 of "+strconv.Itoa(pages)) ||
		!strings.Contains(joined, "Page "+strconv.Itoa(pages)+" of "+strconv.Itoa(pages)) {
		t.Errorf("%d pages, numbering %q", pages, joined)
	}
	for _, r := range st.rows {
		if indexOf(text, r.Reference) < 0 {
			t.Errorf("reference %s shortened or missing", r.Reference)
		}
	}
	if !strings.Contains(joined, "NGN 100,000,000.59") || !strings.Contains(joined, "...") {
		t.Errorf("amounts or shortened description missing")
	}
	var a, b bytes.Buffer
	if err := st.writePDF(&a); err != nil {
		t.Fatal(err)
	}
	if err := st.writePDF(&b); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Error("the same statement made two different PDFs")
	}

	empty := pdfOf(t, statement{from: *day("2026-12-01"), to: *day("2026-12-02"), issued: start})
	if indexOf(empty, "No transactions in this period.") < 0 || indexOf(empty, "NGN 0.00") < 0 {
		t.Errorf("empty statement %q", empty)
	}
}

func TestNGN(t *testing.T) {
	for kobo, want := range map[int64]string{0: "NGN 0.00", 1: "NGN 0.01", 50_000_001: "NGN 500,000.01", -150: "-NGN 1.50"} {
		if got := ngn(kobo); got != want {
			t.Errorf("ngn(%d) = %q, want %q", kobo, got, want)
		}
	}
}

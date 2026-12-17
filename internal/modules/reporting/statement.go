package reporting

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

// statement is a user's transactions over [from, to) in Lagos time, oldest
// first, with the totals that reconcile with the ledger.
type statement struct {
	from, to time.Time
	issued   time.Time
	rows     []row
	totals   totals
}

// Statement returns the user's statement from the first day to the last,
// both included. A nil day means this month's first day, or today. Each
// successful row is checked against the ledger journal that moved it; a
// statement that disagrees with the ledger is never issued.
func (s *Service) Statement(ctx context.Context, userID uuid.UUID, first, last *time.Time) (statement, error) {
	now := s.now().In(lagos)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, lagos)
	st := statement{from: today.AddDate(0, 0, 1-today.Day()), to: today.AddDate(0, 0, 1), issued: now}
	if first != nil {
		st.from = first.In(lagos)
	}
	if last != nil {
		st.to = last.In(lagos).AddDate(0, 0, 1)
	}
	v := validator.NewValidator()
	v.Check(st.from.Before(st.to), "to", "to must not be before from")
	v.Check(!st.to.After(st.from.AddDate(0, 0, contracts.MaxStatementDays)), "to",
		fmt.Sprintf("a statement covers at most %d days", contracts.MaxStatementDays))
	if !v.Valid() {
		return st, v
	}
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.snapshot(ctx); err != nil {
			return err
		}
		rows, err := s.store.statement(ctx, userID, st.from, st.to, contracts.MaxStatementRows+1)
		if err != nil {
			return err
		}
		if len(rows) > contracts.MaxStatementRows {
			return contracts.ErrStatementTooLarge
		}
		st.rows = rows
		return s.reconcile(ctx, rows)
	})
	if err != nil {
		return st, fmt.Errorf("statement: %w", err)
	}
	for _, r := range st.rows {
		switch {
		case r.Status == contracts.TransactionSuccessful && r.Type == contracts.TransactionSalaryReceived:
			st.totals.received += r.Amount
		case r.Status == contracts.TransactionSuccessful && r.Type == contracts.TransactionWalletAllocation:
			st.totals.toWallets += r.Amount
		case r.Status == contracts.TransactionSuccessful && r.Type == contracts.TransactionBeneficiaryTransfer:
			st.totals.toBeneficiaries += r.Amount
		case r.Type == contracts.TransactionBeneficiaryTransfer &&
			(r.Status == contracts.TransactionPending || r.Status == contracts.TransactionRetrying):
			st.totals.pending += r.Amount
			st.totals.pendingCount++
		}
	}
	return st, nil
}

// credit is one ledger entry adding money to an account.
type credit struct {
	journal, account uuid.UUID
	amount           int64
}

// reconcile checks that every successful row naming a journal is matched
// by its own credit in that journal.
func (s *Service) reconcile(ctx context.Context, rows []row) error {
	var ids []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, r := range rows {
		if r.Status == contracts.TransactionSuccessful && r.JournalID != nil && !seen[*r.JournalID] {
			seen[*r.JournalID] = true
			ids = append(ids, *r.JournalID)
		}
	}
	entries, err := s.ledger.JournalEntries(ctx, ids)
	if err != nil {
		return fmt.Errorf("journal entries: %w", err)
	}
	credits := map[credit]int{}
	for _, e := range entries {
		credits[credit{e.JournalID, e.AccountID, e.Amount}]++
	}
	for _, r := range rows {
		if r.Status != contracts.TransactionSuccessful || r.JournalID == nil {
			continue
		}
		c := credit{*r.JournalID, *r.LedgerAccountID, r.Amount}
		if credits[c] == 0 {
			return fmt.Errorf("transaction %s: journal %s doesn't credit %d to account %s", r.ID, c.journal, c.amount, c.account)
		}
		credits[c]--
	}
	return nil
}

var csvHeader = []string{"date", "time", "reference", "type", "status", "description", "category", "source", "destination",
	"amount_kobo", "amount_ngn", "provider_reference", "rule", "failure_reason", "journal_id"}

// writeCSV writes the statement: a header, one line per transaction, then
// one line per total with type "total".
func (st statement) writeCSV(w io.Writer) error {
	c := csv.NewWriter(w)
	if err := c.Write(csvHeader); err != nil {
		return err
	}
	for _, r := range st.rows {
		at := r.OccurredAt.In(lagos)
		journal := ""
		if r.JournalID != nil {
			journal = r.JournalID.String()
		}
		if err := c.Write([]string{at.Format(time.DateOnly), at.Format(time.TimeOnly), text(r.Reference), string(r.Type),
			string(r.Status), text(r.Description), text(r.Category), text(r.SourceName), text(r.DestinationName),
			strconv.FormatInt(r.Amount, 10), naira(r.Amount), text(r.ProviderReference), text(r.RuleName),
			text(r.FailureReason), journal}); err != nil {
			return err
		}
	}
	last := st.to.AddDate(0, 0, -1).Format(time.DateOnly)
	for _, total := range st.totalLines() {
		if err := c.Write([]string{last, "", "", "total", string(total.status), total.name, "", "", "",
			strconv.FormatInt(total.amount, 10), naira(total.amount), "", "", "", ""}); err != nil {
			return err
		}
	}
	c.Flush()
	return c.Error()
}

// totalLine is one of the totals every statement format ends with.
type totalLine struct {
	status contracts.TransactionStatus
	name   string
	amount int64
}

func (st statement) totalLines() []totalLine {
	t := st.totals
	return []totalLine{
		{contracts.TransactionSuccessful, "Salary received", t.received},
		{contracts.TransactionSuccessful, "Allocated to wallets", t.toWallets},
		{contracts.TransactionSuccessful, "Sent to beneficiaries", t.toBeneficiaries},
		{contracts.TransactionSuccessful, "Total allocated", t.toWallets + t.toBeneficiaries},
		{contracts.TransactionPending, fmt.Sprintf("Transfers waiting, not counted (%d)", t.pendingCount), t.pending},
	}
}

// filename names the statement's download, with ext such as csv or pdf.
func (st statement) filename(ext string) string {
	return "paysplit-statement-" + st.from.Format(time.DateOnly) + "-to-" +
		st.to.AddDate(0, 0, -1).Format(time.DateOnly) + "." + ext
}

// text keeps a spreadsheet from running a cell as a formula: names and
// descriptions come from users.
func text(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// naira formats kobo as naira with two decimals, no separators.
func naira(kobo int64) string {
	sign := ""
	if kobo < 0 {
		sign, kobo = "-", -kobo
	}
	return fmt.Sprintf("%s%d.%02d", sign, kobo/100, kobo%100)
}

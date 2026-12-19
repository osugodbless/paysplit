package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Kinds of reconciliation finding.
const (
	// A journal whose entries don't sum to zero, or that has fewer than two.
	FindingJournalUnbalanced = "journal_unbalanced"
	// An account whose cached balance isn't the sum of its entries.
	FindingBalanceDrift = "balance_drift"
	// An entry whose recorded running balance isn't the sum of its
	// account's entries up to it.
	FindingEntryBalanceDrift = "entry_balance_drift"
	// A settled transfer whose status the provider reports differently.
	FindingTransferStatus = "transfer_status"
	// A settled transfer whose amount the provider reports differently.
	FindingTransferAmount = "transfer_amount"
	// A transfer recorded as paid that the provider has no record of.
	FindingTransferMissing = "transfer_missing"
)

// ReconciliationFinding is one disagreement a check found. Expected is
// what the records say it should be, Actual what was found; both kobo.
type ReconciliationFinding struct {
	Kind       string
	EntityType string
	EntityID   uuid.UUID
	Expected   int64
	Actual     int64
	Detail     string
}

// ReconciliationCheck is one consistency check the reconciliation job
// runs. It only reads, and reports every disagreement it finds.
type ReconciliationCheck interface {
	// Name is a stable snake_case name, such as ledger.
	Name() string
	Check(ctx context.Context) ([]ReconciliationFinding, error)
}

type ReconciliationFindingResponse struct {
	ID uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5f70"`
	// The check that found it.
	Check string `json:"check" example:"ledger"`
	Kind  string `json:"kind" example:"balance_drift" enums:"journal_unbalanced,balance_drift,entry_balance_drift,transfer_status,transfer_amount,transfer_missing"`
	// What it is about: a ledger journal, account or entry, or a transfer.
	EntityType string    `json:"entity_type" example:"ledger_account"`
	EntityID   uuid.UUID `json:"entity_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e10"`
	// Kobo: what the records say it should be, and what was found.
	Expected int64  `json:"expected" example:"5000000"`
	Actual   int64  `json:"actual" example:"5000100"`
	Detail   string `json:"detail" example:"cached balance 5000100, entries sum to 5000000"`
	// First and most recent run that found it.
	FirstSeenAt time.Time `json:"first_seen_at" example:"2026-12-19T02:00:00Z"`
	LastSeenAt  time.Time `json:"last_seen_at" example:"2026-12-20T02:00:00Z"`
	// When a run no longer found it; null while it is open.
	ResolvedAt *time.Time `json:"resolved_at" example:"2026-12-21T02:00:00Z" extensions:"x-nullable"`
}

type ReconciliationRunResponse struct {
	ID uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5f60"`
	// scheduled for the daily run, manual when an admin started it.
	Trigger string `json:"trigger" example:"scheduled" enums:"scheduled,manual"`
	// running, then clean, findings or failed.
	Status     string     `json:"status" example:"findings" enums:"running,clean,findings,failed"`
	StartedAt  time.Time  `json:"started_at" example:"2026-12-20T02:00:00Z"`
	FinishedAt *time.Time `json:"finished_at" example:"2026-12-20T02:00:03Z" extensions:"x-nullable"`
	// Disagreements found by this run, and of those, how many weren't open
	// already; cleared is how many open ones it no longer found.
	Found   int `json:"found" example:"1"`
	New     int `json:"new" example:"1"`
	Cleared int `json:"cleared" example:"0"`
	// Why it failed; empty otherwise.
	Error string `json:"error" example:""`
}

type ReconciliationResponse struct {
	// Newest first, at most 10.
	Runs []ReconciliationRunResponse `json:"runs"`
	// Disagreements not yet cleared, oldest first, at most 100.
	OpenFindings []ReconciliationFindingResponse `json:"open_findings"`
}

var ErrReconciliationRunning = NewError(ErrConflict, "reconciliation_running", "a reconciliation is already running")

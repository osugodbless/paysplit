package transfers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

const (
	// settledWindow is how long after settling a transfer is checked
	// again with the provider, to catch late reversals and disagreements.
	settledWindow = 7 * 24 * time.Hour
	// settledLimit bounds the provider calls of one run.
	settledLimit = 1000
)

var _ contracts.ReconciliationCheck = settledCheck{}

// settledCheck asks the provider about every transfer settled in the last
// week that reached it, and reports any it describes differently. It
// changes nothing: the in-flight reconciler and the webhooks do that.
type settledCheck struct{ s *Service }

func (settledCheck) Name() string { return "transfers" }

// Check fails as a whole when the provider can't answer for some transfer,
// so findings about it are kept rather than cleared.
func (c settledCheck) Check(ctx context.Context) ([]contracts.ReconciliationFinding, error) {
	ts, err := c.s.store.settledSince(ctx, c.s.now().Add(-settledWindow), settledLimit)
	if err != nil {
		return nil, err
	}
	if len(ts) == settledLimit {
		c.s.log.WarnContext(ctx, "settled transfer check capped", "limit", settledLimit)
	}
	var out []contracts.ReconciliationFinding
	var errs []error
	for _, t := range ts {
		v, err := c.s.verifier.VerifyTransfer(ctx, t.Reference)
		missing := errors.Is(err, contracts.ErrTransferNotFound)
		if err != nil && !missing {
			errs = append(errs, fmt.Errorf("verify transfer %s: %w", t.ID, err))
			continue
		}
		var reported *contracts.TransferResult
		if !missing {
			reported = &v
		}
		out = append(out, compare(t, reported)...)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("settled transfers: %w", err)
	}
	return out, nil
}

// compare reports how the provider's account of a settled transfer
// differs from ours; reported is nil when the provider has no record.
func compare(t Transfer, reported *contracts.TransferResult) []contracts.ReconciliationFinding {
	finding := func(kind string, actual int64, detail string, args ...any) contracts.ReconciliationFinding {
		return contracts.ReconciliationFinding{Kind: kind, EntityType: "transfer", EntityID: t.ID, Expected: t.Amount,
			Actual: actual, Detail: fmt.Sprintf(detail, args...)}
	}
	if reported == nil {
		if t.Status == StatusFailed {
			return nil
		}
		return []contracts.ReconciliationFinding{finding(contracts.FindingTransferMissing, 0,
			"recorded %s, the provider has no transfer %s", t.Status, t.Reference)}
	}
	var out []contracts.ReconciliationFinding
	if reported.Amount != t.Amount {
		out = append(out, finding(contracts.FindingTransferAmount, reported.Amount,
			"recorded %d kobo, the provider reports %d", t.Amount, reported.Amount))
	}
	agrees := false
	switch t.Status {
	case StatusSuccessful:
		agrees = reported.Status == contracts.TransferSucceeded
	case StatusReversed:
		agrees = reported.Status == contracts.TransferReversed
	case StatusFailed:
		agrees = reported.Status == contracts.TransferFailed || reported.Status == contracts.TransferReversed
	}
	if !agrees {
		out = append(out, finding(contracts.FindingTransferStatus, reported.Amount,
			"recorded %s, the provider reports %s", t.Status, reported.Status))
	}
	return out
}

// settledSince lists transfers that settled at or after since and reached
// the provider, oldest first.
func (s *store) settledSince(ctx context.Context, since time.Time, limit int) ([]Transfer, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+columns+` FROM transfers.transfers
		 WHERE status IN ('successful', 'failed', 'reversed') AND updated_at >= $1 AND sent_at IS NOT NULL
		 ORDER BY updated_at, id LIMIT $2`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("settled transfers: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Transfer, error) { return scan(r) })
	if err != nil {
		return nil, fmt.Errorf("settled transfers: %w", err)
	}
	return out, nil
}

package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type store struct {
	db database.Querier
}

const runColumns = `id, trigger, started_by, status, started_at, finished_at, found, opened, cleared, error`

func scanRun(row pgx.Row) (run, error) {
	var r run
	err := row.Scan(&r.ID, &r.Trigger, &r.StartedBy, &r.Status, &r.StartedAt, &r.FinishedAt, &r.Found, &r.Opened, &r.Cleared, &r.Error)
	return r, err
}

const findingColumns = `id, check_name, kind, entity_type, entity_id, expected, actual, detail, first_seen_at, last_seen_at, resolved_at`

func scanFinding(row pgx.Row) (finding, error) {
	var f finding
	err := row.Scan(&f.ID, &f.Check, &f.Kind, &f.EntityType, &f.EntityID, &f.Expected, &f.Actual, &f.Detail, &f.FirstSeen,
		&f.LastSeen, &f.ResolvedAt)
	return f, err
}

// abandon fails runs still marked running since before cutoff: their
// process stopped partway, and they would block every later run.
func (s *store) abandon(ctx context.Context, cutoff, now time.Time) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE reconciliation.runs SET status = 'failed', finished_at = $2, error = 'stopped before finishing'
		 WHERE status = 'running' AND started_at < $1`, cutoff, now)
	if err != nil {
		return fmt.Errorf("abandon runs: %w", err)
	}
	return nil
}

// start records a running run, or ErrReconciliationRunning while another
// is.
func (s *store) start(ctx context.Context, r run) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO reconciliation.runs (id, trigger, started_by, status, started_at) VALUES ($1, $2, $3, 'running', $4)`,
		r.ID, r.Trigger, r.StartedBy, r.StartedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgerrcode.UniqueViolation {
		return contracts.ErrReconciliationRunning
	}
	if err != nil {
		return fmt.Errorf("start run: %w", err)
	}
	return nil
}

func (s *store) finish(ctx context.Context, r run) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE reconciliation.runs SET status = $2, finished_at = $3, found = $4, opened = $5, cleared = $6, error = $7
		 WHERE id = $1 AND status = 'running'`, r.ID, r.Status, r.FinishedAt, r.Found, r.Opened, r.Cleared, r.Error)
	if err != nil {
		return fmt.Errorf("finish run: %w", err)
	}
	return nil
}

// due reports whether a scheduled run should start: no run has finished
// well or is running in the last interval, and none failed in the last
// retry window.
func (s *store) due(ctx context.Context, now time.Time, interval, retry time.Duration) (bool, error) {
	var busy bool
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM reconciliation.runs
		                WHERE (status <> 'failed' AND started_at > $1) OR (status = 'failed' AND started_at > $2))`,
		now.Add(-interval), now.Add(-retry)).Scan(&busy)
	if err != nil {
		return false, fmt.Errorf("reconciliation due: %w", err)
	}
	return !busy, nil
}

// see records a disagreement this run found. It returns the finding and
// whether it is new: one already open is only brought up to date.
func (s *store) see(ctx context.Context, runID, id uuid.UUID, check string, x contracts.ReconciliationFinding, at time.Time) (finding, bool, error) {
	q := database.FromContext(ctx, s.db)
	f, err := scanFinding(q.QueryRow(ctx, `
		UPDATE reconciliation.findings
		   SET last_run_id = $3, last_seen_at = $4, expected = $5, actual = $6, detail = $7
		 WHERE kind = $1 AND entity_id = $2 AND resolved_at IS NULL
		RETURNING `+findingColumns, x.Kind, x.EntityID, runID, at, x.Expected, x.Actual, x.Detail))
	if err == nil {
		return f, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return finding{}, false, fmt.Errorf("update finding: %w", err)
	}
	f, err = scanFinding(q.QueryRow(ctx, `
		INSERT INTO reconciliation.findings (id, check_name, kind, entity_type, entity_id, expected, actual, detail,
		       first_run_id, last_run_id, first_seen_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9, $10, $10)
		RETURNING `+findingColumns, id, check, x.Kind, x.EntityType, x.EntityID, x.Expected, x.Actual, x.Detail, runID, at))
	if err != nil {
		return finding{}, false, fmt.Errorf("insert finding: %w", err)
	}
	return f, true, nil
}

// clear resolves the open findings of the given checks that this run
// didn't find again.
func (s *store) clear(ctx context.Context, runID uuid.UUID, checks []string, at time.Time) ([]finding, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		UPDATE reconciliation.findings SET resolved_at = $3, resolved_run_id = $1
		 WHERE resolved_at IS NULL AND last_run_id <> $1 AND check_name = ANY($2)
		RETURNING `+findingColumns, runID, checks, at)
	if err != nil {
		return nil, fmt.Errorf("clear findings: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (finding, error) { return scanFinding(row) })
	if err != nil {
		return nil, fmt.Errorf("clear findings: %w", err)
	}
	return out, nil
}

func (s *store) recentRuns(ctx context.Context, limit int) ([]run, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+runColumns+` FROM reconciliation.runs ORDER BY started_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("recent runs: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (run, error) { return scanRun(row) })
	if err != nil {
		return nil, fmt.Errorf("recent runs: %w", err)
	}
	return out, nil
}

func (s *store) open(ctx context.Context, limit int) ([]finding, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+findingColumns+` FROM reconciliation.findings WHERE resolved_at IS NULL
		 ORDER BY first_seen_at, id LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("open findings: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (finding, error) { return scanFinding(row) })
	if err != nil {
		return nil, fmt.Errorf("open findings: %w", err)
	}
	return out, nil
}

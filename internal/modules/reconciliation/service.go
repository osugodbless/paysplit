package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	// interval is how often the scheduled run happens.
	interval = 24 * time.Hour
	// retryAfter is how soon a failed scheduled run is tried again.
	retryAfter = time.Hour
	// stale is how long a run may stay running before it is taken as
	// stopped.
	stale = time.Hour
	// shown bounds the runs and findings returned to admins.
	shownRuns     = 10
	shownFindings = 100
	maxErrorText  = 500
)

type Service struct {
	store   *store
	uow     contracts.UnitOfWork
	checks  []contracts.ReconciliationCheck
	auditor contracts.Auditor
	clock   contracts.Clock
	ids     contracts.IDGenerator
	log     *slog.Logger
}

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

// Run runs every check once and records what they found. An admin starts
// a manual run; the worker a scheduled one. Only one runs at a time:
// another start gets ErrReconciliationRunning. A check that errors fails
// the run, but its findings so far are kept open, never cleared.
func (s *Service) Run(ctx context.Context, trigger string, admin *uuid.UUID) (contracts.ReconciliationRunResponse, error) {
	now := s.now()
	if err := s.store.abandon(ctx, now.Add(-stale), now); err != nil {
		return contracts.ReconciliationRunResponse{}, err
	}
	id, err := s.ids()
	if err != nil {
		return contracts.ReconciliationRunResponse{}, fmt.Errorf("reconciliation run id: %w", err)
	}
	r := run{ID: id, Trigger: trigger, StartedBy: admin, Status: statusRunning, StartedAt: now}
	if err := s.store.start(ctx, r); err != nil {
		return contracts.ReconciliationRunResponse{}, err
	}

	type result struct {
		check    string
		findings []contracts.ReconciliationFinding
	}
	var results []result
	var failed []string
	for _, c := range s.checks {
		found, err := c.Check(ctx)
		if err != nil {
			s.log.ErrorContext(ctx, "reconciliation check", "run_id", r.ID, "check", c.Name(), "error", err)
			failed = append(failed, c.Name()+": "+err.Error())
			continue
		}
		results = append(results, result{c.Name(), found})
	}

	err = s.uow.Do(ctx, func(ctx context.Context) error {
		at := s.now()
		r.Found, r.Opened, r.Cleared = 0, 0, 0
		var passed []string
		for _, res := range results {
			passed = append(passed, res.check)
			seen := map[string]bool{}
			for _, x := range res.findings {
				key := x.Kind + "/" + x.EntityID.String()
				if seen[key] {
					continue
				}
				seen[key] = true
				r.Found++
				fid, err := s.ids()
				if err != nil {
					return fmt.Errorf("finding id: %w", err)
				}
				f, isNew, err := s.store.see(ctx, r.ID, fid, res.check, x, at)
				if err != nil {
					return err
				}
				if isNew {
					r.Opened++
					if err := s.audit(ctx, r, "reconciliation.mismatch_found", f); err != nil {
						return err
					}
				}
			}
		}
		cleared, err := s.store.clear(ctx, r.ID, passed, at)
		if err != nil {
			return err
		}
		for _, f := range cleared {
			if err := s.audit(ctx, r, "reconciliation.mismatch_cleared", f); err != nil {
				return err
			}
		}
		r.Cleared = len(cleared)
		r.FinishedAt = &at
		switch {
		case len(failed) > 0:
			r.Status, r.Error = statusFailed, truncate(strings.Join(failed, "; "))
		case r.Found > 0:
			r.Status = statusFindings
		default:
			r.Status = statusClean
		}
		if err := s.store.finish(ctx, r); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: actor(r), ActorID: actorID(r), Action: "reconciliation.ran",
			EntityType: "reconciliation_run", EntityID: r.ID, Metadata: map[string]string{"trigger": r.Trigger, "status": r.Status,
				"found": strconv.Itoa(r.Found), "new": strconv.Itoa(r.Opened), "cleared": strconv.Itoa(r.Cleared)}})
	})
	if err != nil {
		s.giveUp(ctx, r, err)
		return contracts.ReconciliationRunResponse{}, fmt.Errorf("reconciliation run: %w", err)
	}
	if r.Found > 0 {
		s.log.WarnContext(ctx, "reconciliation found disagreements", "run_id", r.ID, "found", r.Found, "new", r.Opened)
	} else {
		s.log.InfoContext(ctx, "reconciliation clean", "run_id", r.ID, "status", r.Status, "cleared", r.Cleared)
	}
	return r.response(), nil
}

// giveUp marks a run failed when recording its results failed, so it
// doesn't block the next one for an hour.
func (s *Service) giveUp(ctx context.Context, r run, cause error) {
	at := s.now()
	r.Status, r.FinishedAt, r.Error = statusFailed, &at, truncate("recording results: "+cause.Error())
	r.Found, r.Opened, r.Cleared = 0, 0, 0
	if err := s.store.finish(context.WithoutCancel(ctx), r); err != nil {
		s.log.ErrorContext(ctx, "mark reconciliation run failed", "run_id", r.ID, "error", errors.Join(cause, err))
	}
}

func (s *Service) audit(ctx context.Context, r run, action string, f finding) error {
	return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: actor(r), ActorID: actorID(r), Action: action,
		EntityType: "reconciliation_finding", EntityID: f.ID, Metadata: map[string]string{"run_id": r.ID.String(),
			"check": f.Check, "kind": f.Kind, "entity_type": f.EntityType, "entity_id": f.EntityID.String(),
			"expected": strconv.FormatInt(f.Expected, 10), "actual": strconv.FormatInt(f.Actual, 10)}})
}

func actor(r run) contracts.ActorType {
	if r.StartedBy != nil {
		return contracts.ActorAdmin
	}
	return contracts.ActorSystem
}

func actorID(r run) uuid.UUID {
	if r.StartedBy != nil {
		return *r.StartedBy
	}
	return uuid.Nil
}

func truncate(s string) string {
	if len(s) <= maxErrorText {
		return s
	}
	return strings.ToValidUTF8(s[:maxErrorText-3], "") + "..."
}

// Overview is the newest runs and the open findings, for admins.
func (s *Service) Overview(ctx context.Context) (contracts.ReconciliationResponse, error) {
	runs, err := s.store.recentRuns(ctx, shownRuns)
	if err != nil {
		return contracts.ReconciliationResponse{}, err
	}
	open, err := s.store.open(ctx, shownFindings)
	if err != nil {
		return contracts.ReconciliationResponse{}, err
	}
	out := contracts.ReconciliationResponse{Runs: make([]contracts.ReconciliationRunResponse, 0, len(runs)),
		OpenFindings: make([]contracts.ReconciliationFindingResponse, 0, len(open))}
	for _, r := range runs {
		out.Runs = append(out.Runs, r.response())
	}
	for _, f := range open {
		out.OpenFindings = append(out.OpenFindings, f.response())
	}
	return out, nil
}

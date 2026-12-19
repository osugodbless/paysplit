package reconciliation

import (
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	triggerScheduled = "scheduled"
	triggerManual    = "manual"

	statusRunning  = "running"
	statusClean    = "clean"
	statusFindings = "findings"
	statusFailed   = "failed"
)

type run struct {
	ID         uuid.UUID
	Trigger    string
	StartedBy  *uuid.UUID
	Status     string
	StartedAt  time.Time
	FinishedAt *time.Time
	Found      int
	Opened     int
	Cleared    int
	Error      string
}

func (r run) response() contracts.ReconciliationRunResponse {
	out := contracts.ReconciliationRunResponse{ID: r.ID, Trigger: r.Trigger, Status: r.Status, StartedAt: r.StartedAt.UTC(),
		Found: r.Found, New: r.Opened, Cleared: r.Cleared, Error: r.Error}
	if r.FinishedAt != nil {
		out.FinishedAt = new(r.FinishedAt.UTC())
	}
	return out
}

type finding struct {
	ID         uuid.UUID
	Check      string
	Kind       string
	EntityType string
	EntityID   uuid.UUID
	Expected   int64
	Actual     int64
	Detail     string
	FirstSeen  time.Time
	LastSeen   time.Time
	ResolvedAt *time.Time
}

func (f finding) response() contracts.ReconciliationFindingResponse {
	out := contracts.ReconciliationFindingResponse{ID: f.ID, Check: f.Check, Kind: f.Kind, EntityType: f.EntityType,
		EntityID: f.EntityID, Expected: f.Expected, Actual: f.Actual, Detail: f.Detail, FirstSeenAt: f.FirstSeen.UTC(),
		LastSeenAt: f.LastSeen.UTC()}
	if f.ResolvedAt != nil {
		out.ResolvedAt = new(f.ResolvedAt.UTC())
	}
	return out
}

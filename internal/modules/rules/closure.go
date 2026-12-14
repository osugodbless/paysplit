package rules

import (
	"context"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// OnAccountClosed pauses the user's active rules under their lock, so a
// split that already holds them finishes first and none runs after. The
// rules are kept, paused, for the records.
func (s *Service) OnAccountClosed(ctx context.Context, c contracts.AccountClosure) error {
	if err := s.store.lockUser(ctx, c.UserID); err != nil {
		return err
	}
	paused, err := s.store.pauseActive(ctx, c.UserID, c.At.UTC().Truncate(time.Microsecond))
	if err != nil {
		return err
	}
	for _, id := range paused {
		if err := s.auditor.Record(ctx, contracts.AuditEvent{ActorType: c.ActorType, ActorID: c.ActorID,
			Action: pause.action, EntityType: "split_rule", EntityID: id, Metadata: map[string]string{
				"from": string(contracts.RuleActive), "to": string(contracts.RulePaused), "reason": "account_closed"}}); err != nil {
			return err
		}
	}
	return nil
}

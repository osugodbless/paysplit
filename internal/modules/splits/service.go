package splits

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	journalKind = "split_allocation"
	holdKind    = "payout_hold"
	// payoutReason goes with a transfer whose beneficiary has no narration.
	payoutReason = "Salary split"
	// runTimeout bounds an automatic run started by a new income.
	runTimeout = 15 * time.Second
)

type Service struct {
	store         *store
	uow           contracts.UnitOfWork
	ledger        contracts.Ledger
	incomes       contracts.SalaryIncomes
	rules         contracts.RuleLocker
	wallets       contracts.Wallets
	beneficiaries contracts.Beneficiaries
	payouts       contracts.Payouts
	statuses      contracts.PayoutStatuses
	notifier      contracts.Notifier
	history       contracts.TransactionRecorder
	eligibility   contracts.Eligibility
	allocate      contracts.Allocator
	auditor       contracts.Auditor
	clock         contracts.Clock
	ids           contracts.IDGenerator
	log           *slog.Logger
}

// OnIncomeReceived splits a new income by the user's active rules. Without
// verification or an active rule the income stays unsplit, for a later
// manual run.
func (s *Service) OnIncomeReceived(ctx context.Context, in contracts.SalaryIncome) {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	r, err := s.Run(ctx, in.UserID, in.ID, TriggerAutomatic)
	switch {
	case errors.Is(err, contracts.ErrKYCRequired):
		s.log.InfoContext(ctx, "salary income left unsplit", "income_id", in.ID, "reason", "kyc_required")
	case errors.Is(err, contracts.ErrNoActiveRules):
		s.log.InfoContext(ctx, "salary income left unsplit", "income_id", in.ID, "reason", "no_active_rules")
	case err != nil:
		s.log.ErrorContext(ctx, "split salary income", "income_id", in.ID, "error", err)
	default:
		s.log.InfoContext(ctx, "salary income split", "income_id", in.ID, "run_id", r.ID, "status", r.Status)
	}
}

// Run shares out one of the user's incomes by their active rules, all or
// nothing. Percentages are of the income; the run spends at most the
// income, and never more than the salary account holds. Wallets are paid
// at once; beneficiary money moves to the user's payout hold until its
// transfer settles. An income already split returns its run, or to a
// manual run ErrIncomeAlreadySplit.
func (s *Service) Run(ctx context.Context, userID, incomeID uuid.UUID, trigger Trigger) (Run, error) {
	var out Run
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, userID); err != nil {
			return err
		}
		if done, err := s.store.runByIncome(ctx, incomeID); err != nil || done != nil {
			if done != nil && done.UserID != userID {
				return contracts.ErrSalaryIncomeNotFound
			}
			if done != nil && trigger == TriggerManual {
				return contracts.ErrIncomeAlreadySplit
			}
			if done != nil {
				out = *done
			}
			return err
		}
		if err := s.eligibility.RequireFinancial(ctx, userID); err != nil {
			return err
		}
		in, err := s.incomes.LockIncome(ctx, userID, incomeID)
		if err != nil {
			return err
		}
		if in.Split {
			return contracts.ErrIncomeAlreadySplit
		}
		rules, err := s.rules.LockActiveRules(ctx, userID)
		if err != nil {
			return err
		}
		if len(rules) == 0 {
			return contracts.ErrNoActiveRules
		}
		salary, err := s.ledger.Account(ctx, in.SalaryLedgerAccountID)
		if err != nil {
			return fmt.Errorf("salary ledger account: %w", err)
		}
		out, err = s.execute(ctx, in, salary.Balance, rules, trigger)
		return err
	})
	if err != nil {
		return Run{}, fmt.Errorf("split run: %w", err)
	}
	return out, nil
}

func (s *Service) execute(ctx context.Context, in contracts.SplitIncome, balance int64, rules []contracts.RuleResponse, trigger Trigger) (Run, error) {
	available := min(in.Income.Amount, max(balance, 0))
	plan, err := s.allocate(in.Income.Amount, available, allocationRules(rules))
	if err != nil {
		return Run{}, err
	}
	if len(plan.Allocations) != len(rules) {
		return Run{}, fmt.Errorf("allocator planned %d rules of %d", len(plan.Allocations), len(rules))
	}
	runID, err := s.ids()
	if err != nil {
		return Run{}, fmt.Errorf("run id: %w", err)
	}
	now := s.now()
	r := Run{ID: runID, UserID: in.Income.UserID, IncomeID: in.Income.ID, Trigger: trigger, Base: in.Income.Amount,
		Available: available, CreatedAt: now, UpdatedAt: now}
	entries := []contracts.PostEntry{{AccountID: in.SalaryLedgerAccountID}}
	for i, rule := range rules {
		it, entry, err := s.item(ctx, r, i, rule, plan.Allocations[i])
		if err != nil {
			return Run{}, err
		}
		r.Items = append(r.Items, it)
		switch {
		case entry != nil:
			entries = append(entries, *entry)
			r.ToWallets += it.Actual
		case it.Status == ItemPending:
			r.ToBeneficiaries += it.Actual
		}
	}
	moved := r.ToWallets + r.ToBeneficiaries
	if moved != plan.Allocated || moved > available {
		return Run{}, fmt.Errorf("split moves %d of %d available, plan says %d", moved, available, plan.Allocated)
	}
	r.Remainder = r.Base - moved
	r.Status = rollUp(r.Items)
	if moved > 0 {
		if r.ToBeneficiaries > 0 {
			hold, err := s.hold(ctx, r.UserID, now)
			if err != nil {
				return Run{}, err
			}
			entries = append(entries, contracts.PostEntry{AccountID: hold, Amount: r.ToBeneficiaries})
		}
		entries[0].Amount = -moved
		j, err := s.ledger.Post(ctx, contracts.PostJournal{Reference: "split:" + r.IncomeID.String(), Kind: journalKind,
			Description: "Salary split", Metadata: map[string]string{"run_id": r.ID.String(), "income_id": r.IncomeID.String()},
			Entries: entries})
		if err != nil {
			return Run{}, err
		}
		r.JournalID = &j.ID
	}
	if err := s.store.insertRun(ctx, r); err != nil {
		return Run{}, err
	}
	if err := s.recordAllocations(ctx, r); err != nil {
		return Run{}, err
	}
	for _, it := range r.Items {
		if it.payout != nil {
			if err := s.payouts.Queue(ctx, *it.payout); err != nil {
				return Run{}, fmt.Errorf("queue payout for item %s: %w", it.ID, err)
			}
		}
	}
	if err := s.incomes.MarkSplit(ctx, r.IncomeID); err != nil {
		return Run{}, err
	}
	if err := s.noticeRun(ctx, r); err != nil {
		return Run{}, err
	}
	return r, s.audit(ctx, r)
}

// item records one rule's outcome as it was, and the ledger entry paying a
// wallet. A beneficiary's amount is added to the payout hold entry.
func (s *Service) item(ctx context.Context, r Run, i int, rule contracts.RuleResponse, a contracts.Allocation) (Item, *contracts.PostEntry, error) {
	if a.RuleID != rule.ID {
		return Item{}, nil, fmt.Errorf("allocator reordered rule %s", rule.ID)
	}
	id, err := s.ids()
	if err != nil {
		return Item{}, nil, fmt.Errorf("run item id: %w", err)
	}
	it := Item{ID: id, RunID: r.ID, Position: i + 1, RuleID: rule.ID, RuleName: rule.Name,
		DestinationType: rule.Destination.Type, DestinationID: rule.Destination.ID, Method: rule.Method,
		Amount: rule.Amount, BasisPoints: rule.BasisPoints, Priority: rule.Priority, Requested: a.Requested,
		Available: a.Available, CreatedAt: r.CreatedAt, UpdatedAt: r.CreatedAt}
	var entry *contracts.PostEntry
	switch rule.Destination.Type {
	case contracts.RuleToWallet:
		w, err := s.wallets.Get(ctx, r.UserID, rule.Destination.ID)
		if err != nil {
			return Item{}, nil, fmt.Errorf("wallet of rule %s: %w", rule.ID, err)
		}
		it.DestinationName, it.category, it.walletAccount = w.Name, w.Category, w.LedgerAccountID
		if a.Outcome == contracts.AllocationAllocated {
			entry = &contracts.PostEntry{AccountID: w.LedgerAccountID, Amount: a.Amount}
		}
	case contracts.RuleToBeneficiary:
		b, err := s.beneficiaries.Get(ctx, r.UserID, rule.Destination.ID)
		if err != nil {
			return Item{}, nil, fmt.Errorf("beneficiary of rule %s: %w", rule.ID, err)
		}
		it.DestinationName = b.Name
		if a.Outcome == contracts.AllocationAllocated {
			reason := b.Narration
			if reason == "" {
				reason = payoutReason
			}
			it.payout = &contracts.PayoutRequest{UserID: r.UserID, RunID: r.ID, ItemID: it.ID, BeneficiaryID: b.ID,
				BeneficiaryName: b.Name, Category: b.Category, RuleName: rule.Name, RecipientCode: b.RecipientCode, Amount: a.Amount, Reason: reason}
		}
	default:
		return Item{}, nil, fmt.Errorf("rule %s pays an unknown destination %q", rule.ID, rule.Destination.Type)
	}
	switch a.Outcome {
	case contracts.AllocationAllocated:
		it.Actual, it.Status = a.Amount, ItemSuccessful
		if rule.Destination.Type == contracts.RuleToBeneficiary {
			it.Status = ItemPending
		}
	case contracts.AllocationSkippedInsufficientFunds:
		it.Status, it.SkipReason = ItemSkipped, new(SkipInsufficientFunds)
	case contracts.AllocationSkippedZeroAmount:
		it.Status, it.SkipReason = ItemSkipped, new(SkipZeroAmount)
	default:
		return Item{}, nil, fmt.Errorf("rule %s: unknown outcome %q", rule.ID, a.Outcome)
	}
	return it, entry, nil
}

// hold returns the user's payout hold ledger account, opening it the first
// time a beneficiary is paid.
func (s *Service) hold(ctx context.Context, userID uuid.UUID, now time.Time) (uuid.UUID, error) {
	id, err := s.store.holdAccount(ctx, userID)
	if err != nil || id != uuid.Nil {
		return id, err
	}
	a, err := s.ledger.OpenAccount(ctx, contracts.OpenAccountInput{OwnerID: userID, Kind: holdKind, Name: "Payouts in progress"})
	if err != nil {
		return uuid.Nil, fmt.Errorf("open payout hold account: %w", err)
	}
	return a.ID, s.store.insertHold(ctx, userID, a.ID, now)
}

func (s *Service) audit(ctx context.Context, r Run) error {
	actor, actorID := contracts.ActorSystem, uuid.Nil
	if r.Trigger == TriggerManual {
		actor, actorID = contracts.ActorUser, r.UserID
	}
	return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: actor, ActorID: actorID, Action: "split.executed",
		EntityType: "split_run", EntityID: r.ID, Metadata: map[string]string{
			"user_id": r.UserID.String(), "income_id": r.IncomeID.String(), "trigger": string(r.Trigger),
			"status": string(r.Status), "to_wallets": strconv.FormatInt(r.ToWallets, 10),
			"to_beneficiaries": strconv.FormatInt(r.ToBeneficiaries, 10), "remainder": strconv.FormatInt(r.Remainder, 10)}})
}

func allocationRules(rules []contracts.RuleResponse) []contracts.AllocationRule {
	out := make([]contracts.AllocationRule, len(rules))
	for i, r := range rules {
		out[i] = contracts.AllocationRule{RuleID: r.ID, Method: r.Method}
		if r.Amount != nil {
			out[i].Amount = *r.Amount
		}
		if r.BasisPoints != nil {
			out[i].BasisPoints = int64(*r.BasisPoints)
		}
	}
	return out
}

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

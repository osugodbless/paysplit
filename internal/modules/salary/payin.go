package salary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// PayinEvent is the provider event a pay-in arrives as.
const PayinEvent = "charge.success"

const journalKind = "salary_received"

var errUnknownAccount = fmt.Errorf("%w: the payment's customer has no active salary account", contracts.ErrNotFound)

type income struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	Reference     string
	TransactionID int64
	Amount        int64
	Currency      string
	Channel       string
	PaidAt        time.Time
	JournalID     uuid.UUID
	CreatedAt     time.Time
}

// HandleWebhook records a salary pay-in. Only the reference is read from
// the event: the payment itself comes from the provider, and is recorded
// once per reference however often it is delivered.
func (s *Service) HandleWebhook(ctx context.Context, e contracts.WebhookEvent) error {
	var body struct {
		Data struct {
			Reference string `json:"reference"`
		} `json:"data"`
	}
	if err := json.Unmarshal(e.Payload, &body); err != nil {
		return fmt.Errorf("salary pay-in: %w: %w", contracts.ErrInvalidInput, err)
	}
	ref := body.Data.Reference
	if ref == "" || len(ref) > 100 {
		return fmt.Errorf("salary pay-in: %w: no usable reference", contracts.ErrInvalidInput)
	}
	if done, err := s.store.hasIncome(ctx, ref); err != nil || done {
		return err
	}
	t, err := s.payments.VerifyTransaction(ctx, ref)
	if err != nil {
		return fmt.Errorf("salary pay-in: %w", err)
	}
	if err := confirmed(t, ref); err != nil {
		return fmt.Errorf("salary pay-in: %w", err)
	}
	a, err := s.store.byCustomer(ctx, t.CustomerCode)
	if err != nil {
		return fmt.Errorf("salary pay-in: %w", err)
	}
	return s.receive(ctx, a, t)
}

// confirmed checks that the provider reports money received in naira.
func confirmed(t contracts.Transaction, ref string) error {
	switch {
	case t.Reference != ref:
		return errors.New("the provider answered for another reference")
	case t.Status != contracts.TransactionSucceeded:
		return fmt.Errorf("%w: payment status is %q", contracts.ErrBusinessRule, t.Status)
	case t.Currency != "NGN":
		return fmt.Errorf("%w: payment currency is %q", contracts.ErrBusinessRule, t.Currency)
	case t.Amount <= 0:
		return fmt.Errorf("%w: payment amount is %d", contracts.ErrBusinessRule, t.Amount)
	case t.CustomerCode == "":
		return fmt.Errorf("%w: payment has no customer", contracts.ErrBusinessRule)
	}
	return nil
}

// receive records the income, credits the salary ledger account from
// external funding and tells the user, all or nothing. The user's lock and
// the unique reference make a concurrent delivery a no-op.
func (s *Service) receive(ctx context.Context, a account, t contracts.Transaction) error {
	var (
		recorded *income
		closed   bool
	)
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		recorded = nil
		if err := s.store.lockUser(ctx, a.UserID); err != nil {
			return err
		}
		if done, err := s.store.hasIncome(ctx, t.Reference); err != nil || done {
			return err
		}
		cur, err := s.store.get(ctx, a.UserID)
		if err != nil {
			return err
		}
		closed = cur.Status == contracts.SalaryAccountClosed
		funding, err := s.ledger.SystemAccount(ctx, contracts.AccountExternalFunding)
		if err != nil {
			return err
		}
		j, err := s.ledger.Post(ctx, contracts.PostJournal{Reference: "salary:" + t.Reference, Kind: journalKind,
			Description: "Salary received", Metadata: map[string]string{"provider_reference": t.Reference},
			Entries: []contracts.PostEntry{{AccountID: funding.ID, Amount: -t.Amount}, {AccountID: *a.LedgerID, Amount: t.Amount}}})
		if err != nil {
			return err
		}
		id, err := s.ids()
		if err != nil {
			return fmt.Errorf("income id: %w", err)
		}
		now := s.now()
		paidAt := now
		if t.PaidAt != nil {
			paidAt = t.PaidAt.UTC()
		}
		in := income{ID: id, UserID: a.UserID, Reference: t.Reference, TransactionID: t.ProviderID, Amount: t.Amount,
			Currency: t.Currency, Channel: t.Channel, PaidAt: paidAt, JournalID: j.ID, CreatedAt: now}
		if err := s.store.insertIncome(ctx, in); err != nil {
			return err
		}
		recorded = &in
		if err := s.history.Record(ctx, contracts.HistoryEntry{UserID: a.UserID, Source: contracts.SourceSalaryIncome,
			SourceID: id, Type: contracts.TransactionSalaryReceived, Status: contracts.TransactionSuccessful, Amount: t.Amount,
			Reference: t.Reference, Description: "Salary received", SourceName: "Salary pay-in",
			DestinationType: contracts.DestinationSalaryAccount, DestinationName: "Salary account", OccurredAt: paidAt,
			ProviderReference: strconv.FormatInt(t.ProviderID, 10),
			Settlement:        contracts.Settlement{JournalID: &j.ID, LedgerAccountID: a.LedgerID}}); err != nil {
			return fmt.Errorf("record salary received: %w", err)
		}
		if err := s.notifier.Notify(ctx, contracts.Notification{UserID: a.UserID, Type: contracts.NotifySalaryReceived,
			EventKey: t.Reference, Data: map[string]string{"amount_kobo": strconv.FormatInt(t.Amount, 10)}}); err != nil {
			return fmt.Errorf("notify salary received: %w", err)
		}
		meta := map[string]string{"user_id": a.UserID.String(), "amount": strconv.FormatInt(t.Amount, 10)}
		if closed {
			meta["account_closed"] = "true"
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorSystem, ActorID: uuid.Nil,
			Action: "salary.received", EntityType: "salary_income", EntityID: id, Metadata: meta})
	})
	if err != nil {
		return fmt.Errorf("salary pay-in: %w", err)
	}
	// Money that reaches a closed account is kept, unsplit, until support
	// settles it.
	if recorded != nil && !closed {
		s.announceIncome(ctx, recorded.contract())
	}
	return nil
}

// announceIncome tells the listeners about an income that has committed.
// They run on a context that outlives the request, as the income does.
func (s *Service) announceIncome(ctx context.Context, in contracts.SalaryIncome) {
	ctx = context.WithoutCancel(ctx)
	for _, l := range s.incomeListeners {
		l.OnIncomeReceived(ctx, in)
	}
}

package salary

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
	ledgerKind = "salary"
	// inFlight is how long a pending attempt is left alone before another
	// may start; the provider call times out well before.
	inFlight = 2 * time.Minute
	// recordTimeout bounds the writes after the provider has answered.
	recordTimeout = 5 * time.Second
)

const (
	reasonRefused     = "We couldn't open your salary account with the details on your profile. Check your name and phone number, then try again."
	reasonUnavailable = "We couldn't open your salary account just now. Try again in a few minutes."
	reasonReopened    = "Your account was reopened. Open your salary account again to get a new account number."
)

type Service struct {
	store       *store
	uow         contracts.UnitOfWork
	ledger      contracts.Ledger
	payments    contracts.PaymentProvider
	closer      contracts.DedicatedAccountCloser
	eligibility contracts.Eligibility
	profiles    contracts.ProfileSource
	auditor     contracts.Auditor
	notifier    contracts.Notifier
	history     contracts.TransactionRecorder
	clock       contracts.Clock
	ids         contracts.IDGenerator
	log         *slog.Logger
	// incomeListeners hear each new income after it commits. Set while
	// wiring, before serving.
	incomeListeners []contracts.IncomeListener
}

// Get shows the user's salary account and what to do next.
func (s *Service) Get(ctx context.Context, userID uuid.UUID) (contracts.SalaryAccountResponse, error) {
	a, err := s.store.get(ctx, userID)
	if err != nil {
		return contracts.SalaryAccountResponse{}, fmt.Errorf("salary: %w", err)
	}
	return s.view(ctx, a)
}

// Open opens the user's salary account at the provider, once they are
// approved. An active account, or an attempt already under way, is
// returned as it is. A failed attempt is kept, with its reason, until the
// next try.
func (s *Service) Open(ctx context.Context, p contracts.Principal) (contracts.SalaryAccountResponse, error) {
	return s.open(ctx, p, contracts.ActorUser)
}

// OnKYCApproved opens the account of a user who was just approved.
func (s *Service) OnKYCApproved(ctx context.Context, userID uuid.UUID) {
	if _, err := s.open(ctx, contracts.Principal{UserID: userID}, contracts.ActorSystem); err != nil {
		s.log.Error("open salary account after approval", "user_id", userID, "error", err)
	}
}

func (s *Service) open(ctx context.Context, p contracts.Principal, actor contracts.ActorType) (contracts.SalaryAccountResponse, error) {
	if err := s.eligibility.RequireFinancial(ctx, p.UserID); err != nil {
		return contracts.SalaryAccountResponse{}, err
	}
	prof, err := s.profiles.Profile(ctx, p)
	if err != nil {
		return contracts.SalaryAccountResponse{}, fmt.Errorf("salary: %w", err)
	}
	if prof.User.Phone == "" {
		return contracts.SalaryAccountResponse{}, contracts.ErrProfileIncomplete
	}
	a, started, err := s.start(ctx, p.UserID)
	if err != nil {
		return contracts.SalaryAccountResponse{}, err
	}
	if !started {
		return s.view(ctx, a)
	}
	da, perr := s.payments.OpenDedicatedAccount(ctx, contracts.DedicatedAccountInput{Email: prof.User.Email,
		FirstName: prof.User.FirstName, LastName: prof.User.LastName, Phone: prof.User.Phone})
	// The provider has been asked: record its answer even if the client
	// has gone.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	if perr != nil {
		s.log.Error("open salary account at the provider", "user_id", p.UserID, "error", perr)
		reason := reasonUnavailable
		if errors.Is(perr, contracts.ErrInvalidInput) {
			reason = reasonRefused
		}
		a, err = s.finish(ctx, p.UserID, actor, nil, func(a account) (account, error) {
			a.Status, a.Reason = contracts.SalaryAccountFailed, reason
			return a, nil
		})
	} else {
		a, err = s.finish(ctx, p.UserID, actor, &da, func(a account) (account, error) {
			// A reopened account keeps its ledger account, and the money in it.
			if a.LedgerID == nil {
				ledgerAccount, err := s.ledger.OpenAccount(ctx, contracts.OpenAccountInput{OwnerID: p.UserID, Kind: ledgerKind,
					Name: "Salary"})
				if err != nil {
					return account{}, err
				}
				a.LedgerID = &ledgerAccount.ID
			}
			a.Status, a.Reason = contracts.SalaryAccountActive, ""
			a.CustomerCode, a.ProviderID = &da.CustomerCode, &da.ProviderID
			a.AccountNumber, a.AccountName, a.BankName = &da.AccountNumber, &da.AccountName, &da.BankName
			return a, nil
		})
	}
	if err != nil {
		return contracts.SalaryAccountResponse{}, err
	}
	return s.view(ctx, a)
}

// start marks an attempt pending under the user's lock and reports
// whether the caller should ask the provider. It doesn't when the account
// is active or another attempt is under way.
func (s *Service) start(ctx context.Context, userID uuid.UUID) (account, bool, error) {
	var a account
	started := false
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, userID); err != nil {
			return err
		}
		var err error
		if a, err = s.store.get(ctx, userID); err != nil {
			return err
		}
		now := s.now()
		if a.Status == contracts.SalaryAccountActive || a.Status == contracts.SalaryAccountClosed ||
			a.Status == contracts.SalaryAccountPending && now.Sub(a.UpdatedAt) < inFlight {
			return nil
		}
		if a.Status == contracts.SalaryAccountNotStarted {
			a.CreatedAt = now
		}
		a.Status, a.Reason, a.UpdatedAt = contracts.SalaryAccountPending, "", now
		a.Attempts++
		started = true
		return s.store.save(ctx, a)
	})
	if err != nil {
		return account{}, false, fmt.Errorf("salary: %w", err)
	}
	return a, started, nil
}

// finish applies the provider's answer under the user's lock. An account
// another attempt has already activated is left as it is. An account that
// closed meanwhile stays closed; an account the provider opened for it is
// recorded on it and queued for deactivation.
func (s *Service) finish(ctx context.Context, userID uuid.UUID, actor contracts.ActorType, opened *contracts.DedicatedAccount,
	fn func(account) (account, error)) (account, error) {
	var a account
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, userID); err != nil {
			return err
		}
		cur, err := s.store.get(ctx, userID)
		if err != nil {
			return err
		}
		if cur.Status == contracts.SalaryAccountActive {
			a = cur
			return nil
		}
		if cur.Status == contracts.SalaryAccountClosed {
			a = cur
			if opened == nil || cur.ProviderID != nil {
				return nil
			}
			now := s.now()
			a.CustomerCode, a.ProviderID, a.AccountNumber = &opened.CustomerCode, &opened.ProviderID, &opened.AccountNumber
			a.AccountName, a.BankName = &opened.AccountName, &opened.BankName
			a.NextDeactivationAt, a.UpdatedAt = &now, now
			return s.store.save(ctx, a)
		}
		if a, err = fn(cur); err != nil {
			return err
		}
		a.UpdatedAt = s.now()
		if err := s.store.save(ctx, a); err != nil {
			return err
		}
		actorID := userID
		if actor == contracts.ActorSystem {
			actorID = uuid.Nil
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: actor, ActorID: actorID,
			Action: "salary_account." + string(a.Status), EntityType: "salary_account", EntityID: userID,
			Metadata: map[string]string{"attempt": strconv.Itoa(a.Attempts)}})
	})
	if err != nil {
		return account{}, fmt.Errorf("salary: %w", err)
	}
	return a, nil
}

func (s *Service) view(ctx context.Context, a account) (contracts.SalaryAccountResponse, error) {
	out := contracts.SalaryAccountResponse{Status: a.Status, Reason: a.Reason}
	if !a.UpdatedAt.IsZero() {
		out.UpdatedAt = &a.UpdatedAt
	}
	step := func(code, msg string) *contracts.KYCNextStep { return &contracts.KYCNextStep{Code: code, Message: msg} }
	switch a.Status {
	case contracts.SalaryAccountActive:
		la, err := s.ledger.Account(ctx, *a.LedgerID)
		if err != nil {
			return contracts.SalaryAccountResponse{}, fmt.Errorf("salary: %w", err)
		}
		out.AccountNumber, out.AccountName, out.BankName, out.Balance = a.AccountNumber, a.AccountName, a.BankName, la.Balance
	case contracts.SalaryAccountClosed:
		out.AccountNumber, out.AccountName, out.BankName = a.AccountNumber, a.AccountName, a.BankName
		if a.LedgerID != nil {
			la, err := s.ledger.Account(ctx, *a.LedgerID)
			if err != nil {
				return contracts.SalaryAccountResponse{}, fmt.Errorf("salary: %w", err)
			}
			out.Balance = la.Balance
		}
	case contracts.SalaryAccountPending:
		out.NextStep = step("wait", "We're opening your salary account. Check back in a minute.")
	case contracts.SalaryAccountFailed:
		out.NextStep = step("retry", a.Reason)
	default:
		el, err := s.eligibility.Eligibility(ctx, a.UserID)
		if err != nil {
			return contracts.SalaryAccountResponse{}, fmt.Errorf("salary: %w", err)
		}
		if el.CanUseFinancialActions {
			out.NextStep = step("open_salary_account", "Open your salary account to share with your employer.")
		} else {
			out.NextStep = step("verify_identity", "Verify your identity to get your salary account.")
		}
	}
	return out, nil
}

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

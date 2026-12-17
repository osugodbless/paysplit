package payins

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const (
	minAmount = 10_000        // ₦100.00
	maxAmount = 1_000_000_000 // ₦10,000,000.00
	listLimit = 50
	// writeTimeout bounds the write after the provider has answered, which
	// must happen even if the admin's request was cancelled.
	writeTimeout = 5 * time.Second
)

type Service struct {
	store       *store
	uow         contracts.UnitOfWork
	profiles    contracts.ProfileSource
	eligibility contracts.Eligibility
	salary      contracts.SalaryAccounts
	kyc         contracts.KYCDirectory
	salaries    contracts.SalaryDirectory
	rules       contracts.RuleReader
	runs        contracts.SplitRunReader
	charges     contracts.TestPayins
	payments    contracts.PaymentProvider
	auditor     contracts.Auditor
	clock       contracts.Clock
	ids         contracts.IDGenerator
	log         *slog.Logger
}

// Eligibility is what an admin reviews before a pay-in: the user, whether
// they can receive one and why not, their salary account and active rules.
func (s *Service) Eligibility(ctx context.Context, userID uuid.UUID) (contracts.PayinEligibilityResponse, error) {
	out, _, err := s.check(ctx, userID)
	return out, err
}

func (s *Service) check(ctx context.Context, userID uuid.UUID) (contracts.PayinEligibilityResponse, string, error) {
	prof, err := s.profiles.Profile(ctx, contracts.Principal{UserID: userID})
	if err != nil {
		return contracts.PayinEligibilityResponse{}, "", fmt.Errorf("pay-in eligibility: %w", err)
	}
	if prof.User.Role != contracts.RoleUser {
		return contracts.PayinEligibilityResponse{}, "", contracts.ErrUserNotFound
	}
	kyc, err := s.eligibility.Eligibility(ctx, userID)
	if err != nil {
		return contracts.PayinEligibilityResponse{}, "", fmt.Errorf("pay-in eligibility: %w", err)
	}
	account, err := s.salary.Account(ctx, userID)
	if err != nil {
		return contracts.PayinEligibilityResponse{}, "", fmt.Errorf("pay-in eligibility: %w", err)
	}
	rules, err := s.rules.ActiveRules(ctx, userID)
	if err != nil {
		return contracts.PayinEligibilityResponse{}, "", fmt.Errorf("pay-in eligibility: %w", err)
	}
	out := contracts.PayinEligibilityResponse{
		User:      contracts.PayinUser{ID: userID, FirstName: prof.User.FirstName, LastName: prof.User.LastName, Email: prof.User.Email},
		KYCStatus: kyc.Status, SalaryAccount: account, ActiveRules: rules, Eligible: true,
	}
	out.Eligible, out.Block = decide(kyc, account.Status)
	return out, prof.User.Email, nil
}

// decide is the pay-in rule: a verified user with an active salary
// account.
func decide(kyc contracts.EligibilityStatus, account contracts.SalaryAccountStatus) (bool, *contracts.PayinBlock) {
	var block *contracts.Error
	switch {
	case !kyc.CanUseFinancialActions:
		block = contracts.ErrPayinKYCRequired
	case account != contracts.SalaryAccountActive:
		block = contracts.ErrPayinNoSalaryAccount
	default:
		return true, nil
	}
	return false, &contracts.PayinBlock{Code: block.Code(), Message: block.Error()}
}

// PayinChecks checks many customers with one lookup in each module.
func (s *Service) PayinChecks(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.PayinCheck, error) {
	kyc, err := s.kyc.Eligibilities(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("pay-in statuses: %w", err)
	}
	accounts, err := s.salaries.AccountStatuses(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("pay-in statuses: %w", err)
	}
	out := make(map[uuid.UUID]contracts.PayinCheck, len(ids))
	for _, id := range ids {
		st := contracts.PayinCheck{KYCStatus: kyc[id].Status, SalaryAccountStatus: accounts[id]}
		st.Eligible, st.Block = decide(kyc[id], accounts[id])
		out[id] = st
	}
	return out, nil
}

// Create starts a test pay-in through the provider. It comes back
// processing: it is confirmed only once the provider's event has been
// verified and the salary account has recorded the income.
func (s *Service) Create(ctx context.Context, admin contracts.Principal, req contracts.CreatePayinRequest) (contracts.PayinResponse, error) {
	v := validator.NewValidator()
	v.Check(req.UserID != uuid.Nil, "user_id", "Choose a user")
	v.Check(req.Amount >= minAmount && req.Amount <= maxAmount, "amount",
		"Amount must be from 10000 (₦100.00) to 1000000000 (₦10,000,000.00) kobo")
	if !v.Valid() {
		return contracts.PayinResponse{}, validator.NewValidatorError(v.Errors)
	}
	el, email, err := s.check(ctx, req.UserID)
	if err != nil {
		return contracts.PayinResponse{}, err
	}
	if !el.Eligible {
		if el.Block.Code == contracts.ErrPayinKYCRequired.Code() {
			return contracts.PayinResponse{}, contracts.ErrPayinKYCRequired
		}
		return contracts.PayinResponse{}, contracts.ErrPayinNoSalaryAccount
	}
	id, err := s.ids()
	if err != nil {
		return contracts.PayinResponse{}, fmt.Errorf("pay-in id: %w", err)
	}
	now := s.now()
	p := payin{ID: id, UserID: req.UserID, AdminID: admin.UserID, Amount: req.Amount, Reference: "payin-" + id.String(),
		Status: statusInitiating, CreatedAt: now, UpdatedAt: now}
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.insert(ctx, p); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorAdmin, ActorID: admin.UserID,
			Action: "payin.initiated", EntityType: "payin", EntityID: id,
			Metadata: map[string]string{"user_id": req.UserID.String(), "amount_kobo": strconv.FormatInt(req.Amount, 10)}})
	})
	if err != nil {
		return contracts.PayinResponse{}, fmt.Errorf("create pay-in: %w", err)
	}

	res, cerr := s.charges.ChargeTestPayin(ctx, contracts.TestPayinInput{Email: email, Amount: p.Amount, Reference: p.Reference})
	p.Status, p.ProviderStatus, p.Reason = outcome(res, cerr)
	if cerr != nil && p.Status != statusFailed {
		s.log.WarnContext(ctx, "test pay-in outcome unknown", "payin_id", id, "error", cerr)
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	p.UpdatedAt = s.now()
	if err := s.store.settle(wctx, p.ID, p.Status, p.ProviderStatus, p.Reason, p.UpdatedAt); err != nil {
		return contracts.PayinResponse{}, fmt.Errorf("create pay-in: %w", err)
	}
	return s.view(ctx, p)
}

// outcome maps the provider's answer to the pay-in's status. An error with
// no contracts kind leaves the charge's fate unknown, so the pay-in stays
// processing and verify settles it later.
func outcome(res contracts.TestPayinResult, err error) (status, providerStatus, reason string) {
	switch {
	case err != nil && contracts.KindOf(err) != nil:
		return statusFailed, "refused", "the payment provider refused the test charge"
	case err != nil:
		return statusProcessing, "unknown", ""
	}
	switch res.Status {
	case contracts.TransactionSucceeded, "pending", "processing", "ongoing", "queued":
		return statusProcessing, res.Status, ""
	case "failed", "abandoned", "reversed":
		return statusFailed, res.Status, "the payment provider declined the test charge"
	default:
		return statusFailed, truncate(res.Status), "the test charge stopped at " + truncate(res.Status) + " and won't be paid"
	}
}

func truncate(s string) string {
	if len(s) > 40 {
		return s[:40]
	}
	return s
}

// Get returns a pay-in. One still waiting for its income is checked with
// the provider first, so a declined charge shows as failed.
// Get returns a pay-in with every rule its split ran, checking a
// processing one with the provider first.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (contracts.PayinDetailResponse, error) {
	out, err := s.current(ctx, id)
	if err != nil {
		return contracts.PayinDetailResponse{}, err
	}
	detail := contracts.PayinDetailResponse{PayinResponse: out, SplitItems: []contracts.SplitItemResponse{}}
	if out.Income == nil {
		return detail, nil
	}
	run, err := s.runs.RunForIncome(ctx, out.Income.ID)
	if err != nil {
		return contracts.PayinDetailResponse{}, fmt.Errorf("pay-in split: %w", err)
	}
	if run != nil {
		detail.Split = &contracts.SplitRunSummary{ID: run.ID, IncomeID: run.IncomeID, Trigger: run.Trigger, Status: run.Status,
			Base: run.Base, Available: run.Available, ToWallets: run.ToWallets, ToBeneficiaries: run.ToBeneficiaries,
			Remainder: run.Remainder, Counts: run.Counts, CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt}
		detail.SplitItems = run.Items
	}
	return detail, nil
}

func (s *Service) current(ctx context.Context, id uuid.UUID) (contracts.PayinResponse, error) {
	p, err := s.store.get(ctx, id)
	if err != nil {
		return contracts.PayinResponse{}, err
	}
	out, err := s.view(ctx, p)
	if err != nil || out.Status != contracts.PayinProcessing {
		return out, err
	}
	tx, verr := s.payments.VerifyTransaction(ctx, p.Reference)
	switch {
	case errors.Is(verr, contracts.ErrPaymentNotFound):
		return out, nil
	case verr != nil:
		s.log.WarnContext(ctx, "verify test pay-in", "payin_id", id, "error", verr)
		return out, nil
	}
	status, providerStatus, reason := outcome(contracts.TestPayinResult{Reference: tx.Reference, Status: tx.Status}, nil)
	if status == p.Status && providerStatus == p.ProviderStatus {
		return out, nil
	}
	p.Status, p.ProviderStatus, p.Reason, p.UpdatedAt = status, providerStatus, reason, s.now()
	if err := s.store.settle(ctx, p.ID, p.Status, p.ProviderStatus, p.Reason, p.UpdatedAt); err != nil {
		return contracts.PayinResponse{}, err
	}
	return s.view(ctx, p)
}

// List returns the newest pay-ins, for one user when userID is set.
func (s *Service) List(ctx context.Context, userID *uuid.UUID) (contracts.PayinListResponse, error) {
	ps, err := s.store.list(ctx, userID, listLimit)
	if err != nil {
		return contracts.PayinListResponse{}, err
	}
	out := contracts.PayinListResponse{Payins: make([]contracts.PayinResponse, 0, len(ps))}
	for _, p := range ps {
		v, err := s.view(ctx, p)
		if err != nil {
			return contracts.PayinListResponse{}, err
		}
		out.Payins = append(out.Payins, v)
	}
	var incomes []uuid.UUID
	for _, p := range out.Payins {
		if p.Income != nil {
			incomes = append(incomes, p.Income.ID)
		}
	}
	if len(incomes) == 0 {
		return out, nil
	}
	runs, err := s.runs.RunsForIncomes(ctx, incomes)
	if err != nil {
		return contracts.PayinListResponse{}, fmt.Errorf("pay-in splits: %w", err)
	}
	for i, p := range out.Payins {
		if p.Income == nil {
			continue
		}
		if run, ok := runs[p.Income.ID]; ok {
			out.Payins[i].Split = &run
		}
	}
	return out, nil
}

// view adds the income: a pay-in is confirmed only once it is recorded.
func (s *Service) view(ctx context.Context, p payin) (contracts.PayinResponse, error) {
	out := contracts.PayinResponse{ID: p.ID, UserID: p.UserID, Amount: p.Amount, Reference: p.Reference,
		ProviderStatus: p.ProviderStatus, Reason: p.Reason, InitiatedBy: p.AdminID, CreatedAt: p.CreatedAt.UTC(),
		UpdatedAt: p.UpdatedAt.UTC(), Status: contracts.PayinProcessing}
	if p.Status == statusFailed {
		out.Status = contracts.PayinFailed
		return out, nil
	}
	income, err := s.salary.IncomeByReference(ctx, p.Reference)
	if err != nil {
		return contracts.PayinResponse{}, fmt.Errorf("pay-in income: %w", err)
	}
	if income != nil {
		out.Status, out.Income = contracts.PayinConfirmed, income
	}
	return out, nil
}

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

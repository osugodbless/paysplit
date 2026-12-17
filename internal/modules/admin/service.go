package admin

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	defaultPage = 20
	maxPage     = 100
	maxSearch   = 100
)

type Service struct {
	customers contracts.CustomerDirectory
	kyc       contracts.KYCDirectory
	salaries  contracts.SalaryDirectory
	accounts  contracts.SalaryAccounts
	payins    contracts.PayinEligibilities
	incomes   contracts.SalaryIncomeDirectory
	runs      contracts.SplitRunReader
	wallets   contracts.WalletLister
	payees    contracts.BeneficiaryLister
	rules     contracts.RuleHistory
}

func (s *Service) Stats(ctx context.Context) (contracts.AdminStatsResponse, error) {
	counts, err := s.customers.CountCustomers(ctx)
	if err != nil {
		return contracts.AdminStatsResponse{}, fmt.Errorf("admin stats: %w", err)
	}
	verified, err := s.kyc.CountApproved(ctx)
	if err != nil {
		return contracts.AdminStatsResponse{}, fmt.Errorf("admin stats: %w", err)
	}
	received, err := s.salaries.Received(ctx)
	if err != nil {
		return contracts.AdminStatsResponse{}, fmt.Errorf("admin stats: %w", err)
	}
	return contracts.AdminStatsResponse{RegisteredUsers: counts.Registered, VerifiedUsers: verified,
		UnverifiedUsers: max(counts.Registered-verified, 0), ClosedUsers: counts.Closed,
		SalaryPaid: received.Amount, SalaryPayments: received.Payments}, nil
}

// List reads one extra customer to know whether another page follows.
func (s *Service) List(ctx context.Context, q contracts.CustomerQuery) (contracts.AdminUserListResponse, error) {
	limit := q.Limit
	q.Limit++
	found, err := s.customers.SearchCustomers(ctx, q)
	if err != nil {
		return contracts.AdminUserListResponse{}, fmt.Errorf("admin users: %w", err)
	}
	out := contracts.AdminUserListResponse{Users: []contracts.AdminUserSummary{}}
	if len(found) > limit {
		found = found[:limit]
		next := found[limit-1].ID
		out.NextBefore = &next
	}
	ids := make([]uuid.UUID, 0, len(found))
	for _, c := range found {
		ids = append(ids, c.ID)
	}
	checks, err := s.payins.PayinChecks(ctx, ids)
	if err != nil {
		return contracts.AdminUserListResponse{}, fmt.Errorf("admin users: %w", err)
	}
	for _, c := range found {
		check := checks[c.ID]
		out.Users = append(out.Users, contracts.AdminUserSummary{ID: c.ID, FirstName: c.FirstName, LastName: c.LastName,
			Email: c.Email, Verified: check.KYCStatus == contracts.KYCApproved, Payin: check, Closed: c.ClosedAt != nil,
			CreatedAt: c.CreatedAt.UTC()})
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (contracts.AdminUserDetail, error) {
	c, err := s.customers.Customer(ctx, id)
	if err != nil {
		return contracts.AdminUserDetail{}, fmt.Errorf("admin user: %w", err)
	}
	ids := []uuid.UUID{id}
	kyc, err := s.kyc.Eligibilities(ctx, ids)
	if err != nil {
		return contracts.AdminUserDetail{}, fmt.Errorf("admin user: %w", err)
	}
	account, err := s.accounts.Account(ctx, id)
	if err != nil {
		return contracts.AdminUserDetail{}, fmt.Errorf("admin user: %w", err)
	}
	checks, err := s.payins.PayinChecks(ctx, ids)
	if err != nil {
		return contracts.AdminUserDetail{}, fmt.Errorf("admin user: %w", err)
	}
	out := contracts.AdminUserDetail{ID: c.ID, FirstName: c.FirstName, LastName: c.LastName, Email: c.Email,
		EmailVerified: c.EmailVerified, CreatedAt: c.CreatedAt.UTC(), ClosedAt: c.ClosedAt, Verification: kyc[id],
		SalaryAccount: account, Payin: checks[id]}
	if c.Phone != "" {
		out.Phone, out.Country = &c.Phone, &c.Country
	}
	if c.SalaryDay > 0 {
		out.SalaryDay = &c.SalaryDay
	}
	return out, nil
}

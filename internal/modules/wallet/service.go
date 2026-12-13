package wallet

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const (
	maxWallets        = 20
	maxNameChars      = 60
	maxDescription    = 280
	ledgerAccountKind = "wallet"
	// maxTarget is ₦10 trillion in kobo, the ledger's largest amount.
	maxTarget = 1_000_000_000_000_000
)

type Service struct {
	store   *store
	uow     contracts.UnitOfWork
	ledger  contracts.Ledger
	auditor contracts.Auditor
	clock   contracts.Clock
	newID   contracts.IDGenerator
	guards  []contracts.WalletGuard
	pending []contracts.WalletPendingSource
	rules   contracts.WalletRuleSource
}

var _ contracts.Wallets = (*Service)(nil)

func (s *Service) Create(ctx context.Context, p contracts.Principal, in contracts.CreateWalletRequest) (contracts.Wallet, error) {
	name, category := strings.TrimSpace(in.Name), strings.ToLower(strings.TrimSpace(in.Category))
	description := strings.TrimSpace(in.Description)
	v := validator.NewValidator()
	checkName(v, name)
	checkCategory(v, category)
	if in.TargetAmount != nil {
		checkTarget(v, *in.TargetAmount)
	}
	checkDescription(v, description)
	if !v.Valid() {
		return contracts.Wallet{}, validator.NewValidatorError(v.Errors)
	}

	var w contracts.Wallet
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, p.UserID); err != nil {
			return err
		}
		n, err := s.store.countLive(ctx, p.UserID)
		if err != nil {
			return err
		}
		if n >= maxWallets {
			return contracts.ErrWalletLimitReached
		}
		id, err := s.newID()
		if err != nil {
			return err
		}
		account, err := s.ledger.OpenAccount(ctx, contracts.OpenAccountInput{OwnerID: p.UserID, Kind: ledgerAccountKind, Name: name})
		if err != nil {
			return err
		}
		now := s.now()
		w = contracts.Wallet{ID: id, UserID: p.UserID, Name: name, Category: category, TargetAmount: in.TargetAmount,
			Description: description, LedgerAccountID: account.ID, CreatedAt: now, UpdatedAt: now}
		if err := s.store.insert(ctx, w); err != nil {
			return err
		}
		return s.audit(ctx, p, "wallet.created", id, nil)
	})
	if err != nil {
		return contracts.Wallet{}, fmt.Errorf("create wallet: %w", err)
	}
	return w, nil
}

func (s *Service) List(ctx context.Context, p contracts.Principal) ([]contracts.Wallet, error) {
	wallets, err := s.store.list(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	for i := range wallets {
		if err := s.withBalance(ctx, &wallets[i]); err != nil {
			return nil, err
		}
	}
	return wallets, nil
}

// ListWallets implements contracts.WalletLister.
func (s *Service) ListWallets(ctx context.Context, userID uuid.UUID) ([]contracts.Wallet, error) {
	return s.List(ctx, contracts.Principal{UserID: userID})
}

// Get implements contracts.Wallets.
func (s *Service) Get(ctx context.Context, userID, walletID uuid.UUID) (contracts.Wallet, error) {
	w, err := s.store.get(ctx, userID, walletID, false)
	if err != nil {
		return w, err
	}
	return w, s.withBalance(ctx, &w)
}

func (s *Service) Update(ctx context.Context, p contracts.Principal, id uuid.UUID, in contracts.UpdateWalletRequest) (contracts.Wallet, error) {
	if in.Name == nil && in.Category == nil && !in.TargetAmount.Set && in.Description == nil {
		return contracts.Wallet{}, validator.NewValidatorError(map[string]string{"body": "Send at least one of name, category, target_amount or description"})
	}
	var w contracts.Wallet
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		var err error
		if w, err = s.store.get(ctx, p.UserID, id, true); err != nil {
			return err
		}
		next := w
		v := validator.NewValidator()
		if in.Name != nil {
			next.Name = strings.TrimSpace(*in.Name)
			checkName(v, next.Name)
		}
		if in.Category != nil {
			next.Category = strings.ToLower(strings.TrimSpace(*in.Category))
			checkCategory(v, next.Category)
		}
		if in.TargetAmount.Set {
			next.TargetAmount = nil
			if !in.TargetAmount.Null {
				target := in.TargetAmount.Value
				checkTarget(v, target)
				next.TargetAmount = &target
			}
		}
		if in.Description != nil {
			next.Description = strings.TrimSpace(*in.Description)
			checkDescription(v, next.Description)
		}
		if !v.Valid() {
			return validator.NewValidatorError(v.Errors)
		}
		changed := changedFields(w, next)
		if len(changed) == 0 {
			return nil
		}
		next.UpdatedAt = s.now()
		if err := s.store.update(ctx, next); err != nil {
			return err
		}
		w = next
		return s.audit(ctx, p, "wallet.updated", id, map[string]string{"fields": strings.Join(changed, ",")})
	})
	if err != nil {
		return contracts.Wallet{}, fmt.Errorf("update wallet: %w", err)
	}
	return w, s.withBalance(ctx, &w)
}

// Delete removes an empty wallet that nothing depends on. Its ledger
// account and history stay.
func (s *Service) Delete(ctx context.Context, p contracts.Principal, id uuid.UUID) error {
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, p.UserID); err != nil {
			return err
		}
		w, err := s.store.get(ctx, p.UserID, id, true)
		if err != nil {
			return err
		}
		if err := s.withBalance(ctx, &w); err != nil {
			return err
		}
		if w.Balance != 0 {
			return contracts.ErrWalletNotEmpty
		}
		for _, g := range s.guards {
			if err := g.CheckWalletDelete(ctx, p.UserID, id); err != nil {
				return err
			}
		}
		if err := s.store.softDelete(ctx, id, s.now()); err != nil {
			return err
		}
		return s.audit(ctx, p, "wallet.deleted", id, nil)
	})
	if err != nil {
		return fmt.Errorf("delete wallet: %w", err)
	}
	return nil
}

// AddDeleteGuard registers a module that can block wallet deletion. Call it
// while wiring, before serving.
func (s *Service) AddDeleteGuard(g contracts.WalletGuard) { s.guards = append(s.guards, g) }

func (s *Service) withBalance(ctx context.Context, w *contracts.Wallet) error {
	a, err := s.ledger.Account(ctx, w.LedgerAccountID)
	if err != nil {
		return fmt.Errorf("wallet balance: %w", err)
	}
	w.Balance = a.Balance
	return nil
}

func (s *Service) audit(ctx context.Context, p contracts.Principal, action string, id uuid.UUID, meta map[string]string) error {
	return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorUser, ActorID: p.UserID, Action: action,
		EntityType: "wallet", EntityID: id, Metadata: meta})
}

func checkName(v *validator.Validator, name string) {
	switch {
	case name == "":
		v.AddError("name", "Wallet name is required")
	case !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl):
		v.AddError("name", "Wallet name contains characters that aren't allowed")
	case utf8.RuneCountInString(name) > maxNameChars:
		v.AddError("name", fmt.Sprintf("Wallet name must be at most %d characters", maxNameChars))
	}
}

func checkCategory(v *validator.Validator, category string) {
	switch {
	case category == "":
		v.AddError("category", "Category is required")
	case !slices.Contains(contracts.WalletCategories, category):
		v.AddError("category", "Category must be one of "+strings.Join(contracts.WalletCategories, ", "))
	}
}

func checkTarget(v *validator.Validator, target int64) {
	v.Check(target > 0 && target <= maxTarget, "target_amount", "Target must be a positive amount in kobo")
}

func checkDescription(v *validator.Validator, d string) {
	switch {
	case !utf8.ValidString(d) || strings.ContainsFunc(d, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }):
		v.AddError("description", "Description contains characters that aren't allowed")
	case utf8.RuneCountInString(d) > maxDescription:
		v.AddError("description", fmt.Sprintf("Description must be at most %d characters", maxDescription))
	}
}

func changedFields(old, next contracts.Wallet) []string {
	var out []string
	if old.Name != next.Name {
		out = append(out, "name")
	}
	if old.Category != next.Category {
		out = append(out, "category")
	}
	if (old.TargetAmount == nil) != (next.TargetAmount == nil) || (old.TargetAmount != nil && *old.TargetAmount != *next.TargetAmount) {
		out = append(out, "target_amount")
	}
	if old.Description != next.Description {
		out = append(out, "description")
	}
	return out
}

func walletResponse(w contracts.Wallet) contracts.WalletResponse {
	return contracts.WalletResponse{ID: w.ID, Name: w.Name, Category: w.Category, TargetAmount: w.TargetAmount,
		Description: w.Description, Balance: w.Balance, CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt}
}

// now is truncated to what PostgreSQL stores, so a response matches the
// row it wrote.
func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

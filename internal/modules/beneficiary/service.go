package beneficiary

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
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
	maxBeneficiaries = 100
	maxNameChars     = 60
	maxNarration     = 100
)

var nubanRX = regexp.MustCompile(`^[0-9]{10}$`)

type Service struct {
	store     *store
	uow       contracts.UnitOfWork
	payments  contracts.PaymentProvider
	auditor   contracts.Auditor
	clock     contracts.Clock
	newID     contracts.IDGenerator
	guards    []contracts.BeneficiaryGuard
	rules     contracts.BeneficiaryRuleSource
	transfers contracts.BeneficiaryTransferSource
	log       *slog.Logger
}

var _ contracts.Beneficiaries = (*Service)(nil)

func (s *Service) Banks(ctx context.Context) ([]contracts.Bank, error) {
	banks, err := s.payments.ListBanks(ctx)
	if err != nil {
		return nil, fmt.Errorf("list banks: %w", err)
	}
	return banks, nil
}

// account is a bank account the payment provider has confirmed.
type account struct {
	bankCode, bankName, number, name string
}

// lookup checks the bank code against the provider's banks, then asks the
// bank for the account name. v collects field errors; a nil account with
// no field error means the provider failed.
func (s *Service) lookup(ctx context.Context, bankCode, number string) (account, error) {
	v := validator.NewValidator()
	v.Check(bankCode != "", "bank_code", "Choose a bank")
	v.Check(nubanRX.MatchString(number), "account_number", "Account number must be 10 digits")
	if !v.Valid() {
		return account{}, validator.NewValidatorError(v.Errors)
	}
	banks, err := s.Banks(ctx)
	if err != nil {
		return account{}, err
	}
	i := slices.IndexFunc(banks, func(b contracts.Bank) bool { return b.Code == bankCode })
	if i < 0 {
		return account{}, validator.NewValidatorError(map[string]string{"bank_code": "This bank isn't supported for transfers; choose another"})
	}
	resolved, err := s.payments.ResolveAccount(ctx, number, bankCode)
	if err != nil {
		return account{}, fmt.Errorf("resolve account: %w", err)
	}
	return account{bankCode: bankCode, bankName: banks[i].Name, number: number, name: strings.TrimSpace(resolved.AccountName)}, nil
}

// Resolve shows the user the name on an account before they save it.
func (s *Service) Resolve(ctx context.Context, in contracts.ResolveAccountRequest) (contracts.ResolveAccountResponse, error) {
	a, err := s.lookup(ctx, strings.TrimSpace(in.BankCode), strings.TrimSpace(in.AccountNumber))
	if err != nil {
		return contracts.ResolveAccountResponse{}, err
	}
	return contracts.ResolveAccountResponse{BankCode: a.bankCode, BankName: a.bankName, AccountNumber: mask(a.number), AccountName: a.name}, nil
}

// Create confirms the account with the bank, registers it as a transfer
// recipient and saves it. No money moves.
func (s *Service) Create(ctx context.Context, p contracts.Principal, in contracts.CreateBeneficiaryRequest) (contracts.Beneficiary, error) {
	name, category := strings.TrimSpace(in.Name), strings.ToLower(strings.TrimSpace(in.Category))
	narration := strings.TrimSpace(in.Narration)
	bankCode, number := strings.TrimSpace(in.BankCode), strings.TrimSpace(in.AccountNumber)
	v := validator.NewValidator()
	checkName(v, name)
	checkCategory(v, category)
	checkNarration(v, narration)
	v.Check(bankCode != "", "bank_code", "Choose a bank")
	v.Check(nubanRX.MatchString(number), "account_number", "Account number must be 10 digits")
	if !v.Valid() {
		return contracts.Beneficiary{}, validator.NewValidatorError(v.Errors)
	}
	// Cheap checks first, so a duplicate never reaches the provider.
	if taken, err := s.store.accountTaken(ctx, p.UserID, bankCode, number, uuid.Nil); err != nil || taken {
		return contracts.Beneficiary{}, firstErr(err, contracts.ErrBeneficiaryExists)
	}
	acct, recipient, err := s.register(ctx, bankCode, number, name)
	if err != nil {
		return contracts.Beneficiary{}, err
	}

	var b contracts.Beneficiary
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, p.UserID); err != nil {
			return err
		}
		n, err := s.store.countLive(ctx, p.UserID)
		if err != nil {
			return err
		}
		if n >= maxBeneficiaries {
			return contracts.ErrBeneficiaryLimitReached
		}
		id, err := s.newID()
		if err != nil {
			return err
		}
		now := s.now()
		b = contracts.Beneficiary{ID: id, UserID: p.UserID, Name: name, Category: category, BankCode: acct.bankCode,
			BankName: acct.bankName, AccountNumber: acct.number, AccountName: acct.name, RecipientCode: recipient.Code,
			Narration: narration, CreatedAt: now, UpdatedAt: now}
		if err := s.store.insert(ctx, b); err != nil {
			return err
		}
		return s.audit(ctx, p, "beneficiary.created", id, map[string]string{"bank_code": acct.bankCode, "account": mask(acct.number)})
	})
	if err != nil {
		return contracts.Beneficiary{}, fmt.Errorf("create beneficiary: %w", err)
	}
	return b, nil
}

// register confirms an account and makes it a transfer recipient.
func (s *Service) register(ctx context.Context, bankCode, number, label string) (account, contracts.Recipient, error) {
	acct, err := s.lookup(ctx, bankCode, number)
	if err != nil {
		return account{}, contracts.Recipient{}, err
	}
	recipient, err := s.payments.CreateRecipient(ctx, contracts.RecipientInput{
		Name: acct.name, AccountNumber: acct.number, BankCode: acct.bankCode, Description: label,
	})
	if errors.Is(err, contracts.ErrRecipientRefused) {
		// The user only sees the refusal; the provider's reason may point
		// at our own setup, so it is kept for whoever runs the service.
		s.log.WarnContext(ctx, "payment provider refused a transfer recipient", "bank_code", acct.bankCode, "error", err.Error())
	}
	if err != nil {
		return account{}, contracts.Recipient{}, fmt.Errorf("create recipient: %w", err)
	}
	return acct, recipient, nil
}

func (s *Service) List(ctx context.Context, p contracts.Principal) ([]contracts.Beneficiary, error) {
	return s.store.list(ctx, p.UserID)
}

// Get implements contracts.Beneficiaries.
func (s *Service) Get(ctx context.Context, userID, id uuid.UUID) (contracts.Beneficiary, error) {
	return s.store.get(ctx, userID, id, true, false)
}

// Snapshot implements contracts.Beneficiaries.
func (s *Service) Snapshot(ctx context.Context, userID, id uuid.UUID) (contracts.Beneficiary, error) {
	return s.store.get(ctx, userID, id, false, false)
}

// Update changes the fields sent. A new bank or account number is
// confirmed with the bank and registered as a new recipient first.
func (s *Service) Update(ctx context.Context, p contracts.Principal, id uuid.UUID, in contracts.UpdateBeneficiaryRequest) (contracts.Beneficiary, error) {
	if in.Name == nil && in.Category == nil && in.BankCode == nil && in.AccountNumber == nil && in.Narration == nil {
		return contracts.Beneficiary{}, validator.NewValidatorError(map[string]string{"body": "Send at least one field to change"})
	}
	current, err := s.Get(ctx, p.UserID, id)
	if err != nil {
		return contracts.Beneficiary{}, err
	}
	next := current
	v := validator.NewValidator()
	if in.Name != nil {
		next.Name = strings.TrimSpace(*in.Name)
		checkName(v, next.Name)
	}
	if in.Category != nil {
		next.Category = strings.ToLower(strings.TrimSpace(*in.Category))
		checkCategory(v, next.Category)
	}
	if in.Narration != nil {
		next.Narration = strings.TrimSpace(*in.Narration)
		checkNarration(v, next.Narration)
	}
	if in.BankCode != nil {
		next.BankCode = strings.TrimSpace(*in.BankCode)
	}
	if in.AccountNumber != nil {
		next.AccountNumber = strings.TrimSpace(*in.AccountNumber)
	}
	if !v.Valid() {
		return contracts.Beneficiary{}, validator.NewValidatorError(v.Errors)
	}
	accountChanged := next.BankCode != current.BankCode || next.AccountNumber != current.AccountNumber
	if accountChanged {
		if taken, err := s.store.accountTaken(ctx, p.UserID, next.BankCode, next.AccountNumber, id); err != nil || taken {
			return contracts.Beneficiary{}, firstErr(err, contracts.ErrBeneficiaryExists)
		}
		acct, recipient, err := s.register(ctx, next.BankCode, next.AccountNumber, next.Name)
		if err != nil {
			return contracts.Beneficiary{}, err
		}
		next.BankName, next.AccountName, next.RecipientCode = acct.bankName, acct.name, recipient.Code
	}

	err = s.uow.Do(ctx, func(ctx context.Context) error {
		locked, err := s.store.get(ctx, p.UserID, id, true, true)
		if err != nil {
			return err
		}
		if !accountChanged {
			// Keep an account change that committed meanwhile.
			next.BankCode, next.BankName, next.AccountNumber = locked.BankCode, locked.BankName, locked.AccountNumber
			next.AccountName, next.RecipientCode = locked.AccountName, locked.RecipientCode
		}
		changed := changedFields(locked, next)
		if len(changed) == 0 {
			next = locked
			return nil
		}
		next.UpdatedAt = s.now()
		if err := s.store.update(ctx, next); err != nil {
			return err
		}
		meta := map[string]string{"fields": strings.Join(changed, ",")}
		if accountChanged {
			meta["account"] = mask(next.AccountNumber)
		}
		return s.audit(ctx, p, "beneficiary.updated", id, meta)
	})
	if err != nil {
		return contracts.Beneficiary{}, fmt.Errorf("update beneficiary: %w", err)
	}
	return next, nil
}

// Delete hides a beneficiary nothing depends on. Its row stays for history.
func (s *Service) Delete(ctx context.Context, p contracts.Principal, id uuid.UUID) error {
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if _, err := s.store.get(ctx, p.UserID, id, true, true); err != nil {
			return err
		}
		for _, g := range s.guards {
			if err := g.CheckBeneficiaryDelete(ctx, p.UserID, id); err != nil {
				return err
			}
		}
		if err := s.store.softDelete(ctx, id, s.now()); err != nil {
			return err
		}
		return s.audit(ctx, p, "beneficiary.deleted", id, nil)
	})
	if err != nil {
		return fmt.Errorf("delete beneficiary: %w", err)
	}
	return nil
}

// AddDeleteGuard registers a module that can block deletion. Call it while
// wiring, before serving.
func (s *Service) AddDeleteGuard(g contracts.BeneficiaryGuard) { s.guards = append(s.guards, g) }

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

func (s *Service) audit(ctx context.Context, p contracts.Principal, action string, id uuid.UUID, meta map[string]string) error {
	return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorUser, ActorID: p.UserID, Action: action,
		EntityType: "beneficiary", EntityID: id, Metadata: meta})
}

// mask shows only the last four digits.
func mask(number string) string {
	if len(number) <= 4 {
		return strings.Repeat("*", len(number))
	}
	return strings.Repeat("*", len(number)-4) + number[len(number)-4:]
}

func firstErr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}

func checkName(v *validator.Validator, name string) {
	switch {
	case name == "":
		v.AddError("name", "Beneficiary name is required")
	case !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl):
		v.AddError("name", "Beneficiary name contains characters that aren't allowed")
	case utf8.RuneCountInString(name) > maxNameChars:
		v.AddError("name", fmt.Sprintf("Beneficiary name must be at most %d characters", maxNameChars))
	}
}

func checkCategory(v *validator.Validator, category string) {
	switch {
	case category == "":
		v.AddError("category", "Category is required")
	case !slices.Contains(contracts.BeneficiaryCategories, category):
		v.AddError("category", "Category must be one of "+strings.Join(contracts.BeneficiaryCategories, ", "))
	}
}

func checkNarration(v *validator.Validator, n string) {
	switch {
	case !utf8.ValidString(n) || strings.ContainsFunc(n, unicode.IsControl):
		v.AddError("narration", "Narration contains characters that aren't allowed")
	case utf8.RuneCountInString(n) > maxNarration:
		v.AddError("narration", fmt.Sprintf("Narration must be at most %d characters", maxNarration))
	}
}

func changedFields(old, next contracts.Beneficiary) []string {
	var out []string
	add := func(field string, differ bool) {
		if differ {
			out = append(out, field)
		}
	}
	add("name", old.Name != next.Name)
	add("category", old.Category != next.Category)
	add("bank_code", old.BankCode != next.BankCode)
	add("account_number", old.AccountNumber != next.AccountNumber)
	add("narration", old.Narration != next.Narration)
	return out
}

// ListBeneficiaries implements contracts.BeneficiaryLister.
func (s *Service) ListBeneficiaries(ctx context.Context, userID uuid.UUID) ([]contracts.BeneficiaryResponse, error) {
	bs, err := s.store.list(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.BeneficiaryResponse, 0, len(bs))
	for _, b := range bs {
		out = append(out, response(b))
	}
	return out, nil
}

func response(b contracts.Beneficiary) contracts.BeneficiaryResponse {
	return contracts.BeneficiaryResponse{ID: b.ID, Name: b.Name, Category: b.Category, BankCode: b.BankCode,
		BankName: b.BankName, AccountNumber: mask(b.AccountNumber), AccountName: b.AccountName,
		Narration: b.Narration, CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt}
}

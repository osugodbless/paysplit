package fakes

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var (
	_ contracts.PaymentProvider  = (*PaymentProvider)(nil)
	_ contracts.TransferSender   = (*PaymentProvider)(nil)
	_ contracts.TransferVerifier = (*PaymentProvider)(nil)

	_ contracts.DedicatedAccountCloser = (*PaymentProvider)(nil)
)

// PaymentProvider is an in-memory payment provider. Accounts maps
// "bankCode/accountNumber" to the account name; anything else does not
// resolve. Fail, if set, decides each call's error by operation name
// ("ListBanks", "ResolveAccount", "CreateRecipient", "OpenDedicatedAccount",
// "DeactivateDedicatedAccount",
// "VerifyTransaction", "InitiateTransfer", "VerifyTransfer").
type PaymentProvider struct {
	mu       sync.Mutex
	Banks    []contracts.Bank
	Accounts map[string]string
	Fail     func(op string) error
	// ChargeStatus, when set, is ChargeTestPayin's answer.
	ChargeStatus string
	// LoseTransferAnswers makes InitiateTransfer accept each transfer and
	// then answer with a timeout, as when the reply is lost on the way.
	LoseTransferAnswers bool
	recipients          map[string]contracts.Recipient
	dedicated           map[string]contracts.DedicatedAccount
	opened              int64
	customers           map[string]string
	deactivated         []int64
	payments            map[string]contracts.Transaction
	transfers           []contracts.TransferInput
	transferStatus      map[string]string
	calls               []string
}

// NewPaymentProvider knows two banks and one account at each.
func NewPaymentProvider() *PaymentProvider {
	return &PaymentProvider{
		Banks: []contracts.Bank{{Name: "Access Bank", Code: "044"}, {Name: "Guaranty Trust Bank", Code: "058"}},
		Accounts: map[string]string{
			"044/0123456789": "ADA LOVELACE",
			"058/0987654321": "GRACE HOPPER",
		},
	}
}

func (p *PaymentProvider) record(op string) error {
	p.calls = append(p.calls, op)
	if p.Fail != nil {
		return p.Fail(op)
	}
	return nil
}

func (p *PaymentProvider) ListBanks(context.Context) ([]contracts.Bank, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.record("ListBanks"); err != nil {
		return nil, err
	}
	return slices.Clone(p.Banks), nil
}

func (p *PaymentProvider) ResolveAccount(_ context.Context, accountNumber, bankCode string) (contracts.ResolvedAccount, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.record("ResolveAccount"); err != nil {
		return contracts.ResolvedAccount{}, err
	}
	name, ok := p.Accounts[bankCode+"/"+accountNumber]
	if !ok {
		return contracts.ResolvedAccount{}, contracts.ErrAccountNotResolved
	}
	return contracts.ResolvedAccount{AccountNumber: accountNumber, AccountName: name}, nil
}

// CreateRecipient returns the same recipient for the same account, as
// Paystack does.
func (p *PaymentProvider) CreateRecipient(_ context.Context, in contracts.RecipientInput) (contracts.Recipient, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.record("CreateRecipient"); err != nil {
		return contracts.Recipient{}, err
	}
	key := in.BankCode + "/" + in.AccountNumber
	name, ok := p.Accounts[key]
	if !ok {
		return contracts.Recipient{}, contracts.ErrAccountNotResolved
	}
	if r, ok := p.recipients[key]; ok {
		return r, nil
	}
	if p.recipients == nil {
		p.recipients = map[string]contracts.Recipient{}
	}
	var bankName string
	for _, b := range p.Banks {
		if b.Code == in.BankCode {
			bankName = b.Name
		}
	}
	r := contracts.Recipient{Code: "RCP_fake" + in.BankCode + in.AccountNumber, AccountName: name,
		AccountNumber: in.AccountNumber, BankCode: in.BankCode, BankName: bankName}
	p.recipients[key] = r
	return r, nil
}

// OpenDedicatedAccount returns the same account for the same email, as
// Paystack does, until it is deactivated; then the next one is new.
// Account numbers count up from 9000000001.
func (p *PaymentProvider) OpenDedicatedAccount(_ context.Context, in contracts.DedicatedAccountInput) (contracts.DedicatedAccount, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.record("OpenDedicatedAccount"); err != nil {
		return contracts.DedicatedAccount{}, err
	}
	if in.Email == "" || in.FirstName == "" || in.LastName == "" || in.Phone == "" {
		return contracts.DedicatedAccount{}, contracts.ErrInvalidInput
	}
	if a, ok := p.dedicated[in.Email]; ok {
		return a, nil
	}
	if p.dedicated == nil {
		p.dedicated = map[string]contracts.DedicatedAccount{}
	}
	p.opened++
	n := p.opened
	if p.customers == nil {
		p.customers = map[string]string{}
	}
	if p.customers[in.Email] == "" {
		p.customers[in.Email] = fmt.Sprintf("CUS_fake%d", len(p.customers)+1)
	}
	a := contracts.DedicatedAccount{CustomerCode: p.customers[in.Email], ProviderID: 10000000 + n,
		AccountNumber: fmt.Sprintf("%010d", 9000000000+n), AccountName: "TEST-MANAGED-ACCOUNT", BankName: "Test Bank"}
	p.dedicated[in.Email] = a
	return a, nil
}

// DeactivateDedicatedAccount unassigns the account, as Paystack does: the
// customer's next OpenDedicatedAccount gets a new one.
func (p *PaymentProvider) DeactivateDedicatedAccount(_ context.Context, providerID int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.record("DeactivateDedicatedAccount"); err != nil {
		return err
	}
	for email, a := range p.dedicated {
		if a.ProviderID == providerID {
			delete(p.dedicated, email)
			p.deactivated = append(p.deactivated, providerID)
			return nil
		}
	}
	return fmt.Errorf("fake: dedicated account %d: %w", providerID, contracts.ErrInvalidInput)
}

// Deactivated lists the dedicated accounts deactivated, oldest first.
func (p *PaymentProvider) Deactivated() []int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.deactivated)
}

// Calls lists the operations called, oldest first.
func (p *PaymentProvider) Calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

// AddPayment makes a payment known to VerifyTransaction.
func (p *PaymentProvider) AddPayment(t contracts.Transaction) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.payments == nil {
		p.payments = map[string]contracts.Transaction{}
	}
	p.payments[t.Reference] = t
}

func (p *PaymentProvider) VerifyTransaction(_ context.Context, reference string) (contracts.Transaction, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.record("VerifyTransaction"); err != nil {
		return contracts.Transaction{}, err
	}
	t, ok := p.payments[reference]
	if !ok {
		return contracts.Transaction{}, contracts.ErrPaymentNotFound
	}
	return t, nil
}

// ChargeTestPayin pays like Paystack's test bank: the payment is known to
// VerifyTransaction at once, for the customer with this email (a new
// customer when the email has no dedicated account). ChargeStatus, when
// set, is answered instead and records nothing.
func (p *PaymentProvider) ChargeTestPayin(_ context.Context, in contracts.TestPayinInput) (contracts.TestPayinResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.record("ChargeTestPayin"); err != nil {
		return contracts.TestPayinResult{}, err
	}
	if in.Email == "" || in.Amount <= 0 || in.Reference == "" {
		return contracts.TestPayinResult{}, contracts.ErrInvalidInput
	}
	if p.ChargeStatus != "" {
		return contracts.TestPayinResult{Reference: in.Reference, Status: p.ChargeStatus}, nil
	}
	code := "CUS_fakecharge"
	if a, ok := p.dedicated[in.Email]; ok {
		code = a.CustomerCode
	}
	if p.payments == nil {
		p.payments = map[string]contracts.Transaction{}
	}
	paid := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	p.payments[in.Reference] = contracts.Transaction{Reference: in.Reference, ProviderID: int64(len(p.payments) + 1),
		Status: contracts.TransactionSucceeded, Amount: in.Amount, Currency: "NGN", Channel: "bank", CustomerCode: code, PaidAt: &paid}
	return contracts.TestPayinResult{Reference: in.Reference, Status: contracts.TransactionSucceeded}, nil
}

// InitiateTransfer accepts each new reference once, like the provider: a
// repeated reference or an incomplete request is ErrTransferRejected.
func (p *PaymentProvider) InitiateTransfer(_ context.Context, in contracts.TransferInput) (contracts.TransferResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.record("InitiateTransfer"); err != nil {
		return contracts.TransferResult{}, err
	}
	if in.Amount <= 0 || in.RecipientCode == "" || in.Reference == "" ||
		slices.ContainsFunc(p.transfers, func(t contracts.TransferInput) bool { return t.Reference == in.Reference }) {
		return contracts.TransferResult{}, contracts.ErrTransferRejected
	}
	p.transfers = append(p.transfers, in)
	if p.LoseTransferAnswers {
		return contracts.TransferResult{}, context.DeadlineExceeded
	}
	return contracts.TransferResult{Reference: in.Reference, TransferCode: fmt.Sprintf("TRF_fake%d", len(p.transfers)),
		Status: "success"}, nil
}

// Transfers lists the transfers accepted, oldest first.
func (p *PaymentProvider) Transfers() []contracts.TransferInput {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.transfers)
}

// SetTransferStatus sets what VerifyTransfer reports for an accepted
// transfer; until then it is "pending".
func (p *PaymentProvider) SetTransferStatus(reference, status string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.transferStatus == nil {
		p.transferStatus = map[string]string{}
	}
	p.transferStatus[reference] = status
}

// VerifyTransfer reports an accepted transfer, or ErrTransferNotFound.
func (p *PaymentProvider) VerifyTransfer(_ context.Context, reference string) (contracts.TransferResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.record("VerifyTransfer"); err != nil {
		return contracts.TransferResult{}, err
	}
	i := slices.IndexFunc(p.transfers, func(t contracts.TransferInput) bool { return t.Reference == reference })
	if i < 0 {
		return contracts.TransferResult{}, contracts.ErrTransferNotFound
	}
	status := p.transferStatus[reference]
	if status == "" {
		status = "pending"
	}
	return contracts.TransferResult{Reference: reference, TransferCode: fmt.Sprintf("TRF_fake%d", i+1), Status: status,
		Amount: p.transfers[i].Amount}, nil
}

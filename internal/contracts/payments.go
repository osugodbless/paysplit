package contracts

import "context"

// PaymentProvider moves money through the payment provider, Paystack in
// test mode. An error of a contracts kind (such as ErrAccountNotResolved or
// ErrInvalidInput) is permanent; any other error may succeed on retry.
type PaymentProvider interface {
	// ListBanks lists the active Nigerian banks that accept transfers,
	// sorted by name.
	ListBanks(ctx context.Context) ([]Bank, error)
	// ResolveAccount returns the name on a bank account, or
	// ErrAccountNotResolved when the bank can't find it.
	ResolveAccount(ctx context.Context, accountNumber, bankCode string) (ResolvedAccount, error)
	// CreateRecipient registers a bank account for transfers. Registering
	// the same account again returns the same recipient.
	CreateRecipient(ctx context.Context, in RecipientInput) (Recipient, error)
	// OpenDedicatedAccount registers the customer and opens their dedicated
	// virtual account. Calling it again for the same email returns the
	// same customer and account, so a retry never opens a second one.
	OpenDedicatedAccount(ctx context.Context, in DedicatedAccountInput) (DedicatedAccount, error)
}

type DedicatedAccountInput struct {
	Email     string
	FirstName string
	LastName  string
	// Phone is E.164, e.g. +2348012345678.
	Phone string
}

type DedicatedAccount struct {
	// CustomerCode identifies the account's owner to the provider, e.g.
	// CUS_ez7aefryavegt88. Pay-ins are tied to users by it.
	CustomerCode string
	// ProviderID is the provider's id for the account.
	ProviderID    int64
	AccountNumber string
	AccountName   string
	BankName      string
}

type Bank struct {
	Name string `json:"name" example:"Guaranty Trust Bank"`
	Code string `json:"code" example:"058"`
}

type ResolvedAccount struct {
	AccountNumber string
	AccountName   string
}

type RecipientInput struct {
	// Name is the account holder's name as the bank resolved it.
	Name          string
	AccountNumber string
	BankCode      string
	Description   string
}

type Recipient struct {
	// Code identifies the recipient to the provider, e.g. RCP_m7ljkv8leesep7p.
	Code          string
	AccountName   string
	AccountNumber string
	BankCode      string
	BankName      string
}

var ErrAccountNotResolved = NewError(ErrBusinessRule, "account_not_resolved",
	"we couldn't verify this account number with the bank; check the number and bank")

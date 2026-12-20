package contracts

import (
	"context"
	"time"
)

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
	// VerifyTransaction asks the provider for the payment with this
	// reference, or ErrPaymentNotFound.
	VerifyTransaction(ctx context.Context, reference string) (Transaction, error)
}

// DedicatedAccountCloser deactivates a dedicated account, so it takes no
// more payments. Asking again for the same customer later opens a new
// account with a new number. ErrInvalidInput means the provider refused
// for good; any other error may pass on retry.
type DedicatedAccountCloser interface {
	DeactivateDedicatedAccount(ctx context.Context, providerID int64) error
}

// Transaction is a payment as the provider reports it.
type Transaction struct {
	Reference string
	// ProviderID is the provider's id for the payment.
	ProviderID int64
	// Status is "success" once paid; anything else is not money received.
	Status string
	// Amount is kobo.
	Amount   int64
	Currency string
	Channel  string
	// CustomerCode is the paying account's owner, e.g. CUS_ez7aefryavegt88.
	CustomerCode string
	// PaidAt is nil until paid.
	PaidAt *time.Time
}

// TransactionSucceeded is the Status of a paid transaction.
const TransactionSucceeded = "success"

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

// ErrProviderUnavailable is the payment provider limiting or failing a call
// a person is waiting on. Background work retries such errors itself and
// never gets this one.
var ErrProviderUnavailable = NewError(ErrUnavailable, "provider_unavailable",
	"the payment provider isn't available right now; try again later")

// ErrRecipientRefused is the provider refusing to send transfers to an
// account it could resolve.
var ErrRecipientRefused = NewError(ErrBusinessRule, "recipient_refused",
	"the payment provider won't send transfers to this account right now; try again later or use another account")

var ErrPaymentNotFound = NewError(ErrNotFound, "payment_not_found", "the payment provider has no payment with this reference")

// TestPayins charges a test-mode payment to a customer, so it arrives like
// a salary pay-in: the provider sends its usual success event. Only a test
// integration provides it.
type TestPayins interface {
	ChargeTestPayin(ctx context.Context, in TestPayinInput) (TestPayinResult, error)
}

type TestPayinInput struct {
	// Email picks the provider customer, the owner of the salary account.
	Email     string
	Amount    int64
	Reference string
}

type TestPayinResult struct {
	Reference string
	// Status is the provider's last answer: success once it is paid;
	// failed, or a step that needs a person, otherwise.
	Status string
}

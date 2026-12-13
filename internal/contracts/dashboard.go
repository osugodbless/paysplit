package contracts

import "github.com/google/uuid"

// DashboardPeriod is the month the dashboard's totals cover, in Lagos time.
type DashboardPeriod struct {
	Month string `json:"month" example:"2026-12"`
	// First and last day, both inclusive.
	From  string `json:"from" example:"2026-12-01"`
	To    string `json:"to" example:"2026-12-31"`
	Label string `json:"label" example:"December 2026"`
}

// DashboardWallet is one wallet and what it holds.
type DashboardWallet struct {
	ID       uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e71"`
	Name     string    `json:"name" example:"Rent"`
	Category string    `json:"category" example:"rent"`
	// Kobo, from the ledger: 12500000 is ₦125,000.00.
	Balance int64 `json:"balance" example:"12500000"`
	// Kobo, or null with no target.
	TargetAmount *int64 `json:"target_amount" example:"50000000" extensions:"x-nullable"`
}

// DashboardExpected holds dates worked out from the user's salary day.
// They are estimates, never confirmed payments.
type DashboardExpected struct {
	// The next expected salary date (YYYY-MM-DD, Lagos time), today
	// included; null until a salary day is set on the profile.
	SalaryDate *string `json:"salary_date" example:"2026-12-25" extensions:"x-nullable"`
	// The salary is split as soon as it arrives, so this is the salary date
	// when the user is verified, has an active salary account and an active
	// rule; otherwise null.
	SplitDate *string `json:"split_date" example:"2026-12-25" extensions:"x-nullable"`
	Note      string  `json:"note" example:"Expected dates are estimates from your salary day, not confirmed payments."`
}

// DashboardRunNow says whether Run Now can split salary that is waiting.
type DashboardRunNow struct {
	// True when the user is verified, has an active rule, money in the
	// salary account and at least one income no split has taken.
	Available bool `json:"available" example:"true"`
	// Unsplit incomes, at most 12; more is true when others wait beyond.
	UnsplitIncomes int  `json:"unsplit_incomes" example:"1"`
	More           bool `json:"more" example:"false"`
}

// DashboardPrompt asks the user to finish a step that unlocks something.
type DashboardPrompt struct {
	Code    string `json:"code" example:"set_salary_day" enums:"complete_profile,verify_identity,identity_in_review,open_salary_account,salary_account_pending,set_salary_day,create_split_rule,run_now"`
	Message string `json:"message" example:"Set the day your salary usually arrives to see when to expect it."`
}

// DashboardResponse summarises the user's money. Balances are read from the
// ledger and the period totals from the transaction history, all in one
// consistent read.
type DashboardResponse struct {
	SalaryAccount SalaryAccountResponse `json:"salary_account"`
	Period        DashboardPeriod       `json:"period"`
	// Kobo of salary that arrived in the period. Wallet allocations and
	// transfers move money already received and are never counted here.
	SalaryReceived int64 `json:"salary_received" example:"50000000"`
	// Kobo the period's splits moved into wallets.
	AllocatedToWallets int64 `json:"allocated_to_wallets" example:"10000000"`
	// Kobo of the period's beneficiary transfers that Paystack confirmed.
	SentToBeneficiaries int64 `json:"sent_to_beneficiaries" example:"2000000"`
	// allocated_to_wallets plus sent_to_beneficiaries: only what succeeded.
	TotalAllocated int64 `json:"total_allocated" example:"12000000"`
	// Kobo in beneficiary transfers from any period still waiting for
	// Paystack. Not counted as allocated until they succeed.
	PendingTransfers      int64 `json:"pending_transfers" example:"0"`
	PendingTransfersCount int   `json:"pending_transfers_count" example:"0"`
	// Kobo held in all wallets now.
	WalletTotal int64             `json:"wallet_total" example:"10000000"`
	Wallets     []DashboardWallet `json:"wallets"`
	// Kobo left in the salary account now; equal to salary_account.balance.
	RemainingSalary int64             `json:"remaining_salary" example:"38000000"`
	Expected        DashboardExpected `json:"expected"`
	RunNow          DashboardRunNow   `json:"run_now"`
	// The five newest transactions.
	RecentActivity []TransactionResponse `json:"recent_activity"`
	// Steps to take, most important first; empty when set up.
	Prompts []DashboardPrompt `json:"prompts"`
}

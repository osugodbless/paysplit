package contracts

// AdminUserConfiguration is how a customer has set up their salary: their
// wallets, beneficiaries and every split rule they have had.
type AdminUserConfiguration struct {
	Customer AdminCustomerRef `json:"customer"`
	// Oldest first, with ledger balances.
	Wallets []WalletResponse `json:"wallets"`
	// Oldest first. Only the last four digits of an account number are
	// shown.
	Beneficiaries []BeneficiaryResponse `json:"beneficiaries"`
	// Live rules in execution order, then deleted ones, most recently
	// deleted first.
	Rules []AdminRuleResponse `json:"rules"`
}

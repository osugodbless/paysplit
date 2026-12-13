package splits

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// ledger keeps balances in memory and refuses what the real one refuses:
// journals that don't sum to zero, a user account going negative, and a
// reference reused for other entries.
type ledger struct {
	contracts.Ledger
	mu       sync.Mutex
	accounts map[uuid.UUID]*contracts.LedgerAccount
	journals map[string]contracts.Journal
}

func (l *ledger) OpenAccount(_ context.Context, in contracts.OpenAccountInput) (contracts.LedgerAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	owner := in.OwnerID
	a := &contracts.LedgerAccount{ID: uuid.Must(uuid.NewV7()), OwnerID: &owner, Kind: in.Kind, Name: in.Name, Currency: "NGN"}
	l.accounts[a.ID] = a
	return *a, nil
}

// SystemAccount opens the kind's system account once; it may go negative.
func (l *ledger) SystemAccount(_ context.Context, kind string) (contracts.LedgerAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, a := range l.accounts {
		if a.OwnerID == nil && a.Kind == kind {
			return *a, nil
		}
	}
	a := &contracts.LedgerAccount{ID: uuid.Must(uuid.NewV7()), Kind: kind, Name: kind, Currency: "NGN", AllowNegative: true}
	l.accounts[a.ID] = a
	return *a, nil
}

func (l *ledger) Account(_ context.Context, id uuid.UUID) (contracts.LedgerAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.accounts[id]
	if !ok {
		return contracts.LedgerAccount{}, contracts.ErrLedgerAccountNotFound
	}
	return *a, nil
}

func (l *ledger) Post(_ context.Context, in contracts.PostJournal) (contracts.Journal, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if j, ok := l.journals[in.Reference]; ok {
		if len(j.Entries) != len(in.Entries) {
			return contracts.Journal{}, contracts.ErrJournalConflict
		}
		return j, nil
	}
	if len(in.Entries) < 2 {
		return contracts.Journal{}, errors.New("journal needs two entries")
	}
	var sum int64
	seen := map[uuid.UUID]bool{}
	for _, e := range in.Entries {
		a, ok := l.accounts[e.AccountID]
		switch {
		case !ok:
			return contracts.Journal{}, contracts.ErrLedgerAccountNotFound
		case e.Amount == 0 || seen[e.AccountID]:
			return contracts.Journal{}, errors.New("zero or repeated entry")
		case !a.AllowNegative && a.Balance+e.Amount < 0:
			return contracts.Journal{}, contracts.ErrInsufficientFunds
		}
		seen[e.AccountID] = true
		sum += e.Amount
	}
	if sum != 0 {
		return contracts.Journal{}, errors.New("journal does not sum to zero")
	}
	j := contracts.Journal{ID: uuid.Must(uuid.NewV7()), Reference: in.Reference, Kind: in.Kind, Description: in.Description,
		Metadata: in.Metadata}
	for _, e := range in.Entries {
		l.accounts[e.AccountID].Balance += e.Amount
		j.Entries = append(j.Entries, contracts.LedgerEntry{AccountID: e.AccountID, Amount: e.Amount})
	}
	l.journals[in.Reference] = j
	return j, nil
}

func (l *ledger) open(owner uuid.UUID, kind string, balance int64) uuid.UUID {
	a, _ := l.OpenAccount(context.Background(), contracts.OpenAccountInput{OwnerID: owner, Kind: kind, Name: kind})
	l.mu.Lock()
	l.accounts[a.ID].Balance = balance
	l.mu.Unlock()
	return a.ID
}

func (l *ledger) balance(id uuid.UUID) int64 {
	a, _ := l.Account(context.Background(), id)
	return a.Balance
}

func (l *ledger) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.journals)
}

// incomes holds incomes in memory, as the salary module would lock them.
type incomes struct {
	mu sync.Mutex
	by map[uuid.UUID]contracts.SplitIncome
}

func (i *incomes) LockIncome(_ context.Context, userID, incomeID uuid.UUID) (contracts.SplitIncome, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	in, ok := i.by[incomeID]
	if !ok || in.Income.UserID != userID {
		return contracts.SplitIncome{}, contracts.ErrSalaryIncomeNotFound
	}
	return in, nil
}

func (i *incomes) MarkSplit(_ context.Context, incomeID uuid.UUID) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	in := i.by[incomeID]
	if in.Split {
		return contracts.ErrIncomeAlreadySplit
	}
	in.Split = true
	i.by[incomeID] = in
	return nil
}

func (i *incomes) UnsplitIncomes(_ context.Context, userID uuid.UUID, limit int) ([]contracts.SplitIncome, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	var out []contracts.SplitIncome
	for _, in := range i.by {
		if in.Income.UserID == userID && !in.Split {
			out = append(out, in)
		}
	}
	slices.SortFunc(out, func(a, b contracts.SplitIncome) int {
		if c := a.Income.PaidAt.Compare(b.Income.PaidAt); c != 0 {
			return c
		}
		return bytes.Compare(a.Income.ID[:], b.Income.ID[:])
	})
	return out[:min(limit, len(out))], nil
}

func (i *incomes) split(id uuid.UUID) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.by[id].Split
}

// rules hands out each user's active rules; delay holds a run between
// reading and writing, so concurrent runs overlap.
type rules struct {
	mu    sync.Mutex
	by    map[uuid.UUID][]contracts.RuleResponse
	delay time.Duration
}

func (r *rules) LockActiveRules(_ context.Context, userID uuid.UUID) ([]contracts.RuleResponse, error) {
	r.mu.Lock()
	out, delay := append([]contracts.RuleResponse(nil), r.by[userID]...), r.delay
	r.mu.Unlock()
	time.Sleep(delay)
	return out, nil
}

type destinations struct {
	mu      sync.Mutex
	wallets map[uuid.UUID]contracts.Wallet
	benefs  map[uuid.UUID]contracts.Beneficiary
}

func (d *destinations) Get(_ context.Context, userID, id uuid.UUID) (contracts.Wallet, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.wallets[id]
	if !ok || w.UserID != userID {
		return contracts.Wallet{}, contracts.ErrWalletNotFound
	}
	return w, nil
}

type beneficiaries struct{ d *destinations }

func (b beneficiaries) Get(_ context.Context, userID, id uuid.UUID) (contracts.Beneficiary, error) {
	b.d.mu.Lock()
	defer b.d.mu.Unlock()
	x, ok := b.d.benefs[id]
	if !ok || x.UserID != userID {
		return contracts.Beneficiary{}, contracts.ErrBeneficiaryNotFound
	}
	return x, nil
}

func (b beneficiaries) Snapshot(ctx context.Context, userID, id uuid.UUID) (contracts.Beneficiary, error) {
	return b.Get(ctx, userID, id)
}

type kyc struct {
	mu       sync.Mutex
	approved map[uuid.UUID]bool
}

func (k *kyc) RequireFinancial(_ context.Context, u uuid.UUID) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.approved[u] {
		return contracts.ErrKYCRequired
	}
	return nil
}

func (k *kyc) Eligibility(ctx context.Context, u uuid.UUID) (contracts.EligibilityStatus, error) {
	return contracts.EligibilityStatus{CanUseFinancialActions: k.RequireFinancial(ctx, u) == nil}, nil
}

// payouts records the payouts queued.
type payouts struct {
	mu   sync.Mutex
	reqs []contracts.PayoutRequest
}

func (p *payouts) Queue(_ context.Context, in contracts.PayoutRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reqs = append(p.reqs, in)
	return nil
}

func (p *payouts) queued() []contracts.PayoutRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]contracts.PayoutRequest(nil), p.reqs...)
}

// LatestPayouts reports every queued payout as its first attempt.
func (p *payouts) LatestPayouts(_ context.Context, itemIDs []uuid.UUID) (map[uuid.UUID]contracts.PayoutStatus, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[uuid.UUID]contracts.PayoutStatus{}
	for _, r := range p.reqs {
		if slices.Contains(itemIDs, r.ItemID) {
			out[r.ItemID] = contracts.PayoutStatus{TransferID: r.ItemID, Status: "queued", Attempt: 1, Reference: r.ItemID.String()}
		}
	}
	return out, nil
}

// notices records every Notify call, repeats included, so a test sees the
// service asking twice; the real notifier would drop the repeat.
type notices struct {
	mu   sync.Mutex
	sent []contracts.Notification
	err  error
}

func (n *notices) Notify(_ context.Context, note contracts.Notification) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err != nil {
		return n.err
	}
	n.sent = append(n.sent, note)
	return nil
}

// of returns the notices sent to u, oldest first.
func (n *notices) of(u uuid.UUID) []contracts.Notification {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []contracts.Notification
	for _, s := range n.sent {
		if s.UserID == u {
			out = append(out, s)
		}
	}
	return out
}

func types(ns []contracts.Notification) []contracts.NotificationType {
	out := make([]contracts.NotificationType, len(ns))
	for i, n := range ns {
		out[i] = n.Type
	}
	return out
}

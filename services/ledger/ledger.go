package ledger

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
)

// ---------------------------------------------------------------------------
// Entry‑type constants
// ---------------------------------------------------------------------------

// EntryType classifies the reason for a ledger entry.
type EntryType string

const (
	Deposit                EntryType = "deposit"
	Withdrawal             EntryType = "withdrawal"
	MarginLock             EntryType = "margin_lock"
	MarginRelease          EntryType = "margin_release"
	RealizedPnL            EntryType = "realized_pnl"
	TradingFee             EntryType = "trading_fee"
	FundingPayment         EntryType = "funding_payment"
	Liquidation            EntryType = "liquidation"
	LiquidationFee         EntryType = "liquidation_fee"
	InsuranceContribution  EntryType = "insurance_contribution"
	InsuranceDeduction     EntryType = "insurance_deduction"
	ADLSettlement          EntryType = "adl_settlement"
)

// ---------------------------------------------------------------------------
// Account‑type constants
// ---------------------------------------------------------------------------

// AccountType classifies the purpose of an account.
type AccountType string

const (
	UserFutures          AccountType = "user_futures"
	UserMargin           AccountType = "user_margin"
	FeeRevenue           AccountType = "fee_revenue"
	InsuranceFund        AccountType = "insurance_fund"
	LiquidationFeeRevenue AccountType = "liquidation_fee_revenue"
	FundingPool          AccountType = "funding_pool"
	HedgeBalance         AccountType = "hedge_balance"
)

// systemAccountTypes are account types that are allowed to carry a negative
// balance (e.g. the funding pool can temporarily be negative when one side of
// the funding rate outweighs the other).
var systemAccountTypes = map[AccountType]bool{
	FeeRevenue:           true,
	InsuranceFund:        true,
	LiquidationFeeRevenue: true,
	FundingPool:          true,
	HedgeBalance:        true,
}

// ---------------------------------------------------------------------------
// Domain types
// ---------------------------------------------------------------------------

// Account represents a single ledger account.
type Account struct {
	ID       string
	Type     AccountType
	Currency string
	UserID   string
	Symbol   string
	Balance  decimal.Decimal
}

// LedgerEntry is a single leg of a double‑entry transaction.
type LedgerEntry struct {
	ID            string
	TxID          string
	AccountID     string
	EntryType     EntryType
	Currency      string
	Debit         decimal.Decimal
	Credit        decimal.Decimal
	BalanceAfter  decimal.Decimal
	ReferenceID   string
	ReferenceType string
	Sequence      uint64
	CreatedAt     time.Time
}

// Transaction groups one or more balanced ledger entries.
type Transaction struct {
	ID          string
	TxType      string
	Entries     []LedgerEntry
	ReferenceID string
	Metadata    map[string]string
	CreatedAt   time.Time
}

// PostingRequest describes a single posting that the caller wants applied.
type PostingRequest struct {
	AccountID string
	EntryType EntryType
	Debit     decimal.Decimal
	Credit    decimal.Decimal
}

// ---------------------------------------------------------------------------
// Errors
// ---------------------------------------------------------------------------

var (
	ErrUnbalanced       = errors.New("ledger: total debits must equal total credits")
	ErrNegativeAmount   = errors.New("ledger: debit and credit amounts must be non-negative")
	ErrInsufficientFunds = errors.New("ledger: transaction would result in negative balance")
	ErrAccountNotFound  = errors.New("ledger: account not found")
	ErrNoEntries        = errors.New("ledger: transaction must have at least one entry")
	ErrInvariantViolation = errors.New("ledger: global debit/credit invariant violated")
)

// ---------------------------------------------------------------------------
// Ledger
// ---------------------------------------------------------------------------

// Ledger is an in‑memory double‑entry bookkeeping engine.  All monetary
// arithmetic uses shopspring/decimal to avoid floating‑point surprises.
type Ledger struct {
	mu       sync.RWMutex
	accounts map[string]*Account          // account ID -> account
	entries  map[string][]LedgerEntry     // account ID -> ordered entries
	txns     map[string]*Transaction      // tx ID -> transaction
	seq      atomic.Uint64                // monotonic entry sequence
}

// NewLedger creates an empty Ledger ready for use.
func NewLedger() *Ledger {
	return &Ledger{
		accounts: make(map[string]*Account),
		entries:  make(map[string][]LedgerEntry),
		txns:     make(map[string]*Transaction),
	}
}

// GetOrCreateAccount returns the account with the given ID, creating it with
// a zero balance if it does not already exist.  Callers should use a
// deterministic ID scheme (e.g. "user:<userID>:margin:USDT") so that the same
// logical account always maps to the same ID.
func (l *Ledger) GetOrCreateAccount(id string, accountType AccountType, currency, userID, symbol string) *Account {
	l.mu.Lock()
	defer l.mu.Unlock()

	if acct, ok := l.accounts[id]; ok {
		return acct
	}

	acct := &Account{
		ID:       id,
		Type:     accountType,
		Currency: currency,
		UserID:   userID,
		Symbol:   symbol,
		Balance:  common.Zero,
	}
	l.accounts[id] = acct
	return acct
}

// PostTransaction atomically applies a set of balanced double‑entry postings.
//
// Invariants enforced:
//   - At least one entry is required.
//   - Every debit and credit amount must be >= 0.
//   - Sum(debits) must equal Sum(credits).
//   - Non‑system accounts must not end up with a negative balance.
//
// On success the account balances are updated and the transaction with its
// entries is recorded.  On failure no state is mutated.
func (l *Ledger) PostTransaction(txType, referenceID string, postings []PostingRequest) (*Transaction, error) {
	if len(postings) == 0 {
		return nil, ErrNoEntries
	}

	// --- Pre‑validation (no lock needed for constants) ---
	totalDebit := common.Zero
	totalCredit := common.Zero

	for _, p := range postings {
		if p.Debit.IsNegative() || p.Credit.IsNegative() {
			return nil, ErrNegativeAmount
		}
		totalDebit = totalDebit.Add(p.Debit)
		totalCredit = totalCredit.Add(p.Credit)
	}

	if !totalDebit.Equal(totalCredit) {
		return nil, ErrUnbalanced
	}

	// --- Apply under exclusive lock ---
	l.mu.Lock()
	defer l.mu.Unlock()

	// Resolve accounts and compute would‑be balances.
	type pendingEntry struct {
		acct        *Account
		posting     PostingRequest
		newBalance  decimal.Decimal
	}
	pending := make([]pendingEntry, 0, len(postings))

	for _, p := range postings {
		acct, ok := l.accounts[p.AccountID]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrAccountNotFound, p.AccountID)
		}

		// In double‑entry accounting a debit increases asset/expense accounts
		// and a credit increases liability/equity/revenue accounts.  For our
		// simplified futures ledger we model balance as:
		//   balance += credit - debit
		// so that user accounts start at 0, deposits credit them, and
		// withdrawals debit them.  System accounts may legitimately go
		// negative under this convention.
		newBalance := acct.Balance.Add(p.Credit).Sub(p.Debit)

		if newBalance.IsNegative() && !systemAccountTypes[acct.Type] {
			return nil, fmt.Errorf("%w: account %s would have balance %s",
				ErrInsufficientFunds, acct.ID, newBalance.StringFixed(8))
		}

		pending = append(pending, pendingEntry{
			acct:       acct,
			posting:    p,
			newBalance: newBalance,
		})
	}

	// All checks passed -- commit.
	txID := common.NewID()
	now := time.Now().UTC()

	entries := make([]LedgerEntry, 0, len(pending))
	for _, pe := range pending {
		pe.acct.Balance = pe.newBalance

		seq := l.seq.Add(1)
		entry := LedgerEntry{
			ID:            common.NewID(),
			TxID:          txID,
			AccountID:     pe.acct.ID,
			EntryType:     pe.posting.EntryType,
			Currency:      pe.acct.Currency,
			Debit:         pe.posting.Debit,
			Credit:        pe.posting.Credit,
			BalanceAfter:  pe.newBalance,
			ReferenceID:   referenceID,
			ReferenceType: txType,
			Sequence:      seq,
			CreatedAt:     now,
		}
		entries = append(entries, entry)
		l.entries[pe.acct.ID] = append(l.entries[pe.acct.ID], entry)
	}

	tx := &Transaction{
		ID:          txID,
		TxType:      txType,
		Entries:     entries,
		ReferenceID: referenceID,
		Metadata:    make(map[string]string),
		CreatedAt:   now,
	}
	l.txns[txID] = tx

	return tx, nil
}

// GetBalance returns the current balance of the given account.
// Returns decimal.Zero if the account does not exist.
func (l *Ledger) GetBalance(accountID string) decimal.Decimal {
	l.mu.RLock()
	defer l.mu.RUnlock()

	if acct, ok := l.accounts[accountID]; ok {
		return acct.Balance
	}
	return common.Zero
}

// GetAccountEntries returns all ledger entries for the given account in
// chronological (sequence) order.  Returns nil if the account has no entries.
func (l *Ledger) GetAccountEntries(accountID string) []LedgerEntry {
	l.mu.RLock()
	defer l.mu.RUnlock()

	src := l.entries[accountID]
	if len(src) == 0 {
		return nil
	}
	// Return a copy so callers cannot mutate internal state.
	out := make([]LedgerEntry, len(src))
	copy(out, src)
	return out
}

// ValidateInvariant checks that the sum of all debits across every entry
// equals the sum of all credits.  This is the fundamental double‑entry
// bookkeeping invariant and should always hold if PostTransaction is the
// only way state is mutated.
func (l *Ledger) ValidateInvariant() error {
	l.mu.RLock()
	defer l.mu.RUnlock()

	totalDebit := common.Zero
	totalCredit := common.Zero

	for _, entries := range l.entries {
		for _, e := range entries {
			totalDebit = totalDebit.Add(e.Debit)
			totalCredit = totalCredit.Add(e.Credit)
		}
	}

	if !totalDebit.Equal(totalCredit) {
		return fmt.Errorf("%w: debits=%s credits=%s",
			ErrInvariantViolation, totalDebit.StringFixed(8), totalCredit.StringFixed(8))
	}
	return nil
}

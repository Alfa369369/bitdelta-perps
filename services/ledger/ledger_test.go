package ledger

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
)

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func d(s string) decimal.Decimal { return common.D(s) }

func setupTwoUserAccounts(l *Ledger) (*Account, *Account) {
	a := l.GetOrCreateAccount("user:alice:margin:USDT", UserMargin, "USDT", "alice", "")
	b := l.GetOrCreateAccount("user:bob:margin:USDT", UserMargin, "USDT", "bob", "")
	// System account used as the counterparty for deposits.
	l.GetOrCreateAccount("system:hedge", HedgeBalance, "USDT", "", "")
	return a, b
}

// depositTo credits a user account by debiting the system hedge account.
func depositTo(t *testing.T, l *Ledger, accountID string, amount decimal.Decimal) {
	t.Helper()
	_, err := l.PostTransaction("deposit", common.NewID(), []PostingRequest{
		{AccountID: accountID, EntryType: Deposit, Debit: common.Zero, Credit: amount},
		{AccountID: "system:hedge", EntryType: Deposit, Debit: amount, Credit: common.Zero},
	})
	if err != nil {
		t.Fatalf("depositTo(%s, %s): %v", accountID, amount, err)
	}
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestPostTransaction_BasicDebitCredit(t *testing.T) {
	l := NewLedger()
	alice, bob := setupTwoUserAccounts(l)

	// Deposit 1000 USDT to Alice.
	depositTo(t, l, alice.ID, d("1000"))

	if !l.GetBalance(alice.ID).Equal(d("1000")) {
		t.Fatalf("expected alice balance 1000, got %s", l.GetBalance(alice.ID))
	}

	// Transfer 250 USDT from Alice -> Bob.
	tx, err := l.PostTransaction("transfer", "ref-001", []PostingRequest{
		{AccountID: alice.ID, EntryType: MarginRelease, Debit: d("250"), Credit: common.Zero},
		{AccountID: bob.ID, EntryType: MarginLock, Debit: common.Zero, Credit: d("250")},
	})
	if err != nil {
		t.Fatalf("transfer failed: %v", err)
	}
	if tx == nil {
		t.Fatal("expected non-nil transaction")
	}
	if len(tx.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(tx.Entries))
	}
	if tx.TxType != "transfer" {
		t.Fatalf("expected tx type 'transfer', got %q", tx.TxType)
	}
	if tx.ReferenceID != "ref-001" {
		t.Fatalf("expected reference ID 'ref-001', got %q", tx.ReferenceID)
	}

	// Verify balances.
	if !l.GetBalance(alice.ID).Equal(d("750")) {
		t.Errorf("expected alice balance 750, got %s", l.GetBalance(alice.ID))
	}
	if !l.GetBalance(bob.ID).Equal(d("250")) {
		t.Errorf("expected bob balance 250, got %s", l.GetBalance(bob.ID))
	}

	// Verify entry balance-after snapshots.
	for _, e := range tx.Entries {
		if e.AccountID == alice.ID && !e.BalanceAfter.Equal(d("750")) {
			t.Errorf("expected alice balance-after 750, got %s", e.BalanceAfter)
		}
		if e.AccountID == bob.ID && !e.BalanceAfter.Equal(d("250")) {
			t.Errorf("expected bob balance-after 250, got %s", e.BalanceAfter)
		}
	}
}

func TestPostTransaction_UnbalancedFails(t *testing.T) {
	l := NewLedger()
	alice, _ := setupTwoUserAccounts(l)
	depositTo(t, l, alice.ID, d("1000"))

	// Debit 100, credit 99 -- unbalanced.
	_, err := l.PostTransaction("bad", "ref-bad", []PostingRequest{
		{AccountID: alice.ID, EntryType: Withdrawal, Debit: d("100"), Credit: common.Zero},
		{AccountID: "system:hedge", EntryType: Withdrawal, Debit: common.Zero, Credit: d("99")},
	})
	if !errors.Is(err, ErrUnbalanced) {
		t.Fatalf("expected ErrUnbalanced, got %v", err)
	}

	// Balance must be unchanged.
	if !l.GetBalance(alice.ID).Equal(d("1000")) {
		t.Fatalf("balance should be unchanged after failed tx, got %s", l.GetBalance(alice.ID))
	}
}

func TestPostTransaction_NegativeBalanceFails(t *testing.T) {
	l := NewLedger()
	alice, _ := setupTwoUserAccounts(l)
	depositTo(t, l, alice.ID, d("100"))

	// Try to debit 200 from alice (only has 100).
	_, err := l.PostTransaction("overdraft", "ref-od", []PostingRequest{
		{AccountID: alice.ID, EntryType: Withdrawal, Debit: d("200"), Credit: common.Zero},
		{AccountID: "system:hedge", EntryType: Withdrawal, Debit: common.Zero, Credit: d("200")},
	})
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("expected ErrInsufficientFunds, got %v", err)
	}

	// Balance must be unchanged.
	if !l.GetBalance(alice.ID).Equal(d("100")) {
		t.Fatalf("balance should be unchanged after failed tx, got %s", l.GetBalance(alice.ID))
	}
}

func TestPostTransaction_NegativeAmountRejected(t *testing.T) {
	l := NewLedger()
	alice, _ := setupTwoUserAccounts(l)

	_, err := l.PostTransaction("bad", "ref", []PostingRequest{
		{AccountID: alice.ID, EntryType: Deposit, Debit: d("-10"), Credit: common.Zero},
		{AccountID: "system:hedge", EntryType: Deposit, Debit: common.Zero, Credit: d("-10")},
	})
	if !errors.Is(err, ErrNegativeAmount) {
		t.Fatalf("expected ErrNegativeAmount, got %v", err)
	}
}

func TestPostTransaction_EmptyEntriesRejected(t *testing.T) {
	l := NewLedger()
	_, err := l.PostTransaction("empty", "ref", nil)
	if !errors.Is(err, ErrNoEntries) {
		t.Fatalf("expected ErrNoEntries, got %v", err)
	}
}

func TestPostTransaction_UnknownAccountRejected(t *testing.T) {
	l := NewLedger()
	_, err := l.PostTransaction("phantom", "ref", []PostingRequest{
		{AccountID: "does-not-exist", EntryType: Deposit, Debit: common.Zero, Credit: d("100")},
		{AccountID: "also-missing", EntryType: Deposit, Debit: d("100"), Credit: common.Zero},
	})
	if !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound, got %v", err)
	}
}

func TestPostTransaction_SystemAccountCanGoNegative(t *testing.T) {
	l := NewLedger()
	l.GetOrCreateAccount("system:funding", FundingPool, "USDT", "", "")
	l.GetOrCreateAccount("user:charlie:margin:USDT", UserMargin, "USDT", "charlie", "")

	// Credit user from funding pool -- pool goes negative.
	_, err := l.PostTransaction("funding", "ref-fund", []PostingRequest{
		{AccountID: "system:funding", EntryType: FundingPayment, Debit: d("500"), Credit: common.Zero},
		{AccountID: "user:charlie:margin:USDT", EntryType: FundingPayment, Debit: common.Zero, Credit: d("500")},
	})
	if err != nil {
		t.Fatalf("system account should be allowed to go negative: %v", err)
	}
	if !l.GetBalance("system:funding").Equal(d("-500")) {
		t.Fatalf("expected funding pool balance -500, got %s", l.GetBalance("system:funding"))
	}
}

func TestValidateInvariant(t *testing.T) {
	l := NewLedger()
	alice, bob := setupTwoUserAccounts(l)

	depositTo(t, l, alice.ID, d("5000"))
	depositTo(t, l, bob.ID, d("3000"))

	// Several internal transfers.
	for i := 0; i < 10; i++ {
		_, err := l.PostTransaction("transfer", fmt.Sprintf("ref-%d", i), []PostingRequest{
			{AccountID: alice.ID, EntryType: MarginRelease, Debit: d("100"), Credit: common.Zero},
			{AccountID: bob.ID, EntryType: MarginLock, Debit: common.Zero, Credit: d("100")},
		})
		if err != nil {
			t.Fatalf("transfer %d failed: %v", i, err)
		}
	}

	if err := l.ValidateInvariant(); err != nil {
		t.Fatalf("invariant violated: %v", err)
	}
}

func TestGetAccountEntries(t *testing.T) {
	l := NewLedger()
	alice, _ := setupTwoUserAccounts(l)

	depositTo(t, l, alice.ID, d("500"))
	depositTo(t, l, alice.ID, d("300"))

	entries := l.GetAccountEntries(alice.ID)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries for alice, got %d", len(entries))
	}

	// First deposit -> balance after should be 500.
	if !entries[0].BalanceAfter.Equal(d("500")) {
		t.Errorf("entry[0] balance-after: expected 500, got %s", entries[0].BalanceAfter)
	}
	if !entries[0].Credit.Equal(d("500")) {
		t.Errorf("entry[0] credit: expected 500, got %s", entries[0].Credit)
	}
	if entries[0].EntryType != Deposit {
		t.Errorf("entry[0] type: expected %s, got %s", Deposit, entries[0].EntryType)
	}

	// Second deposit -> balance after should be 800.
	if !entries[1].BalanceAfter.Equal(d("800")) {
		t.Errorf("entry[1] balance-after: expected 800, got %s", entries[1].BalanceAfter)
	}

	// Sequences should be monotonically increasing.
	if entries[0].Sequence >= entries[1].Sequence {
		t.Errorf("entries should have increasing sequence: %d >= %d",
			entries[0].Sequence, entries[1].Sequence)
	}

	// Returned slice must be a copy.
	entries[0].Credit = d("999999")
	original := l.GetAccountEntries(alice.ID)
	if original[0].Credit.Equal(d("999999")) {
		t.Error("GetAccountEntries must return a copy, not a reference to internal data")
	}
}

func TestGetBalance_NonExistentAccount(t *testing.T) {
	l := NewLedger()
	bal := l.GetBalance("nonexistent")
	if !bal.IsZero() {
		t.Fatalf("expected zero balance for nonexistent account, got %s", bal)
	}
}

func TestGetOrCreateAccount_Idempotent(t *testing.T) {
	l := NewLedger()
	a1 := l.GetOrCreateAccount("acct-1", UserMargin, "USDT", "u1", "BTCUSDT")
	a2 := l.GetOrCreateAccount("acct-1", UserMargin, "USDT", "u1", "BTCUSDT")
	if a1 != a2 {
		t.Fatal("GetOrCreateAccount should return the same pointer for the same ID")
	}
}

func TestConcurrentTransactions(t *testing.T) {
	l := NewLedger()

	// Create a pool of user accounts and a system account.
	const numUsers = 20
	userIDs := make([]string, numUsers)
	for i := 0; i < numUsers; i++ {
		id := fmt.Sprintf("user:%d:margin:USDT", i)
		l.GetOrCreateAccount(id, UserMargin, "USDT", fmt.Sprintf("u%d", i), "")
		userIDs[i] = id
	}
	l.GetOrCreateAccount("system:hedge", HedgeBalance, "USDT", "", "")

	// Deposit 10000 to each user concurrently.
	var wg sync.WaitGroup
	for _, uid := range userIDs {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, err := l.PostTransaction("deposit", common.NewID(), []PostingRequest{
				{AccountID: id, EntryType: Deposit, Debit: common.Zero, Credit: d("10000")},
				{AccountID: "system:hedge", EntryType: Deposit, Debit: d("10000"), Credit: common.Zero},
			})
			if err != nil {
				t.Errorf("concurrent deposit failed: %v", err)
			}
		}(uid)
	}
	wg.Wait()

	// Now do a flurry of random transfers between adjacent users.
	const transfersPerUser = 50
	for _, uid := range userIDs {
		wg.Add(1)
		go func(from string) {
			defer wg.Done()
			for j := 0; j < transfersPerUser; j++ {
				to := userIDs[(j+1)%numUsers]
				if from == to {
					continue
				}
				// Small transfer -- should never overdraw (each user starts
				// with 10000 and transfers 1 each time, max 50 outgoing).
				_, _ = l.PostTransaction("transfer", common.NewID(), []PostingRequest{
					{AccountID: from, EntryType: MarginRelease, Debit: d("1"), Credit: common.Zero},
					{AccountID: to, EntryType: MarginLock, Debit: common.Zero, Credit: d("1")},
				})
			}
		}(uid)
	}
	wg.Wait()

	// The double‑entry invariant must hold regardless of goroutine scheduling.
	if err := l.ValidateInvariant(); err != nil {
		t.Fatalf("invariant violated after concurrent transactions: %v", err)
	}

	// Every user balance must be >= 0.
	for _, uid := range userIDs {
		bal := l.GetBalance(uid)
		if bal.IsNegative() {
			t.Errorf("user %s has negative balance %s", uid, bal)
		}
	}

	// Total user balances + hedge balance should equal zero (closed system).
	total := common.Zero
	for _, uid := range userIDs {
		total = total.Add(l.GetBalance(uid))
	}
	total = total.Add(l.GetBalance("system:hedge"))
	if !total.IsZero() {
		t.Errorf("expected total system balance to be zero, got %s", total)
	}
}

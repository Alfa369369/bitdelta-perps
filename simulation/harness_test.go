package simulation

import (
	"testing"
)

func TestSimulation_DefaultConfig(t *testing.T) {
	config := DefaultSimConfig()
	config.NumOrders = 200 // Shorter run for test speed
	config.NumUsers = 5

	h := NewHarness(config)
	result := h.Run()

	t.Logf("Simulation completed in %v", result.Duration)
	t.Logf("Orders placed: %d, filled: %d, rejected: %d", result.OrdersPlaced, result.OrdersFilled, result.OrdersRejected)
	t.Logf("Total fills: %d", result.TotalFills)
	t.Logf("Liquidations: %d", result.LiquidationsTriggered)
	t.Logf("Funding payments: %d", result.FundingPayments)
	t.Logf("Final positions: %d", len(result.FinalPositions))

	// Invariant check: no errors should be reported.
	if len(result.InvariantErrors) > 0 {
		for _, e := range result.InvariantErrors {
			t.Errorf("Invariant error: %s", e)
		}
	}

	// Verify we actually placed and filled some orders.
	if result.OrdersPlaced == 0 {
		t.Error("No orders were placed")
	}
	if result.TotalFills == 0 {
		t.Error("No fills occurred")
	}
}

func TestSimulation_LedgerInvariant(t *testing.T) {
	config := DefaultSimConfig()
	config.NumOrders = 500
	config.NumUsers = 8

	h := NewHarness(config)
	result := h.Run()

	// The most critical invariant: the ledger must always be balanced.
	if len(result.InvariantErrors) > 0 {
		for _, e := range result.InvariantErrors {
			t.Errorf("Invariant error: %s", e)
		}
	}

	// Verify no user has a negative balance.
	for userID, bal := range result.FinalBalances {
		if bal.IsNegative() {
			t.Errorf("User %s has negative balance: %s", userID, bal.String())
		}
	}
}

func TestSimulation_DeterministicReplay(t *testing.T) {
	config := DefaultSimConfig()
	config.NumOrders = 100
	config.NumUsers = 4

	// Run twice with same seed.
	h1 := NewHarness(config)
	r1 := h1.Run()

	h2 := NewHarness(config)
	r2 := h2.Run()

	// Results should be identical.
	if r1.OrdersPlaced != r2.OrdersPlaced {
		t.Errorf("OrdersPlaced mismatch: %d vs %d", r1.OrdersPlaced, r2.OrdersPlaced)
	}
	if r1.TotalFills != r2.TotalFills {
		t.Errorf("TotalFills mismatch: %d vs %d", r1.TotalFills, r2.TotalFills)
	}
	if r1.OrdersRejected != r2.OrdersRejected {
		t.Errorf("OrdersRejected mismatch: %d vs %d", r1.OrdersRejected, r2.OrdersRejected)
	}

	// Verify same final balances.
	for userID, bal1 := range r1.FinalBalances {
		bal2, ok := r2.FinalBalances[userID]
		if !ok {
			t.Errorf("User %s missing from second run", userID)
			continue
		}
		if !bal1.Equal(bal2) {
			t.Errorf("User %s balance mismatch: %s vs %s", userID, bal1.String(), bal2.String())
		}
	}
}

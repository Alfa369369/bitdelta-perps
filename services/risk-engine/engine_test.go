package riskengine

import (
	"testing"

	"github.com/bitdelta/perps/libs/common"
	"github.com/shopspring/decimal"
)

func defaultTestConfig() SymbolRiskConfig {
	return SymbolRiskConfig{
		Symbol:             "BTCUSDT",
		MaxLeverage:        125,
		LiquidationFeeRate: common.D("0.005"),
		Tiers: []LeverageTier{
			{Tier: 1, MaxNotional: common.D("50000"), MaxLeverage: 125, MaintenanceMarginRate: common.D("0.004"), MaintenanceAmount: common.D("0")},
			{Tier: 2, MaxNotional: common.D("250000"), MaxLeverage: 100, MaintenanceMarginRate: common.D("0.005"), MaintenanceAmount: common.D("50")},
			{Tier: 3, MaxNotional: common.D("1000000"), MaxLeverage: 50, MaintenanceMarginRate: common.D("0.01"), MaintenanceAmount: common.D("1300")},
		},
	}
}

func TestPreTradeCheck_Approved(t *testing.T) {
	re := NewRiskEngine()
	re.SetSymbolConfig("BTCUSDT", defaultTestConfig())
	re.UpdateWalletBalance("user1", common.D("10000"))
	re.UpdateMarkPrice("BTCUSDT", common.D("50000"))

	// 0.1 BTC at 50000 with 10x leverage = 500 USDT margin required
	approved, reason, margin := re.PreTradeCheck("user1", "BTCUSDT", SideLong,
		common.D("0.1"), common.D("50000"), 10, MarginModeCross, false)

	if !approved {
		t.Errorf("Expected approved, got rejected: %s", reason)
	}
	expected := common.D("500")
	if !margin.Equal(expected) {
		t.Errorf("Expected margin %s, got %s", expected, margin)
	}
}

func TestPreTradeCheck_InsufficientMargin(t *testing.T) {
	re := NewRiskEngine()
	re.SetSymbolConfig("BTCUSDT", defaultTestConfig())
	re.UpdateWalletBalance("user1", common.D("100")) // Only 100 USDT
	re.UpdateMarkPrice("BTCUSDT", common.D("50000"))

	// 1 BTC at 50000 with 10x = 5000 USDT margin required, but only have 100
	approved, reason, _ := re.PreTradeCheck("user1", "BTCUSDT", SideLong,
		common.D("1"), common.D("50000"), 10, MarginModeCross, false)

	if approved {
		t.Error("Expected rejection for insufficient margin")
	}
	if reason == "" {
		t.Error("Expected a rejection reason")
	}
}

func TestPreTradeCheck_KillSwitch(t *testing.T) {
	re := NewRiskEngine()
	re.SetSymbolConfig("BTCUSDT", defaultTestConfig())
	re.UpdateWalletBalance("user1", common.D("100000"))
	re.UpdateMarkPrice("BTCUSDT", common.D("50000"))
	re.SetKillSwitch("BTCUSDT", true)

	approved, reason, _ := re.PreTradeCheck("user1", "BTCUSDT", SideLong,
		common.D("0.1"), common.D("50000"), 10, MarginModeCross, false)

	if approved {
		t.Error("Expected rejection when kill switch is active")
	}
	if reason == "" {
		t.Error("Expected kill switch rejection reason")
	}
}

func TestPreTradeCheck_GlobalKillSwitch(t *testing.T) {
	re := NewRiskEngine()
	re.SetSymbolConfig("BTCUSDT", defaultTestConfig())
	re.UpdateWalletBalance("user1", common.D("100000"))
	re.UpdateMarkPrice("BTCUSDT", common.D("50000"))
	re.SetGlobalKill(true)

	approved, _, _ := re.PreTradeCheck("user1", "BTCUSDT", SideLong,
		common.D("0.1"), common.D("50000"), 10, MarginModeCross, false)

	if approved {
		t.Error("Expected rejection when global kill switch is active")
	}
}

func TestPreTradeCheck_ReduceOnly(t *testing.T) {
	re := NewRiskEngine()
	re.SetSymbolConfig("BTCUSDT", defaultTestConfig())
	re.UpdateWalletBalance("user1", common.D("0")) // Zero balance
	re.UpdateMarkPrice("BTCUSDT", common.D("50000"))

	// Reduce-only orders should be approved even with zero balance.
	approved, _, margin := re.PreTradeCheck("user1", "BTCUSDT", SideLong,
		common.D("0.1"), common.D("50000"), 10, MarginModeCross, true)

	if !approved {
		t.Error("Reduce-only order should be approved regardless of balance")
	}
	if !margin.IsZero() {
		t.Error("Reduce-only order should require zero margin")
	}
}

func TestApplyFill_NewPosition(t *testing.T) {
	re := NewRiskEngine()
	re.SetSymbolConfig("BTCUSDT", defaultTestConfig())
	re.UpdateMarkPrice("BTCUSDT", common.D("50000"))
	re.UpdateWalletBalance("user1", common.D("10000"))

	pos := re.ApplyFill("user1", "BTCUSDT", SideLong,
		common.D("0.1"), common.D("50000"), common.D("2"))

	if pos == nil {
		t.Fatal("Expected position to be created")
	}
	if !pos.Quantity.Equal(common.D("0.1")) {
		t.Errorf("Expected quantity 0.1, got %s", pos.Quantity)
	}
	if !pos.EntryPrice.Equal(common.D("50000")) {
		t.Errorf("Expected entry price 50000, got %s", pos.EntryPrice)
	}
	if pos.Side != SideLong {
		t.Errorf("Expected side Long, got %s", pos.Side)
	}
}

func TestApplyFill_AddToPosition(t *testing.T) {
	re := NewRiskEngine()
	re.SetSymbolConfig("BTCUSDT", defaultTestConfig())
	re.UpdateMarkPrice("BTCUSDT", common.D("51000"))
	re.UpdateWalletBalance("user1", common.D("10000"))

	// First fill: 0.1 BTC at 50000
	re.ApplyFill("user1", "BTCUSDT", SideLong,
		common.D("0.1"), common.D("50000"), common.D("1"))

	// Second fill: 0.1 BTC at 52000
	pos := re.ApplyFill("user1", "BTCUSDT", SideLong,
		common.D("0.1"), common.D("52000"), common.D("1"))

	if pos == nil {
		t.Fatal("Expected position")
	}

	// Weighted average: (0.1*50000 + 0.1*52000) / (0.1+0.1) = 51000
	expectedEntry := common.D("51000")
	if !pos.EntryPrice.Equal(expectedEntry) {
		t.Errorf("Expected entry price %s, got %s", expectedEntry, pos.EntryPrice)
	}
	expectedQty := common.D("0.2")
	if !pos.Quantity.Equal(expectedQty) {
		t.Errorf("Expected quantity %s, got %s", expectedQty, pos.Quantity)
	}
}

func TestCheckLiquidations_TriggersOnLowMargin(t *testing.T) {
	re := NewRiskEngine()
	re.SetSymbolConfig("BTCUSDT", defaultTestConfig())

	// Set up a position that will be underwater.
	re.UpdateWalletBalance("user1", common.D("100")) // Very low balance
	re.UpdateMarkPrice("BTCUSDT", common.D("50000"))

	// Create a long position directly.
	re.ApplyFill("user1", "BTCUSDT", SideLong,
		common.D("1"), common.D("50000"), decimal.Zero)

	// Now crash the price so the position is way underwater.
	re.UpdateMarkPrice("BTCUSDT", common.D("40000"))

	liquidations := re.CheckLiquidations()
	if len(liquidations) == 0 {
		t.Error("Expected at least one liquidation")
	}
}

func TestCheckLiquidations_SafePosition(t *testing.T) {
	re := NewRiskEngine()
	re.SetSymbolConfig("BTCUSDT", defaultTestConfig())

	// Well-funded position.
	re.UpdateWalletBalance("user1", common.D("1000000"))
	re.UpdateMarkPrice("BTCUSDT", common.D("50000"))

	re.ApplyFill("user1", "BTCUSDT", SideLong,
		common.D("0.1"), common.D("50000"), decimal.Zero)

	// Small price move - should not trigger liquidation.
	re.UpdateMarkPrice("BTCUSDT", common.D("49900"))

	liquidations := re.CheckLiquidations()
	if len(liquidations) != 0 {
		t.Errorf("Expected no liquidations, got %d", len(liquidations))
	}
}

func TestGetMarginState(t *testing.T) {
	re := NewRiskEngine()
	re.SetSymbolConfig("BTCUSDT", defaultTestConfig())
	re.UpdateWalletBalance("user1", common.D("10000"))
	re.UpdateMarkPrice("BTCUSDT", common.D("50000"))

	// Open a position.
	re.ApplyFill("user1", "BTCUSDT", SideLong,
		common.D("0.1"), common.D("50000"), decimal.Zero)

	state := re.GetMarginState("user1")

	if !state.WalletBalance.Equal(common.D("10000")) {
		t.Errorf("Expected wallet balance 10000, got %s", state.WalletBalance)
	}
	if state.UsedMargin.IsZero() {
		t.Error("Expected non-zero used margin")
	}
	if state.MaintenanceMargin.IsZero() {
		t.Error("Expected non-zero maintenance margin")
	}
}

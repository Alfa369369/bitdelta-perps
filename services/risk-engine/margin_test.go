package riskengine

import (
	"testing"

	"github.com/shopspring/decimal"
)

// defaultTiers returns the standard leverage tiers used across tests.
func defaultTiers() []LeverageTier {
	return []LeverageTier{
		{
			Tier:                  1,
			MaxNotional:           decimal.NewFromInt(50000),
			MaxLeverage:           125,
			MaintenanceMarginRate: decimal.RequireFromString("0.004"),
			MaintenanceAmount:     decimal.Zero,
		},
		{
			Tier:                  2,
			MaxNotional:           decimal.NewFromInt(250000),
			MaxLeverage:           100,
			MaintenanceMarginRate: decimal.RequireFromString("0.005"),
			MaintenanceAmount:     decimal.NewFromInt(50),
		},
		{
			Tier:                  3,
			MaxNotional:           decimal.NewFromInt(1000000),
			MaxLeverage:           50,
			MaintenanceMarginRate: decimal.RequireFromString("0.01"),
			MaintenanceAmount:     decimal.NewFromInt(1300),
		},
	}
}

// assertDecimalEqual is a test helper that compares two decimals within a
// tolerance to handle rounding, and fails the test with a descriptive
// message if they differ.
func assertDecimalEqual(t *testing.T, label string, expected, actual decimal.Decimal) {
	t.Helper()
	tolerance := decimal.RequireFromString("0.01")
	diff := expected.Sub(actual).Abs()
	if diff.GreaterThan(tolerance) {
		t.Errorf("%s: expected %s, got %s (diff: %s)", label, expected.StringFixed(8), actual.StringFixed(8), diff.StringFixed(8))
	}
}

// ---------------------------------------------------------------------------
// TestCalcInitialMargin
// ---------------------------------------------------------------------------

func TestCalcInitialMargin(t *testing.T) {
	t.Run("1 BTC at $50000, 10x leverage", func(t *testing.T) {
		qty := decimal.NewFromInt(1)
		price := decimal.NewFromInt(50000)
		leverage := 10

		im := CalcInitialMargin(qty, price, leverage)

		expected := decimal.NewFromInt(5000)
		assertDecimalEqual(t, "initial margin", expected, im)
	})

	t.Run("0.5 BTC at $60000, 20x leverage", func(t *testing.T) {
		qty := decimal.RequireFromString("0.5")
		price := decimal.NewFromInt(60000)
		leverage := 20

		im := CalcInitialMargin(qty, price, leverage)

		// 0.5 * 60000 / 20 = 1500
		expected := decimal.NewFromInt(1500)
		assertDecimalEqual(t, "initial margin", expected, im)
	})

	t.Run("zero leverage returns zero", func(t *testing.T) {
		qty := decimal.NewFromInt(1)
		price := decimal.NewFromInt(50000)
		im := CalcInitialMargin(qty, price, 0)
		if !im.IsZero() {
			t.Errorf("expected zero for zero leverage, got %s", im.String())
		}
	})

	t.Run("125x leverage", func(t *testing.T) {
		qty := decimal.NewFromInt(1)
		price := decimal.NewFromInt(50000)
		leverage := 125

		im := CalcInitialMargin(qty, price, leverage)

		// 50000 / 125 = 400
		expected := decimal.NewFromInt(400)
		assertDecimalEqual(t, "initial margin 125x", expected, im)
	})

	t.Run("fractional quantity", func(t *testing.T) {
		qty := decimal.RequireFromString("0.001")
		price := decimal.NewFromInt(50000)
		leverage := 10

		im := CalcInitialMargin(qty, price, leverage)

		// 0.001 * 50000 / 10 = 5
		expected := decimal.NewFromInt(5)
		assertDecimalEqual(t, "initial margin fractional", expected, im)
	})
}

// ---------------------------------------------------------------------------
// TestCalcMaintenanceMargin
// ---------------------------------------------------------------------------

func TestCalcMaintenanceMargin(t *testing.T) {
	tiers := defaultTiers()

	t.Run("tier 1: notional within 50000", func(t *testing.T) {
		// 1 BTC at 40000 = 40000 notional, falls in tier 1
		qty := decimal.NewFromInt(1)
		price := decimal.NewFromInt(40000)

		mm := CalcMaintenanceMargin(qty, price, tiers)

		// 40000 * 0.004 - 0 = 160
		expected := decimal.NewFromInt(160)
		assertDecimalEqual(t, "maintenance margin tier 1", expected, mm)
	})

	t.Run("tier 2: notional within 250000", func(t *testing.T) {
		// 2 BTC at 50000 = 100000 notional, falls in tier 2
		qty := decimal.NewFromInt(2)
		price := decimal.NewFromInt(50000)

		mm := CalcMaintenanceMargin(qty, price, tiers)

		// 100000 * 0.005 - 50 = 500 - 50 = 450
		expected := decimal.NewFromInt(450)
		assertDecimalEqual(t, "maintenance margin tier 2", expected, mm)
	})

	t.Run("tier 3: notional within 1000000", func(t *testing.T) {
		// 10 BTC at 50000 = 500000 notional, falls in tier 3
		qty := decimal.NewFromInt(10)
		price := decimal.NewFromInt(50000)

		mm := CalcMaintenanceMargin(qty, price, tiers)

		// 500000 * 0.01 - 1300 = 5000 - 1300 = 3700
		expected := decimal.NewFromInt(3700)
		assertDecimalEqual(t, "maintenance margin tier 3", expected, mm)
	})

	t.Run("notional exceeds all tiers: uses last tier", func(t *testing.T) {
		// 30 BTC at 50000 = 1500000 notional, exceeds tier 3
		qty := decimal.NewFromInt(30)
		price := decimal.NewFromInt(50000)

		mm := CalcMaintenanceMargin(qty, price, tiers)

		// 1500000 * 0.01 - 1300 = 15000 - 1300 = 13700
		expected := decimal.NewFromInt(13700)
		assertDecimalEqual(t, "maintenance margin beyond tiers", expected, mm)
	})

	t.Run("empty tiers returns zero", func(t *testing.T) {
		mm := CalcMaintenanceMargin(decimal.NewFromInt(1), decimal.NewFromInt(50000), nil)
		if !mm.IsZero() {
			t.Errorf("expected zero for empty tiers, got %s", mm.String())
		}
	})

	t.Run("boundary: exactly at tier 1 max notional", func(t *testing.T) {
		// 1 BTC at 50000 = 50000 notional, exactly at tier 1 max
		qty := decimal.NewFromInt(1)
		price := decimal.NewFromInt(50000)

		mm := CalcMaintenanceMargin(qty, price, tiers)

		// 50000 * 0.004 - 0 = 200
		expected := decimal.NewFromInt(200)
		assertDecimalEqual(t, "maintenance margin at tier 1 boundary", expected, mm)
	})
}

// ---------------------------------------------------------------------------
// TestCalcUnrealizedPnL
// ---------------------------------------------------------------------------

func TestCalcUnrealizedPnL(t *testing.T) {
	t.Run("long position profit", func(t *testing.T) {
		upnl := CalcUnrealizedPnL(SideLong, decimal.NewFromInt(1), decimal.NewFromInt(50000), decimal.NewFromInt(55000))

		// 1 * (55000 - 50000) = 5000
		expected := decimal.NewFromInt(5000)
		assertDecimalEqual(t, "long profit", expected, upnl)
	})

	t.Run("long position loss", func(t *testing.T) {
		upnl := CalcUnrealizedPnL(SideLong, decimal.NewFromInt(1), decimal.NewFromInt(50000), decimal.NewFromInt(48000))

		// 1 * (48000 - 50000) = -2000
		expected := decimal.NewFromInt(-2000)
		assertDecimalEqual(t, "long loss", expected, upnl)
	})

	t.Run("short position profit", func(t *testing.T) {
		upnl := CalcUnrealizedPnL(SideShort, decimal.NewFromInt(1), decimal.NewFromInt(50000), decimal.NewFromInt(45000))

		// 1 * (50000 - 45000) = 5000
		expected := decimal.NewFromInt(5000)
		assertDecimalEqual(t, "short profit", expected, upnl)
	})

	t.Run("short position loss", func(t *testing.T) {
		upnl := CalcUnrealizedPnL(SideShort, decimal.NewFromInt(1), decimal.NewFromInt(50000), decimal.NewFromInt(52000))

		// 1 * (50000 - 52000) = -2000
		expected := decimal.NewFromInt(-2000)
		assertDecimalEqual(t, "short loss", expected, upnl)
	})

	t.Run("fractional quantity", func(t *testing.T) {
		qty := decimal.RequireFromString("0.5")
		upnl := CalcUnrealizedPnL(SideLong, qty, decimal.NewFromInt(50000), decimal.NewFromInt(54000))

		// 0.5 * (54000 - 50000) = 2000
		expected := decimal.NewFromInt(2000)
		assertDecimalEqual(t, "fractional long profit", expected, upnl)
	})

	t.Run("unknown side returns zero", func(t *testing.T) {
		upnl := CalcUnrealizedPnL("Invalid", decimal.NewFromInt(1), decimal.NewFromInt(50000), decimal.NewFromInt(55000))
		if !upnl.IsZero() {
			t.Errorf("expected zero for unknown side, got %s", upnl.String())
		}
	})
}

// ---------------------------------------------------------------------------
// TestCalcLiquidationPrice
// ---------------------------------------------------------------------------

func TestCalcLiquidationPrice(t *testing.T) {
	t.Run("isolated long position", func(t *testing.T) {
		entryPrice := decimal.NewFromInt(50000)
		leverage := 10
		quantity := decimal.NewFromInt(1)
		mmRate := decimal.RequireFromString("0.004")

		isolatedMargin := CalcInitialMargin(quantity, entryPrice, leverage) // 5000

		liqPrice := CalcLiquidationPrice(SideLong, entryPrice, isolatedMargin, quantity, mmRate)

		// MM = 50000 * 0.004 = 200
		// marginBuffer = 5000 - 200 = 4800
		// liqPrice = 50000 - 4800 / 1 = 45200
		expected := decimal.NewFromInt(45200)
		assertDecimalEqual(t, "long liquidation price", expected, liqPrice)
	})

	t.Run("isolated short position", func(t *testing.T) {
		entryPrice := decimal.NewFromInt(50000)
		leverage := 10
		quantity := decimal.NewFromInt(1)
		mmRate := decimal.RequireFromString("0.004")

		isolatedMargin := CalcInitialMargin(quantity, entryPrice, leverage) // 5000

		liqPrice := CalcLiquidationPrice(SideShort, entryPrice, isolatedMargin, quantity, mmRate)

		// MM = 50000 * 0.004 = 200
		// marginBuffer = 5000 - 200 = 4800
		// liqPrice = 50000 + 4800 / 1 = 54800
		expected := decimal.NewFromInt(54800)
		assertDecimalEqual(t, "short liquidation price", expected, liqPrice)
	})

	t.Run("high leverage narrows liquidation distance", func(t *testing.T) {
		entryPrice := decimal.NewFromInt(50000)
		leverage := 100
		quantity := decimal.NewFromInt(1)
		mmRate := decimal.RequireFromString("0.005")

		isolatedMargin := CalcInitialMargin(quantity, entryPrice, leverage) // 500

		liqPrice := CalcLiquidationPrice(SideLong, entryPrice, isolatedMargin, quantity, mmRate)

		// MM = 50000 * 0.005 = 250
		// marginBuffer = 500 - 250 = 250
		// liqPrice = 50000 - 250 = 49750
		expected := decimal.NewFromInt(49750)
		assertDecimalEqual(t, "high leverage long liq price", expected, liqPrice)
	})

	t.Run("zero quantity returns zero", func(t *testing.T) {
		liqPrice := CalcLiquidationPrice(SideLong, decimal.NewFromInt(50000), decimal.NewFromInt(5000), decimal.Zero, decimal.RequireFromString("0.004"))
		if !liqPrice.IsZero() {
			t.Errorf("expected zero for zero quantity, got %s", liqPrice.String())
		}
	})

	t.Run("long liquidation price cannot be negative", func(t *testing.T) {
		// With very low leverage ratio relative to MM rate, margin buffer could
		// exceed entry price for a long position - should clamp to zero.
		entryPrice := decimal.NewFromInt(100)
		isolatedMargin := decimal.NewFromInt(200)
		quantity := decimal.NewFromInt(1)
		mmRate := decimal.RequireFromString("0.004")

		liqPrice := CalcLiquidationPrice(SideLong, entryPrice, isolatedMargin, quantity, mmRate)

		// MM = 100 * 0.004 = 0.4
		// marginBuffer = 200 - 0.4 = 199.6
		// liqPrice = 100 - 199.6 = -99.6 -> clamped to 0
		if liqPrice.IsNegative() {
			t.Errorf("liquidation price should not be negative, got %s", liqPrice.String())
		}
	})
}

// ---------------------------------------------------------------------------
// TestCalcMarginState
// ---------------------------------------------------------------------------

func TestCalcMarginState(t *testing.T) {
	tiers := defaultTiers()
	configs := map[string]SymbolRiskConfig{
		"BTCUSDT": {
			Symbol:      "BTCUSDT",
			MaxLeverage: 125,
			Tiers:       tiers,
		},
		"ETHUSDT": {
			Symbol:      "ETHUSDT",
			MaxLeverage: 100,
			Tiers:       tiers,
		},
	}

	markPrices := map[string]decimal.Decimal{
		"BTCUSDT": decimal.NewFromInt(51000),
		"ETHUSDT": decimal.NewFromInt(3100),
	}

	t.Run("single cross-margin position", func(t *testing.T) {
		positions := []Position{
			{
				UserID:     "user1",
				Symbol:     "BTCUSDT",
				Side:       SideLong,
				MarginMode: MarginModeCross,
				Quantity:   decimal.NewFromInt(1),
				EntryPrice: decimal.NewFromInt(50000),
				Leverage:   10,
			},
		}

		walletBalance := decimal.NewFromInt(10000)
		state := CalcMarginState(walletBalance, positions, decimal.Zero, markPrices, configs)

		// UPNL: 1 * (51000 - 50000) = 1000
		assertDecimalEqual(t, "unrealized pnl", decimal.NewFromInt(1000), state.UnrealizedPnL)

		// MarginBalance: 10000 + 1000 = 11000
		assertDecimalEqual(t, "margin balance", decimal.NewFromInt(11000), state.MarginBalance)

		// UsedMargin: abs(1 * 51000) / 10 = 5100
		assertDecimalEqual(t, "used margin", decimal.NewFromInt(5100), state.UsedMargin)

		// MaintenanceMargin: 51000 * 0.005 - 50 = 255 - 50 = 205
		// Notional = 51000, which is in tier 2 (50000 < 51000 <= 250000)
		assertDecimalEqual(t, "maintenance margin", decimal.NewFromInt(205), state.MaintenanceMargin)

		// AvailableBalance: 11000 - 5100 - 0 = 5900
		assertDecimalEqual(t, "available balance", decimal.NewFromInt(5900), state.AvailableBalance)

		// MarginRatio: 205 / 11000 = 0.01863...
		if state.MarginRatio < 0.018 || state.MarginRatio > 0.019 {
			t.Errorf("margin ratio expected ~0.0186, got %f", state.MarginRatio)
		}
	})

	t.Run("multiple cross-margin positions", func(t *testing.T) {
		positions := []Position{
			{
				UserID:     "user1",
				Symbol:     "BTCUSDT",
				Side:       SideLong,
				MarginMode: MarginModeCross,
				Quantity:   decimal.NewFromInt(1),
				EntryPrice: decimal.NewFromInt(50000),
				Leverage:   10,
			},
			{
				UserID:     "user1",
				Symbol:     "ETHUSDT",
				Side:       SideShort,
				MarginMode: MarginModeCross,
				Quantity:   decimal.NewFromInt(10),
				EntryPrice: decimal.NewFromInt(3000),
				Leverage:   20,
			},
		}

		walletBalance := decimal.NewFromInt(20000)
		state := CalcMarginState(walletBalance, positions, decimal.NewFromInt(500), markPrices, configs)

		// BTC UPNL: 1 * (51000 - 50000) = 1000
		// ETH UPNL: 10 * (3000 - 3100) = -1000
		// Total UPNL: 0
		assertDecimalEqual(t, "unrealized pnl", decimal.Zero, state.UnrealizedPnL)

		// MarginBalance: 20000 + 0 = 20000
		assertDecimalEqual(t, "margin balance", decimal.NewFromInt(20000), state.MarginBalance)

		// BTC UsedMargin: 51000 / 10 = 5100
		// ETH UsedMargin: (10 * 3100) / 20 = 1550
		// Total UsedMargin: 6650
		assertDecimalEqual(t, "used margin", decimal.NewFromInt(6650), state.UsedMargin)

		// AvailableBalance: 20000 - 6650 - 500 = 12850
		assertDecimalEqual(t, "available balance", decimal.NewFromInt(12850), state.AvailableBalance)

		// BTC MM: 51000 in tier 2 -> 51000 * 0.005 - 50 = 205
		// ETH MM: 10 * 3100 = 31000 in tier 1 -> 31000 * 0.004 - 0 = 124
		// Total MM: 329
		assertDecimalEqual(t, "maintenance margin", decimal.NewFromInt(329), state.MaintenanceMargin)

		// OrderMargin: 500
		assertDecimalEqual(t, "order margin", decimal.NewFromInt(500), state.OrderMargin)
	})

	t.Run("isolated positions excluded from cross state", func(t *testing.T) {
		positions := []Position{
			{
				UserID:     "user1",
				Symbol:     "BTCUSDT",
				Side:       SideLong,
				MarginMode: MarginModeCross,
				Quantity:   decimal.NewFromInt(1),
				EntryPrice: decimal.NewFromInt(50000),
				Leverage:   10,
			},
			{
				UserID:     "user1",
				Symbol:     "ETHUSDT",
				Side:       SideLong,
				MarginMode: MarginModeIsolated,
				Quantity:   decimal.NewFromInt(5),
				EntryPrice: decimal.NewFromInt(3000),
				Leverage:   20,
			},
		}

		walletBalance := decimal.NewFromInt(10000)
		state := CalcMarginState(walletBalance, positions, decimal.Zero, markPrices, configs)

		// Only BTC position should contribute to the margin state.
		// UPNL: 1 * (51000 - 50000) = 1000
		assertDecimalEqual(t, "unrealized pnl", decimal.NewFromInt(1000), state.UnrealizedPnL)

		// UsedMargin: 51000 / 10 = 5100
		assertDecimalEqual(t, "used margin", decimal.NewFromInt(5100), state.UsedMargin)
	})

	t.Run("no positions", func(t *testing.T) {
		walletBalance := decimal.NewFromInt(10000)
		state := CalcMarginState(walletBalance, nil, decimal.Zero, markPrices, configs)

		assertDecimalEqual(t, "wallet balance", walletBalance, state.WalletBalance)
		assertDecimalEqual(t, "margin balance", walletBalance, state.MarginBalance)
		assertDecimalEqual(t, "available balance", walletBalance, state.AvailableBalance)
		assertDecimalEqual(t, "unrealized pnl", decimal.Zero, state.UnrealizedPnL)
		assertDecimalEqual(t, "used margin", decimal.Zero, state.UsedMargin)
		assertDecimalEqual(t, "maintenance margin", decimal.Zero, state.MaintenanceMargin)

		if state.MarginRatio != 0 {
			t.Errorf("expected margin ratio 0, got %f", state.MarginRatio)
		}
	})

	t.Run("negative margin balance sets ratio to 1.0", func(t *testing.T) {
		// Large loss makes margin balance negative.
		positions := []Position{
			{
				UserID:     "user1",
				Symbol:     "BTCUSDT",
				Side:       SideLong,
				MarginMode: MarginModeCross,
				Quantity:   decimal.NewFromInt(1),
				EntryPrice: decimal.NewFromInt(50000),
				Leverage:   10,
			},
		}

		// Mark price dropped significantly.
		badPrices := map[string]decimal.Decimal{
			"BTCUSDT": decimal.NewFromInt(38000),
		}

		walletBalance := decimal.NewFromInt(5000)
		state := CalcMarginState(walletBalance, positions, decimal.Zero, badPrices, configs)

		// UPNL: 1 * (38000 - 50000) = -12000
		// MarginBalance: 5000 + (-12000) = -7000
		assertDecimalEqual(t, "unrealized pnl", decimal.NewFromInt(-12000), state.UnrealizedPnL)

		if state.MarginRatio < 1.0 {
			t.Errorf("expected margin ratio >= 1.0 for negative balance, got %f", state.MarginRatio)
		}
	})

	t.Run("currency is USDT", func(t *testing.T) {
		state := CalcMarginState(decimal.NewFromInt(1000), nil, decimal.Zero, markPrices, configs)
		if state.Currency != "USDT" {
			t.Errorf("expected currency USDT, got %s", state.Currency)
		}
	})
}

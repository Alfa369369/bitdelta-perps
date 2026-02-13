package riskengine

import (
	"github.com/shopspring/decimal"
)

// Side constants for position direction.
const (
	SideLong  = "Long"
	SideShort = "Short"
	SideBoth  = "Both"
)

// MarginMode constants.
const (
	MarginModeCross    = "Cross"
	MarginModeIsolated = "Isolated"
)

// LeverageTier defines a notional bracket for tiered margin calculations.
// Each tier specifies the maximum notional value that falls within this bracket,
// the maximum leverage allowed, the maintenance margin rate, and the maintenance
// amount (cumulative offset) used to compute the maintenance margin.
type LeverageTier struct {
	Tier                  int
	MaxNotional           decimal.Decimal
	MaxLeverage           int
	MaintenanceMarginRate decimal.Decimal
	MaintenanceAmount     decimal.Decimal
}

// SymbolRiskConfig holds the risk parameters for a tradable symbol.
type SymbolRiskConfig struct {
	Symbol             string
	MaxLeverage        int
	Tiers              []LeverageTier
	LiquidationFeeRate decimal.Decimal
}

// Position represents an open perpetual futures position.
type Position struct {
	PositionID       string
	UserID           string
	Symbol           string
	Side             string // SideLong, SideShort, or SideBoth
	MarginMode       string // MarginModeCross or MarginModeIsolated
	Quantity         decimal.Decimal
	EntryPrice       decimal.Decimal
	Leverage         int
	IsolatedMargin   decimal.Decimal
	UnrealizedPnL    decimal.Decimal
	RealizedPnL      decimal.Decimal
	LiquidationPrice decimal.Decimal
}

// MarginState aggregates the margin information for a user account.
type MarginState struct {
	UserID            string
	Currency          string
	WalletBalance     decimal.Decimal
	UnrealizedPnL     decimal.Decimal
	MarginBalance     decimal.Decimal
	AvailableBalance  decimal.Decimal
	UsedMargin        decimal.Decimal
	OrderMargin       decimal.Decimal
	MaintenanceMargin decimal.Decimal
	MarginRatio       float64
}

// CalcInitialMargin computes the initial margin required to open a position.
// initialMargin = abs(quantity * markPrice) / leverage
func CalcInitialMargin(quantity, markPrice decimal.Decimal, leverage int) decimal.Decimal {
	if leverage <= 0 {
		return decimal.Zero
	}
	notional := quantity.Mul(markPrice).Abs()
	return notional.Div(decimal.NewFromInt(int64(leverage)))
}

// CalcMaintenanceMargin computes the maintenance margin for a position using
// tiered brackets. It finds the tier whose MaxNotional contains the position's
// notional value, then applies:
//
//	MM = abs(quantity * markPrice) * maintenanceMarginRate - maintenanceAmount
func CalcMaintenanceMargin(quantity, markPrice decimal.Decimal, tiers []LeverageTier) decimal.Decimal {
	if len(tiers) == 0 {
		return decimal.Zero
	}

	notional := quantity.Mul(markPrice).Abs()

	// Find the applicable tier: the first tier whose MaxNotional >= notional.
	var tier LeverageTier
	found := false
	for _, t := range tiers {
		if notional.LessThanOrEqual(t.MaxNotional) {
			tier = t
			found = true
			break
		}
	}
	// If notional exceeds all tiers, use the last (highest) tier.
	if !found {
		tier = tiers[len(tiers)-1]
	}

	mm := notional.Mul(tier.MaintenanceMarginRate).Sub(tier.MaintenanceAmount)
	if mm.IsNegative() {
		return decimal.Zero
	}
	return mm
}

// CalcUnrealizedPnL computes the unrealized profit or loss for a position.
//
//	Long:  quantity * (markPrice - entryPrice)
//	Short: quantity * (entryPrice - markPrice)
func CalcUnrealizedPnL(side string, quantity, entryPrice, markPrice decimal.Decimal) decimal.Decimal {
	switch side {
	case SideLong:
		return quantity.Mul(markPrice.Sub(entryPrice))
	case SideShort:
		return quantity.Mul(entryPrice.Sub(markPrice))
	default:
		return decimal.Zero
	}
}

// CalcLiquidationPrice computes the liquidation price for an isolated-margin
// position. The formulas ensure that when mark price reaches the liquidation
// price, the position's remaining margin equals the maintenance margin.
//
//	Isolated Long:  liqPrice = entryPrice - (isolatedMargin - maintenanceMargin) / quantity
//	Isolated Short: liqPrice = entryPrice + (isolatedMargin - maintenanceMargin) / quantity
//
// For cross-margin positions, liquidation is determined at the account level,
// so this function is typically used only for isolated positions.
func CalcLiquidationPrice(side string, entryPrice, isolatedMargin, quantity decimal.Decimal, mmRate decimal.Decimal) decimal.Decimal {
	if quantity.IsZero() {
		return decimal.Zero
	}

	absQty := quantity.Abs()

	// Compute maintenance margin for the current notional at entry price.
	// For a simplified single-tier calculation: MM = notional * mmRate
	notional := absQty.Mul(entryPrice)
	mm := notional.Mul(mmRate)

	marginBuffer := isolatedMargin.Sub(mm)

	switch side {
	case SideLong:
		// Price must fall by marginBuffer / quantity to wipe out margin.
		liqPrice := entryPrice.Sub(marginBuffer.Div(absQty))
		if liqPrice.IsNegative() {
			return decimal.Zero
		}
		return liqPrice
	case SideShort:
		// Price must rise by marginBuffer / quantity to wipe out margin.
		liqPrice := entryPrice.Add(marginBuffer.Div(absQty))
		return liqPrice
	default:
		return decimal.Zero
	}
}

// CalcMarginState aggregates margin information across all of a user's
// cross-margin positions (isolated positions are excluded from the cross
// margin balance calculation).
//
// Fields:
//
//	WalletBalance     = provided wallet balance
//	UnrealizedPnL     = sum of unrealized PnL across cross-margin positions
//	MarginBalance     = WalletBalance + UnrealizedPnL
//	UsedMargin        = sum of initial margin for all cross-margin positions
//	OrderMargin       = margin reserved for open orders
//	MaintenanceMargin = sum of maintenance margin for all cross-margin positions
//	AvailableBalance  = MarginBalance - UsedMargin - OrderMargin
//	MarginRatio       = MaintenanceMargin / MarginBalance (0 if no margin balance)
func CalcMarginState(
	walletBalance decimal.Decimal,
	positions []Position,
	openOrderMargin decimal.Decimal,
	markPrices map[string]decimal.Decimal,
	configs map[string]SymbolRiskConfig,
) MarginState {
	totalUnrealizedPnL := decimal.Zero
	totalUsedMargin := decimal.Zero
	totalMaintenanceMargin := decimal.Zero

	for _, pos := range positions {
		// Only aggregate cross-margin positions into the account-level state.
		if pos.MarginMode != MarginModeCross {
			continue
		}

		markPrice, ok := markPrices[pos.Symbol]
		if !ok {
			continue
		}

		config, ok := configs[pos.Symbol]
		if !ok {
			continue
		}

		// Unrealized PnL for this position.
		upnl := CalcUnrealizedPnL(pos.Side, pos.Quantity, pos.EntryPrice, markPrice)
		totalUnrealizedPnL = totalUnrealizedPnL.Add(upnl)

		// Initial margin used by this position.
		im := CalcInitialMargin(pos.Quantity, markPrice, pos.Leverage)
		totalUsedMargin = totalUsedMargin.Add(im)

		// Maintenance margin for this position.
		mm := CalcMaintenanceMargin(pos.Quantity, markPrice, config.Tiers)
		totalMaintenanceMargin = totalMaintenanceMargin.Add(mm)
	}

	marginBalance := walletBalance.Add(totalUnrealizedPnL)
	availableBalance := marginBalance.Sub(totalUsedMargin).Sub(openOrderMargin)

	var marginRatio float64
	if marginBalance.IsPositive() {
		// marginRatio = maintenanceMargin / marginBalance
		ratio := totalMaintenanceMargin.Div(marginBalance)
		marginRatio, _ = ratio.Float64()
	} else if totalMaintenanceMargin.IsPositive() {
		// Margin balance is zero or negative but there is maintenance margin required.
		// This means the account is effectively liquidatable.
		marginRatio = 1.0
	}

	return MarginState{
		Currency:          "USDT",
		WalletBalance:     walletBalance,
		UnrealizedPnL:     totalUnrealizedPnL,
		MarginBalance:     marginBalance,
		AvailableBalance:  availableBalance,
		UsedMargin:        totalUsedMargin,
		OrderMargin:       openOrderMargin,
		MaintenanceMargin: totalMaintenanceMargin,
		MarginRatio:       marginRatio,
	}
}

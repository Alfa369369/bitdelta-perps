package riskengine

import (
	"fmt"
	"sync"

	"github.com/bitdelta/perps/libs/common"
	"github.com/shopspring/decimal"
)

// positionKey builds the composite map key for a position.
func positionKey(userID, symbol, side string) string {
	return userID + ":" + symbol + ":" + side
}

// LiquidationOrder represents a liquidation instruction emitted when a
// position's margin ratio breaches the maintenance threshold.
type LiquidationOrder struct {
	UserID          string
	Symbol          string
	Side            string
	Quantity        decimal.Decimal
	BankruptcyPrice decimal.Decimal
}

// RiskEngine is the core risk management component. It maintains in-memory
// state for positions, mark prices, wallet balances, and symbol configurations.
// All public methods are concurrency-safe.
type RiskEngine struct {
	mu sync.RWMutex

	// positions keyed by userID:symbol:side
	positions map[string]*Position

	// markPrices keyed by symbol
	markPrices map[string]decimal.Decimal

	// walletBalances keyed by userID
	walletBalances map[string]decimal.Decimal

	// configs keyed by symbol
	configs map[string]SymbolRiskConfig

	// Kill switches
	killSwitch map[string]bool // per-symbol kill switch
	globalKill bool
}

// NewRiskEngine creates and returns an initialized RiskEngine.
func NewRiskEngine() *RiskEngine {
	return &RiskEngine{
		positions:      make(map[string]*Position),
		markPrices:     make(map[string]decimal.Decimal),
		walletBalances: make(map[string]decimal.Decimal),
		configs:        make(map[string]SymbolRiskConfig),
		killSwitch:     make(map[string]bool),
	}
}

// UpdateMarkPrice sets the current mark price for a symbol.
func (re *RiskEngine) UpdateMarkPrice(symbol string, price decimal.Decimal) {
	re.mu.Lock()
	defer re.mu.Unlock()
	re.markPrices[symbol] = price
}

// UpdateWalletBalance sets the wallet balance for a user.
func (re *RiskEngine) UpdateWalletBalance(userID string, balance decimal.Decimal) {
	re.mu.Lock()
	defer re.mu.Unlock()
	re.walletBalances[userID] = balance
}

// SetSymbolConfig sets the risk configuration for a symbol.
func (re *RiskEngine) SetSymbolConfig(symbol string, config SymbolRiskConfig) {
	re.mu.Lock()
	defer re.mu.Unlock()
	re.configs[symbol] = config
}

// SetKillSwitch enables or disables the kill switch for a specific symbol.
// When a symbol is killed, no new orders can be placed for it.
func (re *RiskEngine) SetKillSwitch(symbol string, killed bool) {
	re.mu.Lock()
	defer re.mu.Unlock()
	re.killSwitch[symbol] = killed
}

// SetGlobalKill enables or disables the global kill switch.
// When enabled, no new orders can be placed for any symbol.
func (re *RiskEngine) SetGlobalKill(killed bool) {
	re.mu.Lock()
	defer re.mu.Unlock()
	re.globalKill = killed
}

// PreTradeCheck validates whether a new order should be accepted.
// It returns whether the order is approved, a rejection reason (if any),
// and the required margin for the trade.
//
// Checks performed:
//  1. Global kill switch
//  2. Per-symbol kill switch
//  3. Symbol configuration exists (trading enabled)
//  4. Leverage does not exceed the symbol's maximum
//  5. Position size limits (via tier max notional)
//  6. Reduce-only bypass (reduce-only orders skip margin checks)
//  7. Sufficient available balance for the required margin
func (re *RiskEngine) PreTradeCheck(
	userID, symbol, side string,
	quantity, price decimal.Decimal,
	leverage int,
	marginMode string,
	reduceOnly bool,
) (approved bool, rejectReason string, requiredMargin decimal.Decimal) {
	re.mu.RLock()
	defer re.mu.RUnlock()

	// 1. Global kill switch.
	if re.globalKill {
		return false, "trading halted: global kill switch active", decimal.Zero
	}

	// 2. Per-symbol kill switch.
	if re.killSwitch[symbol] {
		return false, fmt.Sprintf("trading halted: %s kill switch active", symbol), decimal.Zero
	}

	// 3. Symbol config must exist.
	config, ok := re.configs[symbol]
	if !ok {
		return false, fmt.Sprintf("symbol %s not configured for trading", symbol), decimal.Zero
	}

	// 4. Leverage check.
	if leverage > config.MaxLeverage {
		return false, fmt.Sprintf("leverage %d exceeds max %d for %s", leverage, config.MaxLeverage, symbol), decimal.Zero
	}
	if leverage <= 0 {
		return false, "leverage must be positive", decimal.Zero
	}

	// 5. Position size limit: notional must not exceed the highest tier.
	notional := quantity.Mul(price).Abs()
	if len(config.Tiers) > 0 {
		maxNotional := config.Tiers[len(config.Tiers)-1].MaxNotional
		if notional.GreaterThan(maxNotional) {
			return false, fmt.Sprintf("notional %s exceeds max %s for %s",
				notional.StringFixed(2), maxNotional.StringFixed(2), symbol), decimal.Zero
		}
	}

	// 6. Reduce-only orders don't require additional margin.
	if reduceOnly {
		return true, "", decimal.Zero
	}

	// 7. Compute required margin and check available balance.
	requiredMargin = CalcInitialMargin(quantity, price, leverage)

	// Get user's current margin state.
	marginState := re.calcMarginStateLocked(userID)

	if marginState.AvailableBalance.LessThan(requiredMargin) {
		return false, fmt.Sprintf("insufficient margin: required %s, available %s",
			requiredMargin.StringFixed(2), marginState.AvailableBalance.StringFixed(2)), requiredMargin
	}

	return true, "", requiredMargin
}

// calcMarginStateLocked computes the margin state for a user.
// Caller must hold at least a read lock on re.mu.
func (re *RiskEngine) calcMarginStateLocked(userID string) MarginState {
	walletBalance := re.walletBalances[userID]

	// Collect all positions for this user.
	var userPositions []Position
	for key, pos := range re.positions {
		if pos.UserID == userID {
			_ = key
			userPositions = append(userPositions, *pos)
		}
	}

	return CalcMarginState(walletBalance, userPositions, decimal.Zero, re.markPrices, re.configs)
}

// ApplyFill processes a trade fill, updating or creating a position.
// It computes the new weighted average entry price when adding to an
// existing position, updates unrealized PnL, and calculates the
// liquidation price for isolated positions.
//
// Returns the updated (or newly created) position.
func (re *RiskEngine) ApplyFill(
	userID, symbol, side string,
	quantity, price, feeAmount decimal.Decimal,
) *Position {
	re.mu.Lock()
	defer re.mu.Unlock()

	key := positionKey(userID, symbol, side)
	pos, exists := re.positions[key]

	if !exists || pos.Quantity.IsZero() {
		// Create new position.
		markPrice := re.markPrices[symbol]
		if markPrice.IsZero() {
			markPrice = price
		}

		config := re.configs[symbol]
		leverage := config.MaxLeverage
		if leverage <= 0 {
			leverage = 1
		}

		isolatedMargin := CalcInitialMargin(quantity, price, leverage)
		upnl := CalcUnrealizedPnL(side, quantity, price, markPrice)

		var mmRate decimal.Decimal
		if len(config.Tiers) > 0 {
			// Find applicable tier for liquidation price calculation.
			notional := quantity.Mul(price).Abs()
			for _, t := range config.Tiers {
				if notional.LessThanOrEqual(t.MaxNotional) {
					mmRate = t.MaintenanceMarginRate
					break
				}
			}
			if mmRate.IsZero() {
				mmRate = config.Tiers[len(config.Tiers)-1].MaintenanceMarginRate
			}
		}

		liqPrice := CalcLiquidationPrice(side, price, isolatedMargin, quantity, mmRate)

		pos = &Position{
			PositionID:       common.NewID(),
			UserID:           userID,
			Symbol:           symbol,
			Side:             side,
			MarginMode:       MarginModeCross,
			Quantity:         quantity,
			EntryPrice:       price,
			Leverage:         leverage,
			IsolatedMargin:   isolatedMargin,
			UnrealizedPnL:    upnl,
			RealizedPnL:      feeAmount.Neg(),
			LiquidationPrice: liqPrice,
		}
		re.positions[key] = pos
		return pos
	}

	// Adding to existing position: compute weighted average entry price.
	// newEntryPrice = (oldQty * oldEntry + fillQty * fillPrice) / (oldQty + fillQty)
	oldNotional := pos.Quantity.Mul(pos.EntryPrice)
	fillNotional := quantity.Mul(price)
	newQuantity := pos.Quantity.Add(quantity)

	if newQuantity.IsZero() {
		// Position is fully closed. Realize PnL.
		realizedPnL := CalcUnrealizedPnL(pos.Side, quantity, pos.EntryPrice, price).Neg()
		pos.RealizedPnL = pos.RealizedPnL.Add(realizedPnL).Sub(feeAmount)
		pos.Quantity = decimal.Zero
		pos.UnrealizedPnL = decimal.Zero
		pos.LiquidationPrice = decimal.Zero
		return pos
	}

	newEntryPrice := oldNotional.Add(fillNotional).Div(newQuantity)
	pos.Quantity = newQuantity
	pos.EntryPrice = newEntryPrice

	// Update realized PnL with fee.
	pos.RealizedPnL = pos.RealizedPnL.Sub(feeAmount)

	// Recalculate unrealized PnL with current mark price.
	markPrice := re.markPrices[symbol]
	if markPrice.IsZero() {
		markPrice = price
	}
	pos.UnrealizedPnL = CalcUnrealizedPnL(pos.Side, pos.Quantity, pos.EntryPrice, markPrice)

	// Recalculate isolated margin and liquidation price.
	pos.IsolatedMargin = CalcInitialMargin(pos.Quantity, pos.EntryPrice, pos.Leverage)

	config := re.configs[symbol]
	var mmRate decimal.Decimal
	if len(config.Tiers) > 0 {
		notional := pos.Quantity.Mul(pos.EntryPrice).Abs()
		for _, t := range config.Tiers {
			if notional.LessThanOrEqual(t.MaxNotional) {
				mmRate = t.MaintenanceMarginRate
				break
			}
		}
		if mmRate.IsZero() {
			mmRate = config.Tiers[len(config.Tiers)-1].MaintenanceMarginRate
		}
	}
	pos.LiquidationPrice = CalcLiquidationPrice(pos.Side, pos.EntryPrice, pos.IsolatedMargin, pos.Quantity, mmRate)

	return pos
}

// CheckLiquidations iterates all positions and returns liquidation orders
// for any position whose margin ratio has reached or exceeded 1.0.
//
// For cross-margin positions, the margin ratio is computed at the account
// level. For isolated positions, the margin ratio is computed per-position.
func (re *RiskEngine) CheckLiquidations() []LiquidationOrder {
	re.mu.RLock()
	defer re.mu.RUnlock()

	var liquidations []LiquidationOrder

	// Track which users we've already evaluated for cross-margin.
	crossMarginChecked := make(map[string]bool)

	for _, pos := range re.positions {
		if pos.Quantity.IsZero() {
			continue
		}

		markPrice, ok := re.markPrices[pos.Symbol]
		if !ok {
			continue
		}

		config, ok := re.configs[pos.Symbol]
		if !ok {
			continue
		}

		if pos.MarginMode == MarginModeIsolated {
			// Isolated position: check per-position margin ratio.
			mm := CalcMaintenanceMargin(pos.Quantity, markPrice, config.Tiers)
			upnl := CalcUnrealizedPnL(pos.Side, pos.Quantity, pos.EntryPrice, markPrice)
			posMarginBalance := pos.IsolatedMargin.Add(upnl)

			if posMarginBalance.IsZero() || (!posMarginBalance.IsPositive() || mm.Div(posMarginBalance).GreaterThanOrEqual(decimal.NewFromInt(1))) {
				bankruptcyPrice := calcBankruptcyPrice(pos.Side, pos.EntryPrice, pos.IsolatedMargin, pos.Quantity)
				liquidations = append(liquidations, LiquidationOrder{
					UserID:          pos.UserID,
					Symbol:          pos.Symbol,
					Side:            pos.Side,
					Quantity:        pos.Quantity,
					BankruptcyPrice: bankruptcyPrice,
				})
			}
		} else {
			// Cross-margin: check at account level (once per user).
			if crossMarginChecked[pos.UserID] {
				continue
			}
			crossMarginChecked[pos.UserID] = true

			state := re.calcMarginStateLocked(pos.UserID)
			if state.MarginRatio >= 1.0 {
				// Liquidate all cross-margin positions for this user.
				for _, p := range re.positions {
					if p.UserID == pos.UserID && p.MarginMode == MarginModeCross && !p.Quantity.IsZero() {
						mp := re.markPrices[p.Symbol]
						bankruptcyPrice := calcBankruptcyPrice(p.Side, p.EntryPrice, CalcInitialMargin(p.Quantity, mp, p.Leverage), p.Quantity)
						liquidations = append(liquidations, LiquidationOrder{
							UserID:          p.UserID,
							Symbol:          p.Symbol,
							Side:            p.Side,
							Quantity:        p.Quantity,
							BankruptcyPrice: bankruptcyPrice,
						})
					}
				}
			}
		}
	}

	return liquidations
}

// calcBankruptcyPrice computes the price at which the position's margin
// is fully consumed (margin balance = 0).
//
//	Long:  bankruptcyPrice = entryPrice - margin / quantity
//	Short: bankruptcyPrice = entryPrice + margin / quantity
func calcBankruptcyPrice(side string, entryPrice, margin, quantity decimal.Decimal) decimal.Decimal {
	if quantity.IsZero() {
		return decimal.Zero
	}
	absQty := quantity.Abs()

	switch side {
	case SideLong:
		bp := entryPrice.Sub(margin.Div(absQty))
		if bp.IsNegative() {
			return decimal.Zero
		}
		return bp
	case SideShort:
		return entryPrice.Add(margin.Div(absQty))
	default:
		return decimal.Zero
	}
}

// GetMarginState returns the current margin state for a user.
func (re *RiskEngine) GetMarginState(userID string) MarginState {
	re.mu.RLock()
	defer re.mu.RUnlock()

	state := re.calcMarginStateLocked(userID)
	state.UserID = userID
	return state
}

// GetPosition returns a copy of the position for the given user, symbol,
// and side. Returns nil if no position exists.
func (re *RiskEngine) GetPosition(userID, symbol, side string) *Position {
	re.mu.RLock()
	defer re.mu.RUnlock()

	key := positionKey(userID, symbol, side)
	pos, ok := re.positions[key]
	if !ok {
		return nil
	}

	// Return a copy to avoid data races.
	cp := *pos
	return &cp
}

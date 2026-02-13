package simulation

import (
	"fmt"
	"math/rand"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
	fundingengine "github.com/bitdelta/perps/services/funding-engine"
	"github.com/bitdelta/perps/services/ledger"
	matchingengine "github.com/bitdelta/perps/services/matching-engine"
	priceengine "github.com/bitdelta/perps/services/price-engine"
	riskengine "github.com/bitdelta/perps/services/risk-engine"
)

// SimConfig holds simulation parameters.
type SimConfig struct {
	Symbol          string
	NumUsers        int
	InitialBalance  decimal.Decimal // Starting USDT balance per user
	BasePrice       decimal.Decimal // Starting price (e.g., 50000 for BTC)
	PriceVolatility decimal.Decimal // Per-step price change std dev (e.g., 10.0)
	NumOrders       int             // Total orders to generate
	DefaultLeverage int
	MakerFeeRate    decimal.Decimal
	TakerFeeRate    decimal.Decimal
	LiquidationFee  decimal.Decimal
	Seed            int64
}

// DefaultSimConfig returns a reasonable default config.
func DefaultSimConfig() SimConfig {
	return SimConfig{
		Symbol:          "BTCUSDT",
		NumUsers:        10,
		InitialBalance:  common.D("100000"),
		BasePrice:       common.D("50000"),
		PriceVolatility: common.D("50"),
		NumOrders:       1000,
		DefaultLeverage: 10,
		MakerFeeRate:    common.D("0.0002"),
		TakerFeeRate:    common.D("0.0004"),
		LiquidationFee:  common.D("0.005"),
		Seed:            42,
	}
}

// SimResult holds the outcome of a simulation run.
type SimResult struct {
	OrdersPlaced          int
	OrdersFilled          int
	OrdersRejected        int
	TotalFills            int
	LiquidationsTriggered int
	FundingPayments       int
	InvariantErrors       []string
	FinalBalances         map[string]decimal.Decimal
	FinalPositions        map[string]*riskengine.Position
	Duration              time.Duration
}

// Harness orchestrates a full simulation wiring together all engines.
type Harness struct {
	config  SimConfig
	book    *matchingengine.OrderBook
	risk    *riskengine.RiskEngine
	ldgr    *ledger.Ledger
	price   *priceengine.PriceEngine
	fund    *fundingengine.FundingEngine
	rng     *rand.Rand
	userIDs []string
}

// NewHarness creates a simulation harness with all engines wired together.
func NewHarness(config SimConfig) *Harness {
	h := &Harness{
		config:  config,
		book:    matchingengine.NewOrderBook(config.Symbol),
		risk:    riskengine.NewRiskEngine(),
		ldgr:    ledger.NewLedger(),
		price:   priceengine.NewPriceEngine(),
		fund:    fundingengine.NewFundingEngine(fundingengine.DefaultConfig()),
		rng:     rand.New(rand.NewSource(config.Seed)),
		userIDs: make([]string, config.NumUsers),
	}

	// Configure risk engine with default tiers.
	h.risk.SetSymbolConfig(config.Symbol, riskengine.SymbolRiskConfig{
		Symbol:             config.Symbol,
		MaxLeverage:        125,
		LiquidationFeeRate: config.LiquidationFee,
		Tiers: []riskengine.LeverageTier{
			{Tier: 1, MaxNotional: common.D("50000"), MaxLeverage: 125, MaintenanceMarginRate: common.D("0.004"), MaintenanceAmount: common.D("0")},
			{Tier: 2, MaxNotional: common.D("250000"), MaxLeverage: 100, MaintenanceMarginRate: common.D("0.005"), MaintenanceAmount: common.D("50")},
			{Tier: 3, MaxNotional: common.D("1000000"), MaxLeverage: 50, MaintenanceMarginRate: common.D("0.01"), MaintenanceAmount: common.D("1300")},
		},
	})

	// Initialize system accounts (system accounts can go negative).
	h.ldgr.GetOrCreateAccount("exchange:deposit_pool:USDT", ledger.FundingPool, "USDT", "", "")
	h.ldgr.GetOrCreateAccount("exchange:fee_revenue:USDT", ledger.FeeRevenue, "USDT", "", "")
	h.ldgr.GetOrCreateAccount("exchange:insurance_fund:USDT", ledger.InsuranceFund, "USDT", "", "")
	h.ldgr.GetOrCreateAccount("exchange:liquidation_fee:USDT", ledger.LiquidationFeeRevenue, "USDT", "", "")
	h.ldgr.GetOrCreateAccount("exchange:funding_pool:USDT", ledger.FundingPool, "USDT", "", "")

	// Initialize users with balances.
	for i := 0; i < config.NumUsers; i++ {
		userID := fmt.Sprintf("user_%03d", i)
		h.userIDs[i] = userID

		accountID := fmt.Sprintf("user:%s:futures:USDT", userID)
		h.ldgr.GetOrCreateAccount(accountID, ledger.UserFutures, "USDT", userID, "")

		// Deposit initial balance: debit deposit pool, credit user account.
		_, err := h.ldgr.PostTransaction("deposit", uuid.New().String(), []ledger.PostingRequest{
			{AccountID: "exchange:deposit_pool:USDT", EntryType: ledger.Deposit, Debit: config.InitialBalance, Credit: common.Zero},
			{AccountID: accountID, EntryType: ledger.Deposit, Debit: common.Zero, Credit: config.InitialBalance},
		})
		if err != nil {
			panic("failed to deposit: " + err.Error())
		}

		h.risk.UpdateWalletBalance(userID, config.InitialBalance)
	}

	// Set initial mark price.
	h.risk.UpdateMarkPrice(config.Symbol, config.BasePrice)

	return h
}

// Run executes the full simulation.
func (h *Harness) Run() SimResult {
	start := time.Now()
	result := SimResult{
		FinalBalances:  make(map[string]decimal.Decimal),
		FinalPositions: make(map[string]*riskengine.Position),
	}

	currentPrice := h.config.BasePrice

	for i := 0; i < h.config.NumOrders; i++ {
		// Simulate price movement.
		currentPrice = h.simulatePriceMove(currentPrice)
		h.risk.UpdateMarkPrice(h.config.Symbol, currentPrice)

		// Update price engine with simulated venue data.
		h.price.UpdateVenueTick(priceengine.VenueTick{
			Venue:      "simulated",
			Symbol:     h.config.Symbol,
			BidPrice:   currentPrice.Sub(common.D("0.5")),
			AskPrice:   currentPrice.Add(common.D("0.5")),
			MidPrice:   currentPrice,
			LastPrice:  currentPrice,
			Volume24h:  common.D("1000000"),
			ReceivedAt: time.Now(),
		})

		// Check liquidations before placing new orders.
		liquidations := h.risk.CheckLiquidations()
		for _, liq := range liquidations {
			h.processLiquidation(liq, &result)
		}

		// Generate and place a random order.
		order := h.generateRandomOrder(currentPrice)
		if order == nil {
			result.OrdersRejected++
			continue
		}

		// Pre-trade risk check.
		approved, _, _ := h.risk.PreTradeCheck(
			order.UserID, h.config.Symbol,
			sideToString(order.Side), order.Quantity, order.Price,
			h.config.DefaultLeverage, "cross", order.ReduceOnly,
		)

		if !approved {
			result.OrdersRejected++
			continue
		}

		result.OrdersPlaced++

		// Place on matching engine.
		fills, _ := h.book.PlaceOrder(order)

		// Process fills.
		for _, fill := range fills {
			result.TotalFills++
			h.processFill(fill, &result)
		}

		// Periodic funding (every 100 orders as simulation shortcut).
		if i > 0 && i%100 == 0 {
			h.processFunding(currentPrice, &result)
		}
	}

	// Collect final state.
	for _, userID := range h.userIDs {
		accountID := fmt.Sprintf("user:%s:futures:USDT", userID)
		result.FinalBalances[userID] = h.ldgr.GetBalance(accountID)

		pos := h.risk.GetPosition(userID, h.config.Symbol, "Both")
		if pos != nil && pos.Quantity.IsPositive() {
			result.FinalPositions[userID] = pos
		}
	}

	// Validate invariants.
	result.InvariantErrors = h.validateInvariants()
	result.Duration = time.Since(start)

	return result
}

func (h *Harness) simulatePriceMove(current decimal.Decimal) decimal.Decimal {
	change := decimal.NewFromFloat(h.rng.NormFloat64()).Mul(h.config.PriceVolatility)
	newPrice := current.Add(change)
	if newPrice.LessThan(common.One) {
		newPrice = common.One
	}
	return newPrice.Round(2)
}

func (h *Harness) generateRandomOrder(currentPrice decimal.Decimal) *matchingengine.Order {
	userIdx := h.rng.Intn(h.config.NumUsers)
	userID := h.userIDs[userIdx]

	side := matchingengine.Buy
	if h.rng.Float64() > 0.5 {
		side = matchingengine.Sell
	}

	qty := decimal.NewFromFloat(0.001 + h.rng.Float64()*0.499).Round(3)

	isMarket := h.rng.Float64() < 0.3

	var price decimal.Decimal
	var orderType matchingengine.OrderType

	if isMarket {
		orderType = matchingengine.Market
		price = common.Zero
	} else {
		orderType = matchingengine.Limit
		offset := decimal.NewFromFloat((h.rng.Float64() - 0.5) * 0.01).Mul(currentPrice)
		price = currentPrice.Add(offset).Round(2)
		if price.LessThanOrEqual(common.Zero) {
			price = common.D("0.01")
		}
	}

	return &matchingengine.Order{
		ID:           uuid.New().String(),
		UserID:       userID,
		Symbol:       h.config.Symbol,
		Side:         side,
		Type:         orderType,
		Price:        price,
		Quantity:     qty,
		RemainingQty: qty,
		TimeInForce:  matchingengine.GTC,
		Timestamp:    time.Now(),
	}
}

func (h *Harness) processFill(fill matchingengine.Fill, result *SimResult) {
	result.OrdersFilled++

	notional := fill.Price.Mul(fill.Quantity)
	makerFee := notional.Mul(h.config.MakerFeeRate)
	takerFee := notional.Mul(h.config.TakerFeeRate)

	var makerSide, takerSide string
	if fill.TakerSide == matchingengine.Buy {
		takerSide = "Long"
		makerSide = "Short"
	} else {
		takerSide = "Short"
		makerSide = "Long"
	}

	h.risk.ApplyFill(fill.MakerUserID, h.config.Symbol, makerSide, fill.Quantity, fill.Price, makerFee)
	h.risk.ApplyFill(fill.TakerUserID, h.config.Symbol, takerSide, fill.Quantity, fill.Price, takerFee)

	makerAccount := fmt.Sprintf("user:%s:futures:USDT", fill.MakerUserID)
	takerAccount := fmt.Sprintf("user:%s:futures:USDT", fill.TakerUserID)
	feeAccount := "exchange:fee_revenue:USDT"

	if makerFee.IsPositive() {
		h.ldgr.PostTransaction("trading_fee", fill.TradeID+":maker_fee", []ledger.PostingRequest{
			{AccountID: makerAccount, EntryType: ledger.TradingFee, Debit: makerFee, Credit: common.Zero},
			{AccountID: feeAccount, EntryType: ledger.TradingFee, Debit: common.Zero, Credit: makerFee},
		})
	}

	if takerFee.IsPositive() {
		h.ldgr.PostTransaction("trading_fee", fill.TradeID+":taker_fee", []ledger.PostingRequest{
			{AccountID: takerAccount, EntryType: ledger.TradingFee, Debit: takerFee, Credit: common.Zero},
			{AccountID: feeAccount, EntryType: ledger.TradingFee, Debit: common.Zero, Credit: takerFee},
		})
	}

	makerBal := h.ldgr.GetBalance(makerAccount)
	takerBal := h.ldgr.GetBalance(takerAccount)
	h.risk.UpdateWalletBalance(fill.MakerUserID, makerBal)
	h.risk.UpdateWalletBalance(fill.TakerUserID, takerBal)
}

func (h *Harness) processLiquidation(liq riskengine.LiquidationOrder, result *SimResult) {
	result.LiquidationsTriggered++

	liqSide := matchingengine.Buy
	if liq.Side == "Long" {
		liqSide = matchingengine.Sell
	}

	liqOrder := &matchingengine.Order{
		ID:            uuid.New().String(),
		UserID:        liq.UserID,
		Symbol:        h.config.Symbol,
		Side:          liqSide,
		Type:          matchingengine.Market,
		Quantity:      liq.Quantity,
		RemainingQty:  liq.Quantity,
		IsLiquidation: true,
		Timestamp:     time.Now(),
	}

	fills, _ := h.book.PlaceOrder(liqOrder)

	for _, fill := range fills {
		result.TotalFills++

		var pnl decimal.Decimal
		if liq.Side == "Long" {
			pnl = fill.Quantity.Mul(fill.Price.Sub(liq.BankruptcyPrice))
		} else {
			pnl = fill.Quantity.Mul(liq.BankruptcyPrice.Sub(fill.Price))
		}

		userAccount := fmt.Sprintf("user:%s:futures:USDT", liq.UserID)
		liqFee := fill.Price.Mul(fill.Quantity).Mul(h.config.LiquidationFee)

		entries := []ledger.PostingRequest{
			{AccountID: userAccount, EntryType: ledger.Liquidation, Debit: liqFee, Credit: common.Zero},
			{AccountID: "exchange:liquidation_fee:USDT", EntryType: ledger.LiquidationFee, Debit: common.Zero, Credit: liqFee},
		}

		if pnl.IsPositive() {
			entries = append(entries,
				ledger.PostingRequest{AccountID: userAccount, EntryType: ledger.InsuranceContribution, Debit: pnl, Credit: common.Zero},
				ledger.PostingRequest{AccountID: "exchange:insurance_fund:USDT", EntryType: ledger.InsuranceContribution, Debit: common.Zero, Credit: pnl},
			)
		}

		h.ldgr.PostTransaction("liquidation", fill.TradeID, entries)

		h.risk.ApplyFill(liq.UserID, h.config.Symbol, liq.Side, fill.Quantity.Neg(), fill.Price, common.Zero)

		bal := h.ldgr.GetBalance(userAccount)
		h.risk.UpdateWalletBalance(liq.UserID, bal)
	}
}

func (h *Harness) processFunding(markPrice decimal.Decimal, result *SimResult) {
	indexPrice := h.price.GetIndexPrice(h.config.Symbol)
	if indexPrice.IsZero() {
		indexPrice = markPrice
	}

	h.fund.AddPremiumSample(h.config.Symbol, markPrice, indexPrice)

	rate := h.fund.ComputeFundingRate(h.config.Symbol)
	// Set mark price on the rate for payment computation.
	rate.MarkPrice = markPrice

	if rate.Rate.IsZero() {
		return
	}

	var positions []fundingengine.Position
	for _, userID := range h.userIDs {
		pos := h.risk.GetPosition(userID, h.config.Symbol, "Both")
		if pos != nil && pos.Quantity.IsPositive() {
			side := "Long"
			if pos.Side == "Short" {
				side = "Short"
			}
			positions = append(positions, fundingengine.Position{
				UserID:   userID,
				Symbol:   h.config.Symbol,
				Side:     side,
				Quantity: pos.Quantity,
			})
		}
	}

	payments := h.fund.ComputePayments(h.config.Symbol, rate, positions)

	for _, payment := range payments {
		result.FundingPayments++

		userAccount := fmt.Sprintf("user:%s:futures:USDT", payment.UserID)
		fundingPool := "exchange:funding_pool:USDT"

		if payment.PaymentAmount.IsPositive() {
			h.ldgr.PostTransaction("funding", payment.PaymentID, []ledger.PostingRequest{
				{AccountID: userAccount, EntryType: ledger.FundingPayment, Debit: payment.PaymentAmount, Credit: common.Zero},
				{AccountID: fundingPool, EntryType: ledger.FundingPayment, Debit: common.Zero, Credit: payment.PaymentAmount},
			})
		} else if payment.PaymentAmount.IsNegative() {
			amt := payment.PaymentAmount.Abs()
			h.ldgr.PostTransaction("funding", payment.PaymentID, []ledger.PostingRequest{
				{AccountID: fundingPool, EntryType: ledger.FundingPayment, Debit: amt, Credit: common.Zero},
				{AccountID: userAccount, EntryType: ledger.FundingPayment, Debit: common.Zero, Credit: amt},
			})
		}

		bal := h.ldgr.GetBalance(userAccount)
		h.risk.UpdateWalletBalance(payment.UserID, bal)
	}
}

func (h *Harness) validateInvariants() []string {
	var errors []string

	// 1. Ledger must be balanced.
	if err := h.ldgr.ValidateInvariant(); err != nil {
		errors = append(errors, "LEDGER IMBALANCE: "+err.Error())
	}

	// 2. No user balance should be negative.
	for _, userID := range h.userIDs {
		accountID := fmt.Sprintf("user:%s:futures:USDT", userID)
		bal := h.ldgr.GetBalance(accountID)
		if bal.IsNegative() {
			errors = append(errors, fmt.Sprintf("NEGATIVE BALANCE: %s has %s", userID, bal.String()))
		}
	}

	// 3. Conservation: user balances + system revenues = total deposits.
	totalDeposits := h.config.InitialBalance.Mul(decimal.NewFromInt(int64(h.config.NumUsers)))
	totalUserBalances := common.Zero
	for _, userID := range h.userIDs {
		accountID := fmt.Sprintf("user:%s:futures:USDT", userID)
		totalUserBalances = totalUserBalances.Add(h.ldgr.GetBalance(accountID))
	}
	feeRevenue := h.ldgr.GetBalance("exchange:fee_revenue:USDT")
	insuranceFund := h.ldgr.GetBalance("exchange:insurance_fund:USDT")
	liqFees := h.ldgr.GetBalance("exchange:liquidation_fee:USDT")
	fundingPool := h.ldgr.GetBalance("exchange:funding_pool:USDT")

	totalAccounted := totalUserBalances.Add(feeRevenue).Add(insuranceFund).Add(liqFees).Add(fundingPool)

	if !totalAccounted.Equal(totalDeposits) {
		diff := totalAccounted.Sub(totalDeposits).Abs()
		if diff.GreaterThan(common.D("0.01")) {
			errors = append(errors, fmt.Sprintf(
				"CONSERVATION VIOLATION: accounted=%s, deposits=%s, diff=%s",
				totalAccounted.String(), totalDeposits.String(), diff.String(),
			))
		}
	}

	return errors
}

func sideToString(s matchingengine.Side) string {
	if s == matchingengine.Buy {
		return "Long"
	}
	return "Short"
}

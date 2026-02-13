package fundingengine

import (
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
)

// FundingConfig holds the parameters that govern funding rate computation.
type FundingConfig struct {
	// IntervalHours is the number of hours between funding settlements (typically 8).
	IntervalHours int

	// InterestRate is the fixed interest rate component per interval.
	// Default: 0.0001 (0.01%).
	InterestRate decimal.Decimal

	// MaxFundingRate is the absolute cap on the computed funding rate.
	// Default: 0.0075 (0.75%).
	MaxFundingRate decimal.Decimal

	// PremiumClamp is the symmetric clamp applied to (interestRate - premiumIndex)
	// before adding it back to the premium index.
	// Default: 0.0005 (0.05%).
	PremiumClamp decimal.Decimal
}

// DefaultConfig returns a FundingConfig with production defaults modeled
// after industry-standard perpetual futures exchanges.
func DefaultConfig() FundingConfig {
	return FundingConfig{
		IntervalHours:  8,
		InterestRate:   common.D("0.0001"),
		MaxFundingRate: common.D("0.0075"),
		PremiumClamp:   common.D("0.0005"),
	}
}

// FundingRate represents the computed funding rate for a symbol at a specific
// funding interval.
type FundingRate struct {
	Symbol          string
	Rate            decimal.Decimal
	PremiumIndex    decimal.Decimal
	MarkPrice       decimal.Decimal
	IntervalNumber  int64
	FundingTime     time.Time
	NextFundingTime time.Time
}

// FundingPayment represents a single funding payment applied to a user's
// position at settlement time.
type FundingPayment struct {
	PaymentID        string
	UserID           string
	Symbol           string
	PositionSide     string
	PositionQuantity decimal.Decimal
	MarkPrice        decimal.Decimal
	FundingRate      decimal.Decimal
	PaymentAmount    decimal.Decimal
	IntervalNumber   int64
	FundingTime      time.Time
}

// Position represents an open position for funding calculation purposes.
// Quantity is always positive; Side indicates direction.
type Position struct {
	UserID   string
	Symbol   string
	Side     string // "Long" or "Short"
	Quantity decimal.Decimal
}

// FundingEngine computes funding rates and payments for perpetual futures.
//
// Premium samples are collected throughout a funding interval (e.g., every
// second or every trade). At the end of the interval, the engine averages
// the samples into a premium index and derives the funding rate using the
// standard formula:
//
//	premiumIndex  = mean(premiumSamples)
//	clampedDelta  = clamp(interestRate - premiumIndex, -premiumClamp, +premiumClamp)
//	fundingRate   = clamp(premiumIndex + clampedDelta, -maxFundingRate, +maxFundingRate)
//
// A positive funding rate means longs pay shorts; a negative rate means
// shorts pay longs.
type FundingEngine struct {
	config           FundingConfig
	premiumSamples   map[string][]decimal.Decimal // symbol -> rolling premium samples
	lastFundingRates map[string]FundingRate        // symbol -> last computed rate
	intervalNumber   map[string]int64              // symbol -> interval counter
	mu               sync.RWMutex
}

// NewFundingEngine creates a new FundingEngine with the given configuration.
func NewFundingEngine(config FundingConfig) *FundingEngine {
	return &FundingEngine{
		config:           config,
		premiumSamples:   make(map[string][]decimal.Decimal),
		lastFundingRates: make(map[string]FundingRate),
		intervalNumber:   make(map[string]int64),
	}
}

// AddPremiumSample records a single premium observation for a symbol.
//
// The premium is calculated as: (markPrice - indexPrice) / indexPrice
//
// This should be called periodically throughout each funding interval
// (e.g., once per second, or on each trade) to build up a representative
// sample of the basis. Division by zero when indexPrice is zero is guarded
// against by recording a zero premium.
func (fe *FundingEngine) AddPremiumSample(symbol string, markPrice, indexPrice decimal.Decimal) {
	fe.mu.Lock()
	defer fe.mu.Unlock()

	premium := common.Zero
	if !indexPrice.IsZero() {
		premium = markPrice.Sub(indexPrice).Div(indexPrice)
	}

	fe.premiumSamples[symbol] = append(fe.premiumSamples[symbol], premium)
}

// ComputePremiumIndex returns the time-weighted average of all premium
// samples collected for the symbol during the current funding interval.
// If no samples have been recorded, the premium index is zero.
func (fe *FundingEngine) ComputePremiumIndex(symbol string) decimal.Decimal {
	fe.mu.RLock()
	defer fe.mu.RUnlock()

	return fe.computePremiumIndexLocked(symbol)
}

// computePremiumIndexLocked is the lock-free inner implementation.
func (fe *FundingEngine) computePremiumIndexLocked(symbol string) decimal.Decimal {
	samples := fe.premiumSamples[symbol]
	if len(samples) == 0 {
		return common.Zero
	}

	sum := common.Zero
	for _, s := range samples {
		sum = sum.Add(s)
	}

	return sum.Div(decimal.NewFromInt(int64(len(samples))))
}

// ComputeFundingRate finalizes the funding rate for the current interval.
//
// The formula is:
//
//	premiumIndex  = average(premiumSamples)
//	clampedDelta  = clamp(interestRate - premiumIndex, -premiumClamp, +premiumClamp)
//	fundingRate   = clamp(premiumIndex + clampedDelta, -maxFundingRate, +maxFundingRate)
//
// After computation, the premium samples for the symbol are cleared and the
// interval counter is incremented, preparing the engine for the next interval.
func (fe *FundingEngine) ComputeFundingRate(symbol string) FundingRate {
	fe.mu.Lock()
	defer fe.mu.Unlock()

	premiumIndex := fe.computePremiumIndexLocked(symbol)

	// clampedDelta = clamp(interestRate - premiumIndex, -clamp, +clamp)
	delta := fe.config.InterestRate.Sub(premiumIndex)
	clampedDelta := common.ClampD(delta, fe.config.PremiumClamp.Neg(), fe.config.PremiumClamp)

	// fundingRate = clamp(premiumIndex + clampedDelta, -maxRate, +maxRate)
	rate := common.ClampD(
		premiumIndex.Add(clampedDelta),
		fe.config.MaxFundingRate.Neg(),
		fe.config.MaxFundingRate,
	)

	now := time.Now()
	intervalDuration := time.Duration(fe.config.IntervalHours) * time.Hour
	nextFunding := now.Add(intervalDuration)

	fe.intervalNumber[symbol]++
	interval := fe.intervalNumber[symbol]

	// Determine a representative mark price from samples. If premium samples
	// exist we cannot reconstruct mark price from premiums alone, so we store
	// zero and expect the caller to supply it via the returned struct's
	// MarkPrice field or via ComputePayments. The mark price in the FundingRate
	// is informational and will be set by the caller when broadcasting.
	fr := FundingRate{
		Symbol:          symbol,
		Rate:            rate,
		PremiumIndex:    premiumIndex,
		MarkPrice:       common.Zero,
		IntervalNumber:  interval,
		FundingTime:     now,
		NextFundingTime: nextFunding,
	}

	fe.lastFundingRates[symbol] = fr

	// Clear premium samples for the next interval.
	delete(fe.premiumSamples, symbol)

	return fr
}

// ComputePayments calculates the funding payment for every open position
// given the funding rate and current mark price embedded in the rate.
//
// Payment formula:
//
//	paymentAmount = positionQuantity * markPrice * fundingRate
//
// Sign convention (industry standard):
//   - When fundingRate > 0: longs pay (positive payment), shorts receive (negative payment).
//   - When fundingRate < 0: shorts pay (positive payment), longs receive (negative payment).
//
// A positive PaymentAmount means the user owes funds; a negative amount
// means the user receives funds.
func (fe *FundingEngine) ComputePayments(symbol string, rate FundingRate, positions []Position) []FundingPayment {
	payments := make([]FundingPayment, 0, len(positions))

	for _, pos := range positions {
		// Base payment = quantity * markPrice * rate.
		// This is the absolute notional funding amount before sign adjustment.
		paymentAmount := pos.Quantity.Mul(rate.MarkPrice).Mul(rate.Rate)

		// Apply sign convention:
		// Longs pay when rate > 0 (paymentAmount stays positive).
		// Shorts receive when rate > 0 (paymentAmount negated).
		// The reverse applies when rate < 0.
		if pos.Side == "Short" {
			paymentAmount = paymentAmount.Neg()
		}

		payments = append(payments, FundingPayment{
			PaymentID:        common.NewID(),
			UserID:           pos.UserID,
			Symbol:           symbol,
			PositionSide:     pos.Side,
			PositionQuantity: pos.Quantity,
			MarkPrice:        rate.MarkPrice,
			FundingRate:      rate.Rate,
			PaymentAmount:    paymentAmount,
			IntervalNumber:   rate.IntervalNumber,
			FundingTime:      rate.FundingTime,
		})
	}

	return payments
}

// GetLastFundingRate returns the most recently computed funding rate for a
// symbol. The second return value is false if no rate has been computed yet.
func (fe *FundingEngine) GetLastFundingRate(symbol string) (FundingRate, bool) {
	fe.mu.RLock()
	defer fe.mu.RUnlock()

	rate, ok := fe.lastFundingRates[symbol]
	return rate, ok
}

// GetEstimatedFundingRate returns an estimate of the upcoming funding rate
// based on the premium samples collected so far in the current interval.
// This is simply the current premium index (average of collected samples).
func (fe *FundingEngine) GetEstimatedFundingRate(symbol string) decimal.Decimal {
	fe.mu.RLock()
	defer fe.mu.RUnlock()

	return fe.computePremiumIndexLocked(symbol)
}

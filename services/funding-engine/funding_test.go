package fundingengine

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
)

// --- Helpers ----------------------------------------------------------------

// assertDecimalEqual fails the test if got != want (exact decimal equality).
func assertDecimalEqual(t *testing.T, label string, got, want decimal.Decimal) {
	t.Helper()
	if !got.Equal(want) {
		t.Errorf("%s: got %s, want %s", label, got.String(), want.String())
	}
}

// assertDecimalNear fails if |got - want| > tolerance.
func assertDecimalNear(t *testing.T, label string, got, want, tolerance decimal.Decimal) {
	t.Helper()
	diff := got.Sub(want).Abs()
	if diff.GreaterThan(tolerance) {
		t.Errorf("%s: got %s, want %s (tolerance %s, diff %s)",
			label, got.String(), want.String(), tolerance.String(), diff.String())
	}
}

// newTestEngine returns a FundingEngine with default config.
func newTestEngine() *FundingEngine {
	return NewFundingEngine(DefaultConfig())
}

// eps is a small tolerance used for floating-point-like decimal comparisons.
var eps = common.D("0.0000000001")

// --- Tests ------------------------------------------------------------------

func TestComputePremiumIndex_NoSamples(t *testing.T) {
	fe := newTestEngine()
	idx := fe.ComputePremiumIndex("BTCUSD")
	assertDecimalEqual(t, "premiumIndex", idx, common.Zero)
}

func TestComputePremiumIndex_WithSamples(t *testing.T) {
	fe := newTestEngine()

	// markPrice = 40200, indexPrice = 40000 => premium = 200/40000 = 0.005
	fe.AddPremiumSample("BTCUSD", common.D("40200"), common.D("40000"))
	// markPrice = 40100, indexPrice = 40000 => premium = 100/40000 = 0.0025
	fe.AddPremiumSample("BTCUSD", common.D("40100"), common.D("40000"))
	// markPrice = 40000, indexPrice = 40000 => premium = 0
	fe.AddPremiumSample("BTCUSD", common.D("40000"), common.D("40000"))

	// Expected average: (0.005 + 0.0025 + 0) / 3 = 0.0025
	idx := fe.ComputePremiumIndex("BTCUSD")
	assertDecimalEqual(t, "premiumIndex", idx, common.D("0.0025"))
}

func TestComputePremiumIndex_ZeroIndexPrice(t *testing.T) {
	fe := newTestEngine()

	// Index price is zero; premium should default to zero (no division by zero).
	fe.AddPremiumSample("BTCUSD", common.D("40000"), common.Zero)
	idx := fe.ComputePremiumIndex("BTCUSD")
	assertDecimalEqual(t, "premiumIndex", idx, common.Zero)
}

func TestComputeFundingRate_Neutral(t *testing.T) {
	// When mark ≈ index the premium is near zero.
	// fundingRate ≈ premiumIndex + clamp(interestRate - premiumIndex, -0.0005, 0.0005)
	// With premiumIndex ~ 0:
	//   clampedDelta = clamp(0.0001 - 0, -0.0005, 0.0005) = 0.0001
	//   fundingRate  = clamp(0 + 0.0001, -0.0075, 0.0075) = 0.0001
	fe := newTestEngine()

	// Mark ≈ index  => premium ≈ 0.
	fe.AddPremiumSample("BTCUSD", common.D("40000"), common.D("40000"))
	fe.AddPremiumSample("BTCUSD", common.D("40000"), common.D("40000"))

	rate := fe.ComputeFundingRate("BTCUSD")

	assertDecimalEqual(t, "symbol", decimal.NewFromInt(0),
		decimal.NewFromInt(0)) // placeholder; checked below
	if rate.Symbol != "BTCUSD" {
		t.Errorf("symbol: got %s, want BTCUSD", rate.Symbol)
	}

	assertDecimalEqual(t, "premiumIndex", rate.PremiumIndex, common.Zero)
	assertDecimalEqual(t, "fundingRate", rate.Rate, common.D("0.0001"))
}

func TestComputeFundingRate_PositivePremium(t *testing.T) {
	// Mark > index: positive premium => positive rate => longs pay shorts.
	//
	// Samples: premium = (40400 - 40000) / 40000 = 0.01 each
	// premiumIndex  = 0.01
	// clampedDelta  = clamp(0.0001 - 0.01, -0.0005, 0.0005) = -0.0005
	// fundingRate   = clamp(0.01 + (-0.0005), -0.0075, 0.0075) = clamp(0.0095, ...) = 0.0075 (capped)
	//
	// Let's use a milder premium instead:
	// premium = (40040 - 40000) / 40000 = 0.001
	// premiumIndex = 0.001
	// clampedDelta = clamp(0.0001 - 0.001, -0.0005, 0.0005) = clamp(-0.0009, ...) = -0.0005
	// fundingRate  = clamp(0.001 + (-0.0005), ...) = clamp(0.0005, ...) = 0.0005

	fe := newTestEngine()
	fe.AddPremiumSample("BTCUSD", common.D("40040"), common.D("40000"))
	fe.AddPremiumSample("BTCUSD", common.D("40040"), common.D("40000"))

	rate := fe.ComputeFundingRate("BTCUSD")

	assertDecimalEqual(t, "premiumIndex", rate.PremiumIndex, common.D("0.001"))
	assertDecimalEqual(t, "fundingRate", rate.Rate, common.D("0.0005"))

	if !rate.Rate.IsPositive() {
		t.Error("expected positive funding rate when mark > index")
	}
}

func TestComputeFundingRate_NegativePremium(t *testing.T) {
	// Mark < index: negative premium => negative rate => shorts pay longs.
	//
	// premium = (39960 - 40000) / 40000 = -0.001
	// premiumIndex = -0.001
	// clampedDelta = clamp(0.0001 - (-0.001), -0.0005, 0.0005) = clamp(0.0011, ...) = 0.0005
	// fundingRate  = clamp(-0.001 + 0.0005, ...) = clamp(-0.0005, ...) = -0.0005

	fe := newTestEngine()
	fe.AddPremiumSample("BTCUSD", common.D("39960"), common.D("40000"))
	fe.AddPremiumSample("BTCUSD", common.D("39960"), common.D("40000"))

	rate := fe.ComputeFundingRate("BTCUSD")

	assertDecimalEqual(t, "premiumIndex", rate.PremiumIndex, common.D("-0.001"))
	assertDecimalEqual(t, "fundingRate", rate.Rate, common.D("-0.0005"))

	if !rate.Rate.IsNegative() {
		t.Error("expected negative funding rate when mark < index")
	}
}

func TestComputeFundingRate_Clamped(t *testing.T) {
	// Extreme positive premium that should be clamped to MaxFundingRate.
	//
	// premium = (44000 - 40000) / 40000 = 0.10
	// premiumIndex = 0.10
	// clampedDelta = clamp(0.0001 - 0.10, -0.0005, 0.0005) = -0.0005
	// fundingRate  = clamp(0.10 + (-0.0005), -0.0075, 0.0075)
	//             = clamp(0.0995, ...) = 0.0075 (capped at max)

	fe := newTestEngine()
	fe.AddPremiumSample("BTCUSD", common.D("44000"), common.D("40000"))

	rate := fe.ComputeFundingRate("BTCUSD")

	assertDecimalEqual(t, "fundingRate", rate.Rate, common.D("0.0075"))

	// Now test extreme negative premium.
	fe.AddPremiumSample("BTCUSD", common.D("36000"), common.D("40000"))

	rate = fe.ComputeFundingRate("BTCUSD")

	assertDecimalEqual(t, "fundingRate(neg)", rate.Rate, common.D("-0.0075"))
}

func TestComputePayments_PositiveRate(t *testing.T) {
	// Positive rate: longs pay, shorts receive.
	fe := newTestEngine()

	rate := FundingRate{
		Symbol:         "BTCUSD",
		Rate:           common.D("0.0005"),
		MarkPrice:      common.D("40000"),
		IntervalNumber: 1,
	}

	positions := []Position{
		{UserID: "user-long", Symbol: "BTCUSD", Side: "Long", Quantity: common.D("2")},
		{UserID: "user-short", Symbol: "BTCUSD", Side: "Short", Quantity: common.D("3")},
	}

	payments := fe.ComputePayments("BTCUSD", rate, positions)

	if len(payments) != 2 {
		t.Fatalf("expected 2 payments, got %d", len(payments))
	}

	// Long: 2 * 40000 * 0.0005 = 40 (positive = user pays)
	longPayment := payments[0]
	assertDecimalEqual(t, "long payment", longPayment.PaymentAmount, common.D("40"))
	if longPayment.UserID != "user-long" {
		t.Errorf("long userID: got %s", longPayment.UserID)
	}
	if longPayment.PositionSide != "Long" {
		t.Errorf("long side: got %s", longPayment.PositionSide)
	}

	// Short: -(3 * 40000 * 0.0005) = -60 (negative = user receives)
	shortPayment := payments[1]
	assertDecimalEqual(t, "short payment", shortPayment.PaymentAmount, common.D("-60"))
	if shortPayment.UserID != "user-short" {
		t.Errorf("short userID: got %s", shortPayment.UserID)
	}
	if shortPayment.PositionSide != "Short" {
		t.Errorf("short side: got %s", shortPayment.PositionSide)
	}

	// Verify payment IDs are populated and unique.
	if longPayment.PaymentID == "" {
		t.Error("long payment ID is empty")
	}
	if shortPayment.PaymentID == "" {
		t.Error("short payment ID is empty")
	}
	if longPayment.PaymentID == shortPayment.PaymentID {
		t.Error("payment IDs should be unique")
	}
}

func TestComputePayments_NegativeRate(t *testing.T) {
	// Negative rate: shorts pay, longs receive.
	fe := newTestEngine()

	rate := FundingRate{
		Symbol:         "BTCUSD",
		Rate:           common.D("-0.0005"),
		MarkPrice:      common.D("40000"),
		IntervalNumber: 1,
	}

	positions := []Position{
		{UserID: "user-long", Symbol: "BTCUSD", Side: "Long", Quantity: common.D("1")},
		{UserID: "user-short", Symbol: "BTCUSD", Side: "Short", Quantity: common.D("1")},
	}

	payments := fe.ComputePayments("BTCUSD", rate, positions)

	if len(payments) != 2 {
		t.Fatalf("expected 2 payments, got %d", len(payments))
	}

	// Long: 1 * 40000 * (-0.0005) = -20 (negative = user receives)
	assertDecimalEqual(t, "long payment", payments[0].PaymentAmount, common.D("-20"))

	// Short: -(1 * 40000 * (-0.0005)) = 20 (positive = user pays)
	assertDecimalEqual(t, "short payment", payments[1].PaymentAmount, common.D("20"))
}

func TestComputePayments_ZeroRate(t *testing.T) {
	// Zero rate: no one pays or receives.
	fe := newTestEngine()

	rate := FundingRate{
		Symbol:         "BTCUSD",
		Rate:           common.Zero,
		MarkPrice:      common.D("40000"),
		IntervalNumber: 1,
	}

	positions := []Position{
		{UserID: "user-long", Symbol: "BTCUSD", Side: "Long", Quantity: common.D("5")},
		{UserID: "user-short", Symbol: "BTCUSD", Side: "Short", Quantity: common.D("5")},
	}

	payments := fe.ComputePayments("BTCUSD", rate, positions)

	if len(payments) != 2 {
		t.Fatalf("expected 2 payments, got %d", len(payments))
	}

	assertDecimalEqual(t, "long payment", payments[0].PaymentAmount, common.Zero)
	assertDecimalEqual(t, "short payment", payments[1].PaymentAmount, common.Zero)
}

func TestFundingRateClearsSamples(t *testing.T) {
	fe := newTestEngine()

	fe.AddPremiumSample("BTCUSD", common.D("40100"), common.D("40000"))
	fe.AddPremiumSample("BTCUSD", common.D("40200"), common.D("40000"))

	// Samples should be present before computing.
	idx := fe.ComputePremiumIndex("BTCUSD")
	if idx.IsZero() {
		t.Fatal("expected non-zero premium index before rate computation")
	}

	// Compute rate (this should clear samples).
	_ = fe.ComputeFundingRate("BTCUSD")

	// After computing, premium index should be zero (samples cleared).
	idxAfter := fe.ComputePremiumIndex("BTCUSD")
	assertDecimalEqual(t, "premiumIndex after clear", idxAfter, common.Zero)

	// Verify internally that the samples slice is gone.
	fe.mu.RLock()
	samples, exists := fe.premiumSamples["BTCUSD"]
	fe.mu.RUnlock()
	if exists && len(samples) > 0 {
		t.Errorf("expected empty samples after ComputeFundingRate, got %d", len(samples))
	}
}

func TestIntervalIncrement(t *testing.T) {
	fe := newTestEngine()

	// First computation.
	fe.AddPremiumSample("BTCUSD", common.D("40000"), common.D("40000"))
	rate1 := fe.ComputeFundingRate("BTCUSD")
	if rate1.IntervalNumber != 1 {
		t.Errorf("first interval: got %d, want 1", rate1.IntervalNumber)
	}

	// Second computation.
	fe.AddPremiumSample("BTCUSD", common.D("40000"), common.D("40000"))
	rate2 := fe.ComputeFundingRate("BTCUSD")
	if rate2.IntervalNumber != 2 {
		t.Errorf("second interval: got %d, want 2", rate2.IntervalNumber)
	}

	// Third computation.
	fe.AddPremiumSample("BTCUSD", common.D("40000"), common.D("40000"))
	rate3 := fe.ComputeFundingRate("BTCUSD")
	if rate3.IntervalNumber != 3 {
		t.Errorf("third interval: got %d, want 3", rate3.IntervalNumber)
	}

	// Ensure different symbols have independent counters.
	fe.AddPremiumSample("ETHUSD", common.D("3000"), common.D("3000"))
	rateETH := fe.ComputeFundingRate("ETHUSD")
	if rateETH.IntervalNumber != 1 {
		t.Errorf("ETHUSD first interval: got %d, want 1", rateETH.IntervalNumber)
	}
}

func TestGetLastFundingRate(t *testing.T) {
	fe := newTestEngine()

	// No rate computed yet.
	_, ok := fe.GetLastFundingRate("BTCUSD")
	if ok {
		t.Error("expected no rate before computation")
	}

	// Compute a rate.
	fe.AddPremiumSample("BTCUSD", common.D("40000"), common.D("40000"))
	computed := fe.ComputeFundingRate("BTCUSD")

	// Should be retrievable now.
	last, ok := fe.GetLastFundingRate("BTCUSD")
	if !ok {
		t.Fatal("expected rate after computation")
	}
	assertDecimalEqual(t, "lastRate", last.Rate, computed.Rate)
	if last.IntervalNumber != computed.IntervalNumber {
		t.Errorf("intervalNumber mismatch: got %d, want %d",
			last.IntervalNumber, computed.IntervalNumber)
	}
}

func TestGetEstimatedFundingRate(t *testing.T) {
	fe := newTestEngine()

	// No samples.
	est := fe.GetEstimatedFundingRate("BTCUSD")
	assertDecimalEqual(t, "estimate-empty", est, common.Zero)

	// Add samples. premium = (40100 - 40000) / 40000 = 0.0025
	fe.AddPremiumSample("BTCUSD", common.D("40100"), common.D("40000"))
	est = fe.GetEstimatedFundingRate("BTCUSD")
	assertDecimalEqual(t, "estimate-with-sample", est, common.D("0.0025"))
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.IntervalHours != 8 {
		t.Errorf("IntervalHours: got %d, want 8", cfg.IntervalHours)
	}
	assertDecimalEqual(t, "InterestRate", cfg.InterestRate, common.D("0.0001"))
	assertDecimalEqual(t, "MaxFundingRate", cfg.MaxFundingRate, common.D("0.0075"))
	assertDecimalEqual(t, "PremiumClamp", cfg.PremiumClamp, common.D("0.0005"))
}

func TestComputePayments_PaymentFieldsPopulated(t *testing.T) {
	fe := newTestEngine()

	rate := FundingRate{
		Symbol:         "ETHUSD",
		Rate:           common.D("0.001"),
		MarkPrice:      common.D("3000"),
		IntervalNumber: 5,
	}

	positions := []Position{
		{UserID: "alice", Symbol: "ETHUSD", Side: "Long", Quantity: common.D("10")},
	}

	payments := fe.ComputePayments("ETHUSD", rate, positions)

	if len(payments) != 1 {
		t.Fatalf("expected 1 payment, got %d", len(payments))
	}

	p := payments[0]

	if p.PaymentID == "" {
		t.Error("PaymentID should not be empty")
	}
	if p.UserID != "alice" {
		t.Errorf("UserID: got %s, want alice", p.UserID)
	}
	if p.Symbol != "ETHUSD" {
		t.Errorf("Symbol: got %s, want ETHUSD", p.Symbol)
	}
	if p.PositionSide != "Long" {
		t.Errorf("PositionSide: got %s, want Long", p.PositionSide)
	}
	assertDecimalEqual(t, "PositionQuantity", p.PositionQuantity, common.D("10"))
	assertDecimalEqual(t, "MarkPrice", p.MarkPrice, common.D("3000"))
	assertDecimalEqual(t, "FundingRate", p.FundingRate, common.D("0.001"))
	// 10 * 3000 * 0.001 = 30
	assertDecimalEqual(t, "PaymentAmount", p.PaymentAmount, common.D("30"))
	if p.IntervalNumber != 5 {
		t.Errorf("IntervalNumber: got %d, want 5", p.IntervalNumber)
	}
}

func TestMultipleSymbolsIndependent(t *testing.T) {
	fe := newTestEngine()

	// Add samples for BTC and ETH with different premiums.
	fe.AddPremiumSample("BTCUSD", common.D("40200"), common.D("40000")) // premium = 0.005
	fe.AddPremiumSample("ETHUSD", common.D("2990"), common.D("3000"))   // premium = -0.003333...

	btcIdx := fe.ComputePremiumIndex("BTCUSD")
	ethIdx := fe.ComputePremiumIndex("ETHUSD")

	assertDecimalEqual(t, "BTC premiumIndex", btcIdx, common.D("0.005"))
	assertDecimalNear(t, "ETH premiumIndex", ethIdx, common.D("-0.003333333333333333"), eps)

	// Computing BTC rate should not affect ETH samples.
	_ = fe.ComputeFundingRate("BTCUSD")

	ethIdxAfter := fe.ComputePremiumIndex("ETHUSD")
	assertDecimalNear(t, "ETH premiumIndex after BTC compute", ethIdxAfter,
		common.D("-0.003333333333333333"), eps)
}

func TestComputeFundingRate_NoSamples(t *testing.T) {
	// Computing a rate with no samples should produce fundingRate = interestRate.
	// premiumIndex = 0
	// clampedDelta = clamp(0.0001 - 0, -0.0005, 0.0005) = 0.0001
	// fundingRate  = clamp(0 + 0.0001, -0.0075, 0.0075) = 0.0001
	fe := newTestEngine()
	rate := fe.ComputeFundingRate("BTCUSD")

	assertDecimalEqual(t, "premiumIndex", rate.PremiumIndex, common.Zero)
	assertDecimalEqual(t, "fundingRate", rate.Rate, common.D("0.0001"))
}

func TestComputePayments_EmptyPositions(t *testing.T) {
	fe := newTestEngine()

	rate := FundingRate{
		Symbol:    "BTCUSD",
		Rate:      common.D("0.0005"),
		MarkPrice: common.D("40000"),
	}

	payments := fe.ComputePayments("BTCUSD", rate, nil)

	if len(payments) != 0 {
		t.Errorf("expected 0 payments for empty positions, got %d", len(payments))
	}
}

func TestFundingRateNextFundingTime(t *testing.T) {
	fe := newTestEngine()

	fe.AddPremiumSample("BTCUSD", common.D("40000"), common.D("40000"))
	rate := fe.ComputeFundingRate("BTCUSD")

	// NextFundingTime should be approximately IntervalHours after FundingTime.
	diff := rate.NextFundingTime.Sub(rate.FundingTime)
	expectedDuration := 8 * 60 * 60 // 8 hours in seconds
	actualSeconds := int(diff.Seconds())

	if actualSeconds != expectedDuration {
		t.Errorf("NextFundingTime - FundingTime: got %d seconds, want %d",
			actualSeconds, expectedDuration)
	}
}

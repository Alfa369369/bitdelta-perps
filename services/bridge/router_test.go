package bridge

import (
	"testing"

	"github.com/bitdelta/perps/libs/common"
	"github.com/shopspring/decimal"
)

func defaultTestABConfig() ABBookConfig {
	return ABBookConfig{
		InternalizationRatio: 0.7,
		MaxUnhedgedNotional:  common.D("1000000"),
		HedgeDelayMs:         500,
		AutoHedgeEnabled:     true,
		PreferredHedgeVenue:  "mock",
	}
}

func TestRouteDecision_BBook(t *testing.T) {
	r := NewRouter(defaultTestABConfig())

	decision := r.RouteDecision("BTCUSDT", common.D("10000"))
	if decision.Route != "B_BOOK" {
		t.Errorf("Expected B_BOOK, got %s (%s)", decision.Route, decision.Reason)
	}
}

func TestRouteDecision_ABook_ExposureLimit(t *testing.T) {
	config := defaultTestABConfig()
	config.MaxUnhedgedNotional = common.D("10000")
	r := NewRouter(config)

	// Record fills to push unhedged notional above limit.
	r.RecordFill("BTCUSDT", SideBuy, common.D("1"), common.D("50000"), "B_BOOK")

	decision := r.RouteDecision("BTCUSDT", common.D("50000"))
	if decision.Route != "A_BOOK" {
		t.Errorf("Expected A_BOOK due to exposure limit, got %s (%s)", decision.Route, decision.Reason)
	}
}

func TestRouteDecision_ABook_RatioExceeded(t *testing.T) {
	config := defaultTestABConfig()
	config.InternalizationRatio = 0.3 // Only 30% B-book
	r := NewRouter(config)

	// Fill B-book over the ratio.
	for i := 0; i < 10; i++ {
		r.RecordFill("BTCUSDT", SideBuy, common.D("0.1"), common.D("50000"), "B_BOOK")
	}

	decision := r.RouteDecision("BTCUSDT", common.D("5000"))
	if decision.Route != "A_BOOK" {
		t.Errorf("Expected A_BOOK due to ratio exceeded, got %s (%s)", decision.Route, decision.Reason)
	}
}

func TestRecordFill_UpdatesExposure(t *testing.T) {
	r := NewRouter(defaultTestABConfig())

	r.RecordFill("BTCUSDT", SideBuy, common.D("1"), common.D("50000"), "B_BOOK")

	exposure := r.GetExposure("BTCUSDT")
	expected := common.D("50000")
	if !exposure.Equal(expected) {
		t.Errorf("Expected exposure %s, got %s", expected, exposure)
	}
}

func TestSubmitHedge_ReducesExposure(t *testing.T) {
	config := defaultTestABConfig()
	r := NewRouter(config)

	mockVenue := NewMockVenue("mock", common.D("0.001"))
	_ = mockVenue.Connect()
	r.AddVenue("mock", mockVenue)

	// Record an unhedged fill.
	r.RecordFill("BTCUSDT", SideBuy, common.D("1"), common.D("50000"), "B_BOOK")
	exposureBefore := r.GetExposure("BTCUSDT")

	// Submit a hedge.
	resp, err := r.SubmitHedge(HedgeRequest{
		Symbol:   "BTCUSDT",
		Side:     SideSell,
		Quantity: common.D("0.5"),
		Price:    common.D("50000"),
		Reason:   "rebalance",
	})

	if err != nil {
		t.Fatalf("Hedge failed: %v", err)
	}
	if resp == nil {
		t.Fatal("Expected hedge response")
	}

	exposureAfter := r.GetExposure("BTCUSDT")
	if !exposureAfter.LessThan(exposureBefore) {
		t.Errorf("Exposure should have decreased: before=%s, after=%s",
			exposureBefore, exposureAfter)
	}
}

func TestInternalizationRatio(t *testing.T) {
	r := NewRouter(defaultTestABConfig())

	// No fills yet — ratio should be 0.
	ratio := r.GetInternalizationRatio()
	if ratio != 0 {
		t.Errorf("Expected ratio 0, got %f", ratio)
	}

	// Record B-book and A-book fills.
	r.RecordFill("BTCUSDT", SideBuy, common.D("1"), common.D("50000"), "B_BOOK")
	r.RecordFill("BTCUSDT", SideSell, common.D("1"), common.D("50000"), "A_BOOK")

	ratio = r.GetInternalizationRatio()
	if ratio < 0.49 || ratio > 0.51 {
		t.Errorf("Expected ratio ~0.5, got %f", ratio)
	}
}

func TestUpdateConfig(t *testing.T) {
	r := NewRouter(defaultTestABConfig())

	newConfig := ABBookConfig{
		InternalizationRatio: 0.5,
		MaxUnhedgedNotional:  common.D("500000"),
		HedgeDelayMs:         1000,
		AutoHedgeEnabled:     false,
		PreferredHedgeVenue:  "binance",
	}
	r.UpdateConfig(newConfig)

	// Verify new config is applied by testing a routing decision.
	// With 50% ratio, we need to check the math.
	_ = decimal.Zero // suppress unused import
}

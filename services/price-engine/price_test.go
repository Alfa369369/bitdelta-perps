package priceengine

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
)

// ---------------------------------------------------------------------------
// Helper: shorthand decimal constructor
// ---------------------------------------------------------------------------

func d(s string) decimal.Decimal {
	return common.D(s)
}

func assertDecimalEqual(t *testing.T, label string, expected, actual decimal.Decimal) {
	t.Helper()
	if !expected.Equal(actual) {
		t.Errorf("%s: expected %s, got %s", label, expected, actual)
	}
}

func assertDecimalClose(t *testing.T, label string, expected, actual decimal.Decimal, tolerance string) {
	t.Helper()
	tol := d(tolerance)
	diff := expected.Sub(actual).Abs()
	if diff.GreaterThan(tol) {
		t.Errorf("%s: expected ~%s (+-%.s), got %s (diff=%s)", label, expected, tolerance, actual, diff)
	}
}

// ---------------------------------------------------------------------------
// TestMedian
// ---------------------------------------------------------------------------

func TestMedian(t *testing.T) {
	t.Run("odd count", func(t *testing.T) {
		values := []decimal.Decimal{d("5"), d("1"), d("3")}
		result := Median(values)
		assertDecimalEqual(t, "median of [5,1,3]", d("3"), result)
	})

	t.Run("even count", func(t *testing.T) {
		values := []decimal.Decimal{d("4"), d("1"), d("3"), d("2")}
		result := Median(values)
		// sorted: [1,2,3,4] -> average(2,3) = 2.5
		assertDecimalEqual(t, "median of [4,1,3,2]", d("2.5"), result)
	})

	t.Run("single value", func(t *testing.T) {
		values := []decimal.Decimal{d("42")}
		result := Median(values)
		assertDecimalEqual(t, "median of [42]", d("42"), result)
	})

	t.Run("empty", func(t *testing.T) {
		result := Median(nil)
		assertDecimalEqual(t, "median of empty", common.Zero, result)
	})

	t.Run("does not mutate input", func(t *testing.T) {
		values := []decimal.Decimal{d("3"), d("1"), d("2")}
		original0 := values[0]
		_ = Median(values)
		assertDecimalEqual(t, "first element unchanged", original0, values[0])
	})
}

// ---------------------------------------------------------------------------
// TestWeightedMedian
// ---------------------------------------------------------------------------

func TestWeightedMedian(t *testing.T) {
	t.Run("equal weights", func(t *testing.T) {
		values := []decimal.Decimal{d("10"), d("20"), d("30")}
		weights := []decimal.Decimal{d("1"), d("1"), d("1")}
		result := WeightedMedian(values, weights)
		// Total weight = 3, half = 1.5. Sorted: 10(1), 20(1), 30(1).
		// Cumulative after 10 = 1, after 20 = 2 >= 1.5 -> 20.
		assertDecimalEqual(t, "equal weights", d("20"), result)
	})

	t.Run("heavy first weight", func(t *testing.T) {
		values := []decimal.Decimal{d("100"), d("200"), d("300")}
		weights := []decimal.Decimal{d("10"), d("1"), d("1")}
		result := WeightedMedian(values, weights)
		// Total = 12, half = 6. Sorted: 100(10) -> cumulative 10 >= 6 -> 100.
		assertDecimalEqual(t, "heavy first weight", d("100"), result)
	})

	t.Run("heavy last weight", func(t *testing.T) {
		values := []decimal.Decimal{d("100"), d("200"), d("300")}
		weights := []decimal.Decimal{d("1"), d("1"), d("10")}
		result := WeightedMedian(values, weights)
		// Total = 12, half = 6. Sorted: 100(1)->1, 200(1)->2, 300(10)->12 >= 6 -> 300.
		assertDecimalEqual(t, "heavy last weight", d("300"), result)
	})

	t.Run("two values equal weight", func(t *testing.T) {
		values := []decimal.Decimal{d("10"), d("20")}
		weights := []decimal.Decimal{d("1"), d("1")}
		result := WeightedMedian(values, weights)
		// Total = 2, half = 1. Cumulative after 10 = 1 == half, next exists -> avg(10,20) = 15.
		assertDecimalEqual(t, "two values equal weight", d("15"), result)
	})

	t.Run("single value", func(t *testing.T) {
		values := []decimal.Decimal{d("42")}
		weights := []decimal.Decimal{d("5")}
		result := WeightedMedian(values, weights)
		assertDecimalEqual(t, "single value", d("42"), result)
	})

	t.Run("empty inputs", func(t *testing.T) {
		result := WeightedMedian(nil, nil)
		assertDecimalEqual(t, "empty", common.Zero, result)
	})

	t.Run("mismatched lengths", func(t *testing.T) {
		values := []decimal.Decimal{d("10"), d("20")}
		weights := []decimal.Decimal{d("1")}
		result := WeightedMedian(values, weights)
		assertDecimalEqual(t, "mismatched", common.Zero, result)
	})
}

// ---------------------------------------------------------------------------
// TestRejectOutliers
// ---------------------------------------------------------------------------

func TestRejectOutliers(t *testing.T) {
	t.Run("one outlier rejected", func(t *testing.T) {
		prices := []decimal.Decimal{d("100"), d("101"), d("102"), d("150")}
		threshold := d("2") // 2%
		result := RejectOutliers(prices, threshold)
		// Median of [100,101,102,150] = avg(101,102) = 101.5.
		// 2% of 101.5 = 2.03. 150 deviates by 48.5 -> rejected.
		// 100 deviates by 1.5 -> ok. 101 by 0.5 -> ok. 102 by 0.5 -> ok.
		if len(result) != 3 {
			t.Fatalf("expected 3 prices after rejection, got %d", len(result))
		}
		for _, p := range result {
			if p.Equal(d("150")) {
				t.Error("outlier 150 should have been rejected")
			}
		}
	})

	t.Run("all within threshold", func(t *testing.T) {
		prices := []decimal.Decimal{d("100"), d("100.5"), d("101"), d("101.5")}
		threshold := d("2")
		result := RejectOutliers(prices, threshold)
		if len(result) != 4 {
			t.Errorf("expected all 4 prices retained, got %d", len(result))
		}
	})

	t.Run("all outliers from each other", func(t *testing.T) {
		// If prices are extremely spread, some may survive near the median.
		prices := []decimal.Decimal{d("10"), d("100"), d("1000")}
		threshold := d("2")
		result := RejectOutliers(prices, threshold)
		// Median = 100. 2% of 100 = 2. 10 deviates 90 -> rejected. 1000 deviates 900 -> rejected.
		// Only 100 survives.
		if len(result) != 1 {
			t.Fatalf("expected 1 price, got %d: %v", len(result), result)
		}
		assertDecimalEqual(t, "sole survivor", d("100"), result[0])
	})

	t.Run("empty input", func(t *testing.T) {
		result := RejectOutliers(nil, d("2"))
		if result != nil {
			t.Errorf("expected nil for empty input, got %v", result)
		}
	})
}

// ---------------------------------------------------------------------------
// TestComputeIndexPrice_SingleVenue
// ---------------------------------------------------------------------------

func TestComputeIndexPrice_SingleVenue(t *testing.T) {
	pe := NewPriceEngine()

	pe.UpdateVenueTick(VenueTick{
		Venue:      "binance",
		Symbol:     "BTC-PERP",
		BidPrice:   d("50000"),
		AskPrice:   d("50010"),
		MidPrice:   d("50005"),
		LastPrice:  d("50003"),
		Volume24h:  d("1000000"),
		ReceivedAt: time.Now(),
	})

	result := pe.ComputeIndexPrice("BTC-PERP")
	assertDecimalEqual(t, "single venue index", d("50005"), result)
}

// ---------------------------------------------------------------------------
// TestComputeIndexPrice_MultipleVenues
// ---------------------------------------------------------------------------

func TestComputeIndexPrice_MultipleVenues(t *testing.T) {
	pe := NewPriceEngine()

	pe.UpdateVenueTick(VenueTick{
		Venue:      "binance",
		Symbol:     "BTC-PERP",
		MidPrice:   d("50000"),
		Volume24h:  d("100"),
		ReceivedAt: time.Now(),
	})
	pe.UpdateVenueTick(VenueTick{
		Venue:      "okx",
		Symbol:     "BTC-PERP",
		MidPrice:   d("50010"),
		Volume24h:  d("100"),
		ReceivedAt: time.Now(),
	})
	pe.UpdateVenueTick(VenueTick{
		Venue:      "bybit",
		Symbol:     "BTC-PERP",
		MidPrice:   d("50020"),
		Volume24h:  d("100"),
		ReceivedAt: time.Now(),
	})

	result := pe.ComputeIndexPrice("BTC-PERP")
	// Equal weights, sorted [50000, 50010, 50020]. Total weight 300, half 150.
	// Cumulative: 50000(100)=100, 50010(100)=200 >= 150 -> 50010.
	assertDecimalEqual(t, "three venues equal vol", d("50010"), result)
}

// ---------------------------------------------------------------------------
// TestComputeIndexPrice_OutlierRejection
// ---------------------------------------------------------------------------

func TestComputeIndexPrice_OutlierRejection(t *testing.T) {
	pe := NewPriceEngine()

	pe.UpdateVenueTick(VenueTick{
		Venue:      "binance",
		Symbol:     "BTC-PERP",
		MidPrice:   d("50000"),
		Volume24h:  d("100"),
		ReceivedAt: time.Now(),
	})
	pe.UpdateVenueTick(VenueTick{
		Venue:      "okx",
		Symbol:     "BTC-PERP",
		MidPrice:   d("50010"),
		Volume24h:  d("100"),
		ReceivedAt: time.Now(),
	})
	pe.UpdateVenueTick(VenueTick{
		Venue:      "bybit",
		Symbol:     "BTC-PERP",
		MidPrice:   d("50020"),
		Volume24h:  d("100"),
		ReceivedAt: time.Now(),
	})
	// Rogue venue way off (>2% from median of ~50010).
	pe.UpdateVenueTick(VenueTick{
		Venue:      "rogue",
		Symbol:     "BTC-PERP",
		MidPrice:   d("55000"),
		Volume24h:  d("100"),
		ReceivedAt: time.Now(),
	})

	result := pe.ComputeIndexPrice("BTC-PERP")
	// Median of [50000, 50010, 50020, 55000] = avg(50010, 50020) = 50015.
	// 2% of 50015 = 1000.3. 55000 deviates 4985 -> rejected.
	// Remaining: [50000, 50010, 50020] equal weight -> weighted median = 50010.
	assertDecimalEqual(t, "outlier rejected", d("50010"), result)
}

// ---------------------------------------------------------------------------
// TestComputeIndexPrice_NoVenues
// ---------------------------------------------------------------------------

func TestComputeIndexPrice_NoVenues(t *testing.T) {
	pe := NewPriceEngine()
	result := pe.ComputeIndexPrice("BTC-PERP")
	assertDecimalEqual(t, "no venues", common.Zero, result)
}

// ---------------------------------------------------------------------------
// TestComputeMarkPrice_Dampening
// ---------------------------------------------------------------------------

func TestComputeMarkPrice_Dampening(t *testing.T) {
	pe := NewPriceEngine()

	indexPrice := d("50000")
	zeroBasis := common.Zero

	// First call initializes EMA to raw value.
	mark1 := pe.ComputeMarkPrice("BTC-PERP", indexPrice, zeroBasis)
	assertDecimalEqual(t, "first mark = index (zero basis)", indexPrice, mark1)

	// Now jump the index. The mark should NOT jump fully due to EMA dampening.
	newIndex := d("50500")
	mark2 := pe.ComputeMarkPrice("BTC-PERP", newIndex, zeroBasis)

	// EMA: 0.03 * 50500 + 0.97 * 50000 = 1515 + 48500 = 50015
	expectedEMA := d("50015")
	assertDecimalEqual(t, "dampened mark", expectedEMA, mark2)

	// Verify dampening: mark should be much closer to old value than new index.
	distToNew := newIndex.Sub(mark2).Abs()
	distToOld := mark2.Sub(indexPrice).Abs()
	if distToNew.LessThan(distToOld) {
		t.Error("mark should be closer to previous value than new index due to EMA")
	}
}

// ---------------------------------------------------------------------------
// TestComputeMarkPrice_BoundedToIndex
// ---------------------------------------------------------------------------

func TestComputeMarkPrice_BoundedToIndex(t *testing.T) {
	pe := NewPriceEngine()

	indexPrice := d("50000")

	// Initialize EMA.
	pe.ComputeMarkPrice("BTC-PERP", indexPrice, common.Zero)

	// Apply a very large basis that would push mark far from index.
	largeBasis := d("0.05") // 5% basis
	mark := pe.ComputeMarkPrice("BTC-PERP", indexPrice, largeBasis)

	// Mark should be clamped to within 1% of index.
	upperBound := indexPrice.Mul(d("1.01"))
	lowerBound := indexPrice.Mul(d("0.99"))

	if mark.GreaterThan(upperBound) {
		t.Errorf("mark %s exceeds upper bound %s", mark, upperBound)
	}
	if mark.LessThan(lowerBound) {
		t.Errorf("mark %s below lower bound %s", mark, lowerBound)
	}
}

func TestComputeMarkPrice_BoundedBelow(t *testing.T) {
	pe := NewPriceEngine()

	indexPrice := d("50000")

	// Initialize EMA.
	pe.ComputeMarkPrice("BTC-PERP", indexPrice, common.Zero)

	// Negative basis large enough to push mark below lower bound.
	largeBasis := d("-0.05")
	mark := pe.ComputeMarkPrice("BTC-PERP", indexPrice, largeBasis)

	lowerBound := indexPrice.Mul(d("0.99"))
	if mark.LessThan(lowerBound) {
		t.Errorf("mark %s below lower bound %s", mark, lowerBound)
	}
}

// ---------------------------------------------------------------------------
// TestComputeMarkPrice_StableBasis
// ---------------------------------------------------------------------------

func TestComputeMarkPrice_StableBasis(t *testing.T) {
	pe := NewPriceEngine()

	indexPrice := d("50000")
	basis := d("0.001") // 0.1% basis

	// After many iterations, EMA should converge near raw = 50000 * 1.001 = 50050.
	var mark decimal.Decimal
	for i := 0; i < 200; i++ {
		mark = pe.ComputeMarkPrice("BTC-PERP", indexPrice, basis)
	}

	expected := d("50050") // indexPrice * (1 + 0.001)
	assertDecimalClose(t, "converged mark", expected, mark, "1")
}

// ---------------------------------------------------------------------------
// TestComputeAll
// ---------------------------------------------------------------------------

func TestComputeAll(t *testing.T) {
	pe := NewPriceEngine()

	// Set up two symbols across multiple venues.
	now := time.Now()

	pe.UpdateVenueTick(VenueTick{
		Venue: "binance", Symbol: "BTC-PERP",
		MidPrice: d("50000"), Volume24h: d("100"), ReceivedAt: now,
	})
	pe.UpdateVenueTick(VenueTick{
		Venue: "okx", Symbol: "BTC-PERP",
		MidPrice: d("50010"), Volume24h: d("100"), ReceivedAt: now,
	})
	pe.UpdateVenueTick(VenueTick{
		Venue: "binance", Symbol: "ETH-PERP",
		MidPrice: d("3000"), Volume24h: d("200"), ReceivedAt: now,
	})
	pe.UpdateVenueTick(VenueTick{
		Venue: "okx", Symbol: "ETH-PERP",
		MidPrice: d("3002"), Volume24h: d("200"), ReceivedAt: now,
	})

	fundingBases := map[string]decimal.Decimal{
		"BTC-PERP": common.Zero,
		"ETH-PERP": common.Zero,
	}

	ticks := pe.ComputeAll(fundingBases)

	if len(ticks) != 2 {
		t.Fatalf("expected 2 price ticks, got %d", len(ticks))
	}

	// Build map for easy lookup.
	tickMap := make(map[string]PriceTick)
	for _, tick := range ticks {
		tickMap[tick.Symbol] = tick
	}

	btcTick, ok := tickMap["BTC-PERP"]
	if !ok {
		t.Fatal("missing BTC-PERP tick")
	}
	if btcTick.IndexPrice.IsZero() {
		t.Error("BTC-PERP index price should not be zero")
	}
	if btcTick.MarkPrice.IsZero() {
		t.Error("BTC-PERP mark price should not be zero")
	}
	if btcTick.Sequence <= 0 {
		t.Error("BTC-PERP sequence should be positive")
	}
	if len(btcTick.VenuePrices) != 2 {
		t.Errorf("BTC-PERP should have 2 venue prices, got %d", len(btcTick.VenuePrices))
	}

	ethTick, ok := tickMap["ETH-PERP"]
	if !ok {
		t.Fatal("missing ETH-PERP tick")
	}
	if ethTick.IndexPrice.IsZero() {
		t.Error("ETH-PERP index price should not be zero")
	}
	if ethTick.Sequence > btcTick.Sequence || ethTick.Sequence == btcTick.Sequence {
		// Sequences should be monotonically increasing and unique.
		// One must be less than the other.
		if ethTick.Sequence == btcTick.Sequence {
			t.Error("sequences should be unique per symbol computation")
		}
	}
}

// ---------------------------------------------------------------------------
// TestComputeAll_NilBases
// ---------------------------------------------------------------------------

func TestComputeAll_NilBases(t *testing.T) {
	pe := NewPriceEngine()
	pe.UpdateVenueTick(VenueTick{
		Venue: "binance", Symbol: "BTC-PERP",
		MidPrice: d("50000"), Volume24h: d("100"), ReceivedAt: time.Now(),
	})

	ticks := pe.ComputeAll(nil)
	if len(ticks) != 1 {
		t.Fatalf("expected 1 tick, got %d", len(ticks))
	}
	// With nil bases, funding basis defaults to zero.
	assertDecimalEqual(t, "mark equals index (zero basis)", ticks[0].IndexPrice, ticks[0].MarkPrice)
}

// ---------------------------------------------------------------------------
// TestSnapshot
// ---------------------------------------------------------------------------

func TestSnapshot(t *testing.T) {
	pe := NewPriceEngine()

	now := time.Now()
	pe.UpdateVenueTick(VenueTick{
		Venue: "binance", Symbol: "BTC-PERP",
		MidPrice: d("50000"), Volume24h: d("100"), ReceivedAt: now,
	})
	pe.UpdateVenueTick(VenueTick{
		Venue: "okx", Symbol: "ETH-PERP",
		MidPrice: d("3000"), Volume24h: d("200"), ReceivedAt: now,
	})

	// Compute so that prices are stored.
	pe.ComputeAll(map[string]decimal.Decimal{
		"BTC-PERP": common.Zero,
		"ETH-PERP": common.Zero,
	})

	snap := pe.Snapshot()

	if len(snap) != 2 {
		t.Fatalf("expected 2 symbols in snapshot, got %d", len(snap))
	}

	btc, ok := snap["BTC-PERP"]
	if !ok {
		t.Fatal("BTC-PERP missing from snapshot")
	}
	assertDecimalEqual(t, "BTC index", d("50000"), btc.IndexPrice)
	if len(btc.VenuePrices) != 1 {
		t.Errorf("expected 1 BTC venue price, got %d", len(btc.VenuePrices))
	}

	eth, ok := snap["ETH-PERP"]
	if !ok {
		t.Fatal("ETH-PERP missing from snapshot")
	}
	assertDecimalEqual(t, "ETH index", d("3000"), eth.IndexPrice)
}

// ---------------------------------------------------------------------------
// TestGetMarkPrice / TestGetIndexPrice
// ---------------------------------------------------------------------------

func TestGetMarkPrice(t *testing.T) {
	pe := NewPriceEngine()

	// Before any computation, returns zero.
	result := pe.GetMarkPrice("BTC-PERP")
	assertDecimalEqual(t, "before compute", common.Zero, result)

	pe.UpdateVenueTick(VenueTick{
		Venue: "binance", Symbol: "BTC-PERP",
		MidPrice: d("50000"), Volume24h: d("100"), ReceivedAt: time.Now(),
	})
	pe.ComputeAll(nil)

	result = pe.GetMarkPrice("BTC-PERP")
	if result.IsZero() {
		t.Error("mark price should not be zero after compute")
	}
}

func TestGetIndexPrice(t *testing.T) {
	pe := NewPriceEngine()

	result := pe.GetIndexPrice("BTC-PERP")
	assertDecimalEqual(t, "before compute", common.Zero, result)

	pe.UpdateVenueTick(VenueTick{
		Venue: "binance", Symbol: "BTC-PERP",
		MidPrice: d("50000"), Volume24h: d("100"), ReceivedAt: time.Now(),
	})
	pe.ComputeAll(nil)

	result = pe.GetIndexPrice("BTC-PERP")
	assertDecimalEqual(t, "after compute", d("50000"), result)
}

// ---------------------------------------------------------------------------
// TestOnPriceUpdate
// ---------------------------------------------------------------------------

func TestOnPriceUpdate(t *testing.T) {
	pe := NewPriceEngine()

	var received []PriceTick
	pe.OnPriceUpdate(func(tick PriceTick) {
		received = append(received, tick)
	})

	pe.UpdateVenueTick(VenueTick{
		Venue: "binance", Symbol: "BTC-PERP",
		MidPrice: d("50000"), Volume24h: d("100"), ReceivedAt: time.Now(),
	})
	pe.ComputeAll(nil)

	if len(received) != 1 {
		t.Fatalf("expected 1 callback invocation, got %d", len(received))
	}
	if received[0].Symbol != "BTC-PERP" {
		t.Errorf("expected symbol BTC-PERP, got %s", received[0].Symbol)
	}
}

// ---------------------------------------------------------------------------
// TestUpdateVenueTick_Overwrites
// ---------------------------------------------------------------------------

func TestUpdateVenueTick_Overwrites(t *testing.T) {
	pe := NewPriceEngine()

	pe.UpdateVenueTick(VenueTick{
		Venue: "binance", Symbol: "BTC-PERP",
		MidPrice: d("50000"), Volume24h: d("100"), ReceivedAt: time.Now(),
	})

	// Update the same venue with a new price.
	pe.UpdateVenueTick(VenueTick{
		Venue: "binance", Symbol: "BTC-PERP",
		MidPrice: d("51000"), Volume24h: d("200"), ReceivedAt: time.Now(),
	})

	result := pe.ComputeIndexPrice("BTC-PERP")
	assertDecimalEqual(t, "overwritten venue price", d("51000"), result)
}

// ---------------------------------------------------------------------------
// TestComputeIndexPrice_ZeroVolume
// ---------------------------------------------------------------------------

func TestComputeIndexPrice_ZeroVolume(t *testing.T) {
	pe := NewPriceEngine()

	// Venues with zero volume should get equal unit weight.
	pe.UpdateVenueTick(VenueTick{
		Venue: "a", Symbol: "BTC-PERP",
		MidPrice: d("50000"), Volume24h: common.Zero, ReceivedAt: time.Now(),
	})
	pe.UpdateVenueTick(VenueTick{
		Venue: "b", Symbol: "BTC-PERP",
		MidPrice: d("50010"), Volume24h: common.Zero, ReceivedAt: time.Now(),
	})
	pe.UpdateVenueTick(VenueTick{
		Venue: "c", Symbol: "BTC-PERP",
		MidPrice: d("50020"), Volume24h: common.Zero, ReceivedAt: time.Now(),
	})

	result := pe.ComputeIndexPrice("BTC-PERP")
	// Equal weights [1,1,1], sorted [50000,50010,50020], half=1.5.
	// Cum after 50000=1, after 50010=2 >= 1.5 -> 50010.
	assertDecimalEqual(t, "zero volume equal weight", d("50010"), result)
}

// ---------------------------------------------------------------------------
// TestComputeIndexPrice_VolumeWeighted
// ---------------------------------------------------------------------------

func TestComputeIndexPrice_VolumeWeighted(t *testing.T) {
	pe := NewPriceEngine()

	// Venue with overwhelming volume should pull weighted median toward it.
	pe.UpdateVenueTick(VenueTick{
		Venue: "binance", Symbol: "BTC-PERP",
		MidPrice: d("50000"), Volume24h: d("1000000"), ReceivedAt: time.Now(),
	})
	pe.UpdateVenueTick(VenueTick{
		Venue: "small1", Symbol: "BTC-PERP",
		MidPrice: d("50100"), Volume24h: d("10"), ReceivedAt: time.Now(),
	})
	pe.UpdateVenueTick(VenueTick{
		Venue: "small2", Symbol: "BTC-PERP",
		MidPrice: d("50200"), Volume24h: d("10"), ReceivedAt: time.Now(),
	})

	result := pe.ComputeIndexPrice("BTC-PERP")
	// Binance has 99.998% of weight -> weighted median = 50000.
	assertDecimalEqual(t, "volume weighted toward binance", d("50000"), result)
}

// ---------------------------------------------------------------------------
// TestWeightedMedian_LargeValues
// ---------------------------------------------------------------------------

func TestWeightedMedian_LargeValues(t *testing.T) {
	values := []decimal.Decimal{
		d("49999.99"),
		d("50000.01"),
		d("50000.50"),
	}
	weights := []decimal.Decimal{
		d("500000"),
		d("500000"),
		d("100"),
	}
	result := WeightedMedian(values, weights)
	// Total = 1000100, half = 500050. Cum: 49999.99(500000)=500000,
	// 50000.01(500000)=1000000 >= 500050 -> 50000.01
	assertDecimalEqual(t, "large volumes", d("50000.01"), result)
}

// ---------------------------------------------------------------------------
// TestRejectOutliers_DifferentThresholds
// ---------------------------------------------------------------------------

func TestRejectOutliers_DifferentThresholds(t *testing.T) {
	prices := []decimal.Decimal{d("100"), d("103"), d("97")}

	// 2% threshold: median = 100, limit = 2.
	// 103 deviates 3 > 2 -> rejected. 97 deviates 3 > 2 -> rejected.
	result2 := RejectOutliers(prices, d("2"))
	if len(result2) != 1 {
		t.Errorf("2%% threshold: expected 1 price, got %d", len(result2))
	}

	// 5% threshold: median = 100, limit = 5.
	// All within 3 deviation -> all kept.
	result5 := RejectOutliers(prices, d("5"))
	if len(result5) != 3 {
		t.Errorf("5%% threshold: expected 3 prices, got %d", len(result5))
	}
}

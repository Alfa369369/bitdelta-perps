package priceengine

import (
	"sort"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
)

// ---------------------------------------------------------------------------
// Domain types
// ---------------------------------------------------------------------------

// VenueTick represents a single price update from an external venue (exchange).
type VenueTick struct {
	Venue      string
	Symbol     string
	BidPrice   decimal.Decimal
	AskPrice   decimal.Decimal
	MidPrice   decimal.Decimal
	LastPrice  decimal.Decimal
	Volume24h  decimal.Decimal
	ReceivedAt time.Time
}

// PriceTick is the computed composite price for a single symbol, derived from
// one or more venue ticks.
type PriceTick struct {
	Symbol               string
	IndexPrice           decimal.Decimal
	MarkPrice            decimal.Decimal
	LastFundingRate      decimal.Decimal
	EstimatedFundingRate decimal.Decimal
	VenuePrices          []VenueTick
	Sequence             int64
	ComputedAt           time.Time
}

// EMAState holds the state for an exponential moving average used to dampen
// mark price movements.
type EMAState struct {
	Value       decimal.Decimal
	Alpha       decimal.Decimal
	Initialized bool
}

// ---------------------------------------------------------------------------
// Price Engine
// ---------------------------------------------------------------------------

// PriceEngine aggregates venue prices and computes index/mark prices for all
// traded symbols. It is safe for concurrent use.
type PriceEngine struct {
	mu          sync.RWMutex
	venues      map[string]map[string]VenueTick // venue -> symbol -> tick
	markPrices  map[string]decimal.Decimal      // symbol -> mark price
	indexPrices map[string]decimal.Decimal      // symbol -> index price
	emaState    map[string]*EMAState            // symbol -> EMA for mark dampening
	sequence    int64
	callbacks   []func(PriceTick)
}

// NewPriceEngine creates a new PriceEngine ready for use.
func NewPriceEngine() *PriceEngine {
	return &PriceEngine{
		venues:      make(map[string]map[string]VenueTick),
		markPrices:  make(map[string]decimal.Decimal),
		indexPrices: make(map[string]decimal.Decimal),
		emaState:    make(map[string]*EMAState),
	}
}

// OnPriceUpdate registers a callback that is invoked whenever a new PriceTick
// is computed. Callbacks are called synchronously under the engine lock and
// should be non-blocking.
func (pe *PriceEngine) OnPriceUpdate(callback func(PriceTick)) {
	pe.mu.Lock()
	defer pe.mu.Unlock()
	pe.callbacks = append(pe.callbacks, callback)
}

// UpdateVenueTick ingests a price update from a single venue.
func (pe *PriceEngine) UpdateVenueTick(tick VenueTick) {
	pe.mu.Lock()
	defer pe.mu.Unlock()

	symbolMap, ok := pe.venues[tick.Venue]
	if !ok {
		symbolMap = make(map[string]VenueTick)
		pe.venues[tick.Venue] = symbolMap
	}
	symbolMap[tick.Symbol] = tick
}

// ComputeIndexPrice computes the volume-weighted median index price for a
// symbol across all venues.
//
// Algorithm:
//  1. Collect mid prices from every venue that has data for the symbol.
//  2. If only one venue, return its mid price directly.
//  3. Reject outliers: any price deviating >2% from the simple median.
//  4. Return the weighted median of remaining prices (weighted by 24h volume;
//     venues with zero volume receive equal unit weight).
func (pe *PriceEngine) ComputeIndexPrice(symbol string) decimal.Decimal {
	pe.mu.RLock()
	prices, volumes := pe.collectVenuePrices(symbol)
	pe.mu.RUnlock()

	if len(prices) == 0 {
		return common.Zero
	}
	if len(prices) == 1 {
		return prices[0]
	}

	// Reject outliers beyond 2% from median.
	threshold := decimal.NewFromInt(2)
	med := Median(prices)

	var filteredPrices []decimal.Decimal
	var filteredWeights []decimal.Decimal

	for i, p := range prices {
		deviation := p.Sub(med).Abs()
		limit := med.Mul(threshold).Div(decimal.NewFromInt(100))
		if deviation.LessThanOrEqual(limit) {
			filteredPrices = append(filteredPrices, p)
			filteredWeights = append(filteredWeights, volumes[i])
		}
	}

	// If all prices were rejected (extremely unlikely), fall back to simple median.
	if len(filteredPrices) == 0 {
		return med
	}
	if len(filteredPrices) == 1 {
		return filteredPrices[0]
	}

	return WeightedMedian(filteredPrices, filteredWeights)
}

// ComputeMarkPrice computes the mark price for a symbol given the index price
// and funding basis.
//
// Algorithm:
//  1. raw = indexPrice * (1 + fundingBasis)
//  2. Apply EMA dampening (alpha = 0.03) to smooth rapid movements.
//  3. Bound the result to within +/- 1% of the index price.
func (pe *PriceEngine) ComputeMarkPrice(symbol string, indexPrice, fundingBasis decimal.Decimal) decimal.Decimal {
	raw := indexPrice.Mul(common.One.Add(fundingBasis))

	pe.mu.Lock()
	ema, ok := pe.emaState[symbol]
	if !ok {
		ema = &EMAState{
			Alpha: decimal.NewFromFloat(0.03),
		}
		pe.emaState[symbol] = ema
	}

	var dampened decimal.Decimal
	if !ema.Initialized {
		dampened = raw
		ema.Value = raw
		ema.Initialized = true
	} else {
		// EMA: value = alpha * raw + (1 - alpha) * previous
		dampened = ema.Alpha.Mul(raw).Add(common.One.Sub(ema.Alpha).Mul(ema.Value))
		ema.Value = dampened
	}
	pe.mu.Unlock()

	// Bound mark price within +/- 1% of index.
	onePercent := decimal.NewFromFloat(0.01)
	lowerBound := indexPrice.Mul(common.One.Sub(onePercent))
	upperBound := indexPrice.Mul(common.One.Add(onePercent))

	return common.ClampD(dampened, lowerBound, upperBound)
}

// ComputeAll computes index and mark prices for all symbols that have venue
// data, using the provided funding basis per symbol. Symbols not present in
// fundingBases are assumed to have a zero basis. Returns a PriceTick for each
// symbol and notifies registered callbacks.
func (pe *PriceEngine) ComputeAll(fundingBases map[string]decimal.Decimal) []PriceTick {
	// Collect all known symbols.
	pe.mu.RLock()
	symbolSet := make(map[string]struct{})
	for _, symbolMap := range pe.venues {
		for sym := range symbolMap {
			symbolSet[sym] = struct{}{}
		}
	}
	pe.mu.RUnlock()

	var ticks []PriceTick

	for sym := range symbolSet {
		indexPrice := pe.ComputeIndexPrice(sym)
		if indexPrice.IsZero() {
			continue
		}

		basis := common.Zero
		if fundingBases != nil {
			if b, ok := fundingBases[sym]; ok {
				basis = b
			}
		}

		markPrice := pe.ComputeMarkPrice(sym, indexPrice, basis)

		pe.mu.Lock()
		pe.sequence++
		seq := pe.sequence
		pe.indexPrices[sym] = indexPrice
		pe.markPrices[sym] = markPrice

		// Collect venue ticks for this symbol.
		var venueTicks []VenueTick
		for _, symbolMap := range pe.venues {
			if tick, ok := symbolMap[sym]; ok {
				venueTicks = append(venueTicks, tick)
			}
		}
		pe.mu.Unlock()

		tick := PriceTick{
			Symbol:               sym,
			IndexPrice:           indexPrice,
			MarkPrice:            markPrice,
			LastFundingRate:      basis,
			EstimatedFundingRate: basis,
			VenuePrices:          venueTicks,
			Sequence:             seq,
			ComputedAt:           time.Now().UTC(),
		}
		ticks = append(ticks, tick)

		// Notify listeners.
		pe.mu.RLock()
		for _, cb := range pe.callbacks {
			cb(tick)
		}
		pe.mu.RUnlock()
	}

	return ticks
}

// GetMarkPrice returns the last computed mark price for a symbol.
func (pe *PriceEngine) GetMarkPrice(symbol string) decimal.Decimal {
	pe.mu.RLock()
	defer pe.mu.RUnlock()
	if p, ok := pe.markPrices[symbol]; ok {
		return p
	}
	return common.Zero
}

// GetIndexPrice returns the last computed index price for a symbol.
func (pe *PriceEngine) GetIndexPrice(symbol string) decimal.Decimal {
	pe.mu.RLock()
	defer pe.mu.RUnlock()
	if p, ok := pe.indexPrices[symbol]; ok {
		return p
	}
	return common.Zero
}

// Snapshot returns a map of symbol -> PriceTick reflecting the engine's
// current state. Each PriceTick contains the last computed index/mark prices
// and all venue ticks.
func (pe *PriceEngine) Snapshot() map[string]PriceTick {
	pe.mu.RLock()
	defer pe.mu.RUnlock()

	result := make(map[string]PriceTick)

	for sym, indexPrice := range pe.indexPrices {
		markPrice := pe.markPrices[sym]

		var venueTicks []VenueTick
		for _, symbolMap := range pe.venues {
			if tick, ok := symbolMap[sym]; ok {
				venueTicks = append(venueTicks, tick)
			}
		}

		result[sym] = PriceTick{
			Symbol:      sym,
			IndexPrice:  indexPrice,
			MarkPrice:   markPrice,
			VenuePrices: venueTicks,
			Sequence:    pe.sequence,
			ComputedAt:  time.Now().UTC(),
		}
	}

	return result
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

// collectVenuePrices gathers all mid prices and 24h volumes for a symbol
// across venues. Must be called under at least a read lock.
func (pe *PriceEngine) collectVenuePrices(symbol string) (prices []decimal.Decimal, weights []decimal.Decimal) {
	for _, symbolMap := range pe.venues {
		if tick, ok := symbolMap[symbol]; ok {
			prices = append(prices, tick.MidPrice)
			w := tick.Volume24h
			if w.IsZero() {
				w = common.One // equal weight for venues without volume data
			}
			weights = append(weights, w)
		}
	}
	return
}

// ---------------------------------------------------------------------------
// Standalone math helpers
// ---------------------------------------------------------------------------

// Median computes the simple median of a slice of decimals.
// The input slice is not modified. Returns zero for an empty slice.
func Median(values []decimal.Decimal) decimal.Decimal {
	n := len(values)
	if n == 0 {
		return common.Zero
	}

	sorted := make([]decimal.Decimal, n)
	copy(sorted, values)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].LessThan(sorted[j])
	})

	if n%2 == 1 {
		return sorted[n/2]
	}
	// Even count: average of the two middle values.
	return sorted[n/2-1].Add(sorted[n/2]).Div(decimal.NewFromInt(2))
}

// WeightedMedian computes the weighted median of values with corresponding
// weights. It finds the value where cumulative weight first reaches or
// exceeds 50% of total weight. The input slices are not modified.
// Returns zero if the inputs are empty or mismatched in length.
func WeightedMedian(values []decimal.Decimal, weights []decimal.Decimal) decimal.Decimal {
	n := len(values)
	if n == 0 || n != len(weights) {
		return common.Zero
	}
	if n == 1 {
		return values[0]
	}

	// Build index pairs and sort by value.
	type vw struct {
		value  decimal.Decimal
		weight decimal.Decimal
	}
	pairs := make([]vw, n)
	totalWeight := common.Zero
	for i := 0; i < n; i++ {
		pairs[i] = vw{value: values[i], weight: weights[i]}
		totalWeight = totalWeight.Add(weights[i])
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].value.LessThan(pairs[j].value)
	})

	// Walk sorted values, accumulating weight until we cross the 50% threshold.
	halfWeight := totalWeight.Div(decimal.NewFromInt(2))
	cumulative := common.Zero

	for i, p := range pairs {
		cumulative = cumulative.Add(p.weight)
		if cumulative.GreaterThanOrEqual(halfWeight) {
			// If cumulative weight exactly equals half and there is a next
			// element, interpolate between this and the next value.
			if cumulative.Equal(halfWeight) && i+1 < n {
				return p.value.Add(pairs[i+1].value).Div(decimal.NewFromInt(2))
			}
			return p.value
		}
	}

	// Should not be reached with valid inputs; defensive fallback.
	return pairs[n-1].value
}

// RejectOutliers removes any value that deviates more than threshold percent
// from the median of the provided prices. Returns a new slice; the input is
// not modified. Returns nil if all values are rejected.
func RejectOutliers(prices []decimal.Decimal, threshold decimal.Decimal) []decimal.Decimal {
	if len(prices) == 0 {
		return nil
	}

	med := Median(prices)
	if med.IsZero() {
		return prices
	}

	limit := med.Mul(threshold).Div(decimal.NewFromInt(100))

	var result []decimal.Decimal
	for _, p := range prices {
		deviation := p.Sub(med).Abs()
		if deviation.LessThanOrEqual(limit) {
			result = append(result, p)
		}
	}
	return result
}

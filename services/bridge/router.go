package bridge

import (
	"fmt"
	"sync"

	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
)

// Route constants for A/B book routing decisions.
const (
	RouteABook = "A_BOOK"
	RouteBBook = "B_BOOK"
)

// Hedge reason constants explain why a hedge was submitted.
const (
	ReasonExposureLimit = "exposure_limit_exceeded"
	ReasonRatioExceeded = "internalization_ratio_exceeded"
	ReasonManual        = "manual_hedge"
	ReasonAutoHedge     = "auto_hedge"
)

// ABBookConfig controls the A/B book routing behavior.
type ABBookConfig struct {
	// InternalizationRatio is the target fraction of total volume to keep on the
	// B-book (internalized). Value between 0.0 and 1.0. When the current ratio
	// is at or above this threshold, new flow is routed to the A-book.
	InternalizationRatio float64

	// MaxUnhedgedNotional is the maximum net unhedged exposure (in notional terms)
	// allowed per symbol before routing forces A-book.
	MaxUnhedgedNotional decimal.Decimal

	// HedgeDelayMs is the delay in milliseconds before submitting hedge orders.
	// This can be used to batch or throttle hedge activity.
	HedgeDelayMs int64

	// AutoHedgeEnabled controls whether the router automatically submits hedges
	// when exposure limits are breached.
	AutoHedgeEnabled bool

	// PreferredHedgeVenue is the name of the preferred venue for hedge execution.
	// If empty or unavailable, the first connected venue is used.
	PreferredHedgeVenue string
}

// ExposureTracker tracks the net unhedged exposure across symbols and the
// overall internalization ratio (B-book volume / total volume).
type ExposureTracker struct {
	// unhedgedNotional tracks the net unhedged notional per symbol.
	// Positive = net long exposure, negative = net short exposure.
	// The absolute value is compared against MaxUnhedgedNotional.
	unhedgedNotional map[string]decimal.Decimal

	// internalizedVolume is the cumulative notional volume kept on the B-book.
	internalizedVolume decimal.Decimal

	// totalVolume is the cumulative total notional volume processed.
	totalVolume decimal.Decimal

	mu sync.RWMutex
}

// NewExposureTracker creates a new ExposureTracker with empty state.
func NewExposureTracker() *ExposureTracker {
	return &ExposureTracker{
		unhedgedNotional:   make(map[string]decimal.Decimal),
		internalizedVolume: decimal.Zero,
		totalVolume:        decimal.Zero,
	}
}

// GetUnhedged returns the net unhedged notional for a symbol.
func (e *ExposureTracker) GetUnhedged(symbol string) decimal.Decimal {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.unhedgedNotional[symbol]
}

// InternalizationRatio returns the current internalization ratio.
// Returns 0.0 if no volume has been processed.
func (e *ExposureTracker) InternalizationRatio() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.internalizationRatio()
}

// internalizationRatio computes the ratio without locking. Caller must hold at
// least a read lock.
func (e *ExposureTracker) internalizationRatio() float64 {
	if e.totalVolume.IsZero() {
		return 0.0
	}
	ratio := e.internalizedVolume.Div(e.totalVolume)
	f, _ := ratio.Float64()
	return f
}

// recordVolume adds notional volume to the totals.
func (e *ExposureTracker) recordVolume(notional decimal.Decimal, internalized bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.totalVolume = e.totalVolume.Add(notional)
	if internalized {
		e.internalizedVolume = e.internalizedVolume.Add(notional)
	}
}

// addUnhedged increases the unhedged notional for a symbol.
// sign: positive for buy-side exposure, negative for sell-side.
func (e *ExposureTracker) addUnhedged(symbol string, signedNotional decimal.Decimal) {
	e.mu.Lock()
	defer e.mu.Unlock()
	current := e.unhedgedNotional[symbol]
	e.unhedgedNotional[symbol] = current.Add(signedNotional)
}

// reduceUnhedged decreases the absolute unhedged notional for a symbol after
// a hedge fill. The signedNotional should be in the opposite direction of the
// exposure being hedged.
func (e *ExposureTracker) reduceUnhedged(symbol string, signedNotional decimal.Decimal) {
	e.mu.Lock()
	defer e.mu.Unlock()
	current := e.unhedgedNotional[symbol]
	e.unhedgedNotional[symbol] = current.Add(signedNotional)
}

// HedgeRequest is a request to hedge exposure on an external venue.
type HedgeRequest struct {
	Symbol   string
	Side     string // SideBuy or SideSell
	Quantity decimal.Decimal
	Price    decimal.Decimal
	Reason   string
}

// RoutingDecision is the result of the A/B book routing decision.
type RoutingDecision struct {
	Route  string // RouteABook or RouteBBook
	Reason string
}

// Router implements the A/B book routing logic. It decides whether to
// internalize order flow (B-book) or hedge it on external venues (A-book),
// based on exposure limits and internalization ratio targets.
type Router struct {
	config    ABBookConfig
	exposure  *ExposureTracker
	venues    map[string]VenueAdapter
	hedgeQueue chan HedgeRequest

	mu sync.RWMutex
}

// NewRouter creates a new Router with the given configuration.
func NewRouter(config ABBookConfig) *Router {
	return &Router{
		config:     config,
		exposure:   NewExposureTracker(),
		venues:     make(map[string]VenueAdapter),
		hedgeQueue: make(chan HedgeRequest, 1000),
	}
}

// AddVenue registers a venue adapter with the router.
func (r *Router) AddVenue(name string, adapter VenueAdapter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.venues[name] = adapter
}

// RouteDecision determines whether a given order's notional value should be
// internalized (B-book) or hedged (A-book).
//
// Decision logic:
//  1. If adding this notional to the current unhedged exposure for the symbol
//     would exceed MaxUnhedgedNotional, route to A-book.
//  2. If the current internalization ratio is below the target, route to B-book.
//  3. Otherwise, route to A-book (internalization ratio exceeded).
func (r *Router) RouteDecision(symbol string, notional decimal.Decimal) RoutingDecision {
	r.mu.RLock()
	config := r.config
	r.mu.RUnlock()

	// Check exposure limit: would adding this notional exceed the max?
	currentUnhedged := r.exposure.GetUnhedged(symbol)
	projectedExposure := currentUnhedged.Abs().Add(notional.Abs())

	if projectedExposure.GreaterThan(config.MaxUnhedgedNotional) {
		return RoutingDecision{
			Route:  RouteABook,
			Reason: fmt.Sprintf("unhedged exposure %.4f + %.4f > max %.4f", currentUnhedged.Abs().InexactFloat64(), notional.Abs().InexactFloat64(), config.MaxUnhedgedNotional.InexactFloat64()),
		}
	}

	// Check internalization ratio.
	currentRatio := r.exposure.InternalizationRatio()
	if currentRatio < config.InternalizationRatio {
		return RoutingDecision{
			Route:  RouteBBook,
			Reason: fmt.Sprintf("internalization ratio %.4f < target %.4f", currentRatio, config.InternalizationRatio),
		}
	}

	return RoutingDecision{
		Route:  RouteABook,
		Reason: fmt.Sprintf("internalization ratio %.4f >= target %.4f", currentRatio, config.InternalizationRatio),
	}
}

// RecordFill records a fill and updates exposure tracking.
//
//   - All fills contribute to totalVolume.
//   - B-book fills also contribute to internalizedVolume and increase unhedged
//     notional for the symbol.
//   - A-book fills contribute only to totalVolume (they are hedged externally).
func (r *Router) RecordFill(symbol, side string, quantity, price decimal.Decimal, route string) {
	notional := quantity.Mul(price)

	internalized := route == RouteBBook
	r.exposure.recordVolume(notional, internalized)

	if internalized {
		// Track unhedged exposure with sign: BUY = positive, SELL = negative.
		signedNotional := notional
		if side == SideSell {
			signedNotional = notional.Neg()
		}
		r.exposure.addUnhedged(symbol, signedNotional)
	}
}

// SubmitHedge places a hedge order on the preferred (or first available) venue
// and updates exposure tracking on fill.
func (r *Router) SubmitHedge(req HedgeRequest) (*HedgeOrderResponse, error) {
	venue, err := r.selectVenue()
	if err != nil {
		return nil, err
	}

	orderReq := HedgeOrderRequest{
		Symbol:    req.Symbol,
		Side:      req.Side,
		Quantity:  req.Quantity,
		Price:     req.Price,
		OrderType: OrderTypeMarket,
	}

	resp, err := venue.PlaceOrder(orderReq)
	if err != nil {
		return nil, fmt.Errorf("hedge order on %s failed: %w", venue.Name(), err)
	}

	// On fill, reduce unhedged exposure.
	if resp.FilledQty.IsPositive() && (resp.Status == OrderStatusFilled || resp.Status == OrderStatusPartial) {
		hedgeNotional := resp.FilledQty.Mul(resp.FilledPrice)

		// Hedge is in the opposite direction of the exposure it covers:
		// If we hedge by BUYing, we are covering SHORT exposure (negative unhedged),
		// so we add positive notional to reduce the negative balance, and vice versa.
		signedNotional := hedgeNotional
		if req.Side == SideSell {
			signedNotional = hedgeNotional.Neg()
		}
		r.exposure.reduceUnhedged(req.Symbol, signedNotional)
	}

	return resp, nil
}

// selectVenue picks the venue to use for hedging.
// Prefers the configured PreferredHedgeVenue if it exists and is connected.
// Falls back to the first connected venue.
func (r *Router) selectVenue() (VenueAdapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(r.venues) == 0 {
		return nil, fmt.Errorf("no venues registered")
	}

	// Try preferred venue first.
	if r.config.PreferredHedgeVenue != "" {
		if v, ok := r.venues[r.config.PreferredHedgeVenue]; ok && v.IsConnected() {
			return v, nil
		}
	}

	// Fall back to first connected venue.
	for _, v := range r.venues {
		if v.IsConnected() {
			return v, nil
		}
	}

	return nil, fmt.Errorf("no connected venues available")
}

// GetExposure returns the net unhedged notional for a symbol.
func (r *Router) GetExposure(symbol string) decimal.Decimal {
	return r.exposure.GetUnhedged(symbol)
}

// GetInternalizationRatio returns the current B-book internalization ratio.
func (r *Router) GetInternalizationRatio() float64 {
	return r.exposure.InternalizationRatio()
}

// UpdateConfig atomically replaces the routing configuration.
func (r *Router) UpdateConfig(config ABBookConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.config = config
}

// GetConfig returns a copy of the current routing configuration.
func (r *Router) GetConfig() ABBookConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.config
}

// HedgeQueue returns the hedge request channel for consumers that process
// hedge orders asynchronously.
func (r *Router) HedgeQueue() <-chan HedgeRequest {
	return r.hedgeQueue
}

// EnqueueHedge submits a hedge request to the async queue.
func (r *Router) EnqueueHedge(req HedgeRequest) {
	r.hedgeQueue <- req
}

// Ensure MockVenue implements VenueAdapter at compile time.
var _ VenueAdapter = (*MockVenue)(nil)

// Unused import guard -- common is used for NewID in mock_venue.go and for
// decimal helpers. This is declared here as a compile-time check.
var _ = common.NewID

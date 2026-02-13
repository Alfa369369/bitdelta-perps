package bridge

import (
	"fmt"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
)

// MockVenueConfig controls the behavior of the mock venue.
type MockVenueConfig struct {
	// SlippageBps is the simulated slippage in basis points applied to fills.
	// For BUY orders, the fill price is increased; for SELL orders, it is decreased.
	SlippageBps decimal.Decimal

	// FillRatio controls what fraction of the order quantity is filled (0.0 to 1.0).
	// A value of 1.0 means full fills; 0.5 means half fills.
	FillRatio decimal.Decimal

	// RejectOrders causes all order placements to fail when true.
	RejectOrders bool
}

// DefaultMockVenueConfig returns a config that fully fills with zero slippage.
func DefaultMockVenueConfig() MockVenueConfig {
	return MockVenueConfig{
		SlippageBps: decimal.Zero,
		FillRatio:   common.One,
		RejectOrders: false,
	}
}

// MockVenue is a simulated venue adapter for testing. It tracks positions
// internally, applies configurable slippage to fills, and can generate
// market data updates via a channel.
type MockVenue struct {
	name      string
	config    MockVenueConfig
	connected bool
	positions map[string]*VenuePosition // symbol -> position
	orders    []HedgeOrderResponse      // order history
	mdCh      chan MarketDataUpdate      // channel to push market data updates

	mu sync.RWMutex
}

// NewMockVenue creates a new MockVenue with the given name and configuration.
func NewMockVenue(name string, config MockVenueConfig) *MockVenue {
	return &MockVenue{
		name:      name,
		config:    config,
		positions: make(map[string]*VenuePosition),
		mdCh:      make(chan MarketDataUpdate, 100),
	}
}

// Name returns the venue name.
func (m *MockVenue) Name() string {
	return m.name
}

// Connect simulates establishing a connection.
func (m *MockVenue) Connect() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.connected = true
	return nil
}

// Disconnect simulates shutting down the connection.
func (m *MockVenue) Disconnect() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.connected = false
	return nil
}

// IsConnected reports whether the mock venue is connected.
func (m *MockVenue) IsConnected() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.connected
}

// SubscribeMarketData starts a goroutine that reads from the internal market
// data channel and invokes the callback for each update. Test code should push
// updates into the channel returned by MarketDataChannel().
func (m *MockVenue) SubscribeMarketData(symbols []string, callback func(MarketDataUpdate)) error {
	m.mu.RLock()
	if !m.connected {
		m.mu.RUnlock()
		return fmt.Errorf("mock venue %s: not connected", m.name)
	}
	m.mu.RUnlock()

	go func() {
		for update := range m.mdCh {
			callback(update)
		}
	}()

	return nil
}

// MarketDataChannel returns the channel that test code can use to inject
// market data updates into the mock venue.
func (m *MockVenue) MarketDataChannel() chan<- MarketDataUpdate {
	return m.mdCh
}

// PlaceOrder simulates order execution with configurable slippage and fill ratio.
func (m *MockVenue) PlaceOrder(req HedgeOrderRequest) (*HedgeOrderResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.connected {
		return nil, fmt.Errorf("mock venue %s: not connected", m.name)
	}

	if m.config.RejectOrders {
		return &HedgeOrderResponse{
			VenueOrderID: common.NewID(),
			Status:       OrderStatusRejected,
			FilledQty:    decimal.Zero,
			FilledPrice:  decimal.Zero,
		}, nil
	}

	// Calculate fill quantity.
	filledQty := req.Quantity.Mul(m.config.FillRatio)

	// Calculate fill price with slippage.
	fillPrice := m.applySlippage(req.Price, req.Side)

	// Determine status.
	status := OrderStatusFilled
	if filledQty.LessThan(req.Quantity) {
		if filledQty.IsZero() {
			status = OrderStatusRejected
		} else {
			status = OrderStatusPartial
		}
	}

	resp := HedgeOrderResponse{
		VenueOrderID: common.NewID(),
		Status:       status,
		FilledQty:    filledQty,
		FilledPrice:  fillPrice,
	}

	// Update internal position tracking.
	if filledQty.IsPositive() {
		m.updatePosition(req.Symbol, req.Side, filledQty, fillPrice)
	}

	m.orders = append(m.orders, resp)
	return &resp, nil
}

// CancelOrder simulates canceling an order. Since mock fills are immediate,
// this is effectively a no-op.
func (m *MockVenue) CancelOrder(venueOrderID string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.connected {
		return fmt.Errorf("mock venue %s: not connected", m.name)
	}
	return nil
}

// GetPositions returns a snapshot of all positions held on the mock venue.
func (m *MockVenue) GetPositions() ([]VenuePosition, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.connected {
		return nil, fmt.Errorf("mock venue %s: not connected", m.name)
	}

	result := make([]VenuePosition, 0, len(m.positions))
	for _, pos := range m.positions {
		result = append(result, *pos)
	}
	return result, nil
}

// SetConfig allows test code to change the mock's behavior at runtime.
func (m *MockVenue) SetConfig(config MockVenueConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.config = config
}

// OrderHistory returns a copy of all order responses generated by the mock.
func (m *MockVenue) OrderHistory() []HedgeOrderResponse {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]HedgeOrderResponse, len(m.orders))
	copy(result, m.orders)
	return result
}

// PushMarketData is a convenience method for injecting a market data update.
func (m *MockVenue) PushMarketData(symbol string, bid, ask, last decimal.Decimal) {
	m.mdCh <- MarketDataUpdate{
		Venue:     m.name,
		Symbol:    symbol,
		BidPrice:  bid,
		AskPrice:  ask,
		LastPrice: last,
		Volume24h: decimal.Zero,
		Timestamp: time.Now(),
	}
}

// applySlippage adjusts the price by the configured slippage basis points.
// BUY orders pay more (price goes up), SELL orders receive less (price goes down).
func (m *MockVenue) applySlippage(price decimal.Decimal, side string) decimal.Decimal {
	if m.config.SlippageBps.IsZero() {
		return price
	}

	// slippage = price * bps / 10000
	slippageAmount := price.Mul(m.config.SlippageBps).Div(decimal.NewFromInt(10000))

	switch side {
	case SideBuy:
		return price.Add(slippageAmount)
	case SideSell:
		return price.Sub(slippageAmount)
	default:
		return price
	}
}

// updatePosition updates the internal position for a symbol after a fill.
// BUY increases long / decreases short; SELL increases short / decreases long.
func (m *MockVenue) updatePosition(symbol, side string, qty, price decimal.Decimal) {
	pos, exists := m.positions[symbol]
	if !exists {
		posSide := SideLong
		if side == SideSell {
			posSide = SideShort
		}
		m.positions[symbol] = &VenuePosition{
			Symbol:        symbol,
			Side:          posSide,
			Quantity:      qty,
			EntryPrice:    price,
			UnrealizedPnL: decimal.Zero,
		}
		return
	}

	// Same direction: increase position with weighted average entry.
	if (side == SideBuy && pos.Side == SideLong) || (side == SideSell && pos.Side == SideShort) {
		// New entry price = (oldQty * oldEntry + newQty * newPrice) / (oldQty + newQty)
		totalNotional := pos.Quantity.Mul(pos.EntryPrice).Add(qty.Mul(price))
		newQty := pos.Quantity.Add(qty)
		if newQty.IsPositive() {
			pos.EntryPrice = totalNotional.Div(newQty)
		}
		pos.Quantity = newQty
		return
	}

	// Opposite direction: reduce or flip position.
	if qty.GreaterThanOrEqual(pos.Quantity) {
		remainder := qty.Sub(pos.Quantity)
		if remainder.IsZero() {
			// Position fully closed.
			delete(m.positions, symbol)
		} else {
			// Position flipped.
			newSide := SideLong
			if side == SideSell {
				newSide = SideShort
			}
			pos.Side = newSide
			pos.Quantity = remainder
			pos.EntryPrice = price
			pos.UnrealizedPnL = decimal.Zero
		}
	} else {
		// Partial close; entry price unchanged.
		pos.Quantity = pos.Quantity.Sub(qty)
	}
}

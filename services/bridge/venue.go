package bridge

import (
	"time"

	"github.com/shopspring/decimal"
)

// VenueAdapter defines the interface for connecting to an external liquidity
// venue (e.g., Binance, OKX, Bybit). Implementations handle venue-specific
// protocols and translate to/from the canonical bridge types.
type VenueAdapter interface {
	// Name returns the unique identifier for this venue (e.g., "binance", "okx").
	Name() string

	// Connect establishes the connection to the venue (WebSocket, REST session, etc.).
	Connect() error

	// Disconnect cleanly shuts down the venue connection.
	Disconnect() error

	// SubscribeMarketData subscribes to real-time market data for the given symbols.
	// The callback is invoked on each update from the venue.
	SubscribeMarketData(symbols []string, callback func(MarketDataUpdate)) error

	// PlaceOrder submits a hedge order to the venue and returns the fill result.
	PlaceOrder(req HedgeOrderRequest) (*HedgeOrderResponse, error)

	// CancelOrder cancels a resting order on the venue by its venue-assigned ID.
	CancelOrder(venueOrderID string) error

	// GetPositions returns the current open positions on the venue.
	GetPositions() ([]VenuePosition, error)

	// IsConnected reports whether the venue adapter currently has an active connection.
	IsConnected() bool
}

// MarketDataUpdate represents a single market data tick from an external venue.
type MarketDataUpdate struct {
	Venue     string
	Symbol    string
	BidPrice  decimal.Decimal
	AskPrice  decimal.Decimal
	LastPrice decimal.Decimal
	Volume24h decimal.Decimal
	Timestamp time.Time
}

// OrderType constants for hedge orders.
const (
	OrderTypeLimit  = "LIMIT"
	OrderTypeMarket = "MARKET"
)

// Side constants for hedge orders and positions.
const (
	SideBuy  = "BUY"
	SideSell = "SELL"
	SideLong = "LONG"
	SideShort = "SHORT"
)

// Order status constants.
const (
	OrderStatusNew       = "NEW"
	OrderStatusFilled    = "FILLED"
	OrderStatusPartial   = "PARTIAL"
	OrderStatusCanceled  = "CANCELED"
	OrderStatusRejected  = "REJECTED"
)

// HedgeOrderRequest is a request to place a hedge order on an external venue.
type HedgeOrderRequest struct {
	Symbol    string
	Side      string // SideBuy or SideSell
	Quantity  decimal.Decimal
	Price     decimal.Decimal
	OrderType string // OrderTypeLimit or OrderTypeMarket
}

// HedgeOrderResponse is the result of a hedge order placement.
type HedgeOrderResponse struct {
	VenueOrderID string
	Status       string // OrderStatusFilled, OrderStatusPartial, etc.
	FilledQty    decimal.Decimal
	FilledPrice  decimal.Decimal
}

// VenuePosition represents an open position on an external venue.
type VenuePosition struct {
	Symbol        string
	Side          string // SideLong or SideShort
	Quantity      decimal.Decimal
	EntryPrice    decimal.Decimal
	UnrealizedPnL decimal.Decimal
}

package matchingengine

import (
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
)

// Side represents the order side (buy or sell).
type Side int

const (
	Buy Side = iota
	Sell
)

func (s Side) String() string {
	switch s {
	case Buy:
		return "Buy"
	case Sell:
		return "Sell"
	default:
		return "Unknown"
	}
}

// Opposite returns the opposite side.
func (s Side) Opposite() Side {
	if s == Buy {
		return Sell
	}
	return Buy
}

// OrderType represents the order type.
type OrderType int

const (
	Limit OrderType = iota
	Market
)

func (t OrderType) String() string {
	switch t {
	case Limit:
		return "Limit"
	case Market:
		return "Market"
	default:
		return "Unknown"
	}
}

// TimeInForce controls the lifetime and matching behavior of an order.
type TimeInForce int

const (
	GTC      TimeInForce = iota // Good-til-cancelled: rest on book after partial fill
	IOC                         // Immediate-or-cancel: fill what you can, cancel the rest
	FOK                         // Fill-or-kill: fill entirely or reject
	PostOnly                    // Maker-only: reject if the order would take liquidity
)

func (tif TimeInForce) String() string {
	switch tif {
	case GTC:
		return "GTC"
	case IOC:
		return "IOC"
	case FOK:
		return "FOK"
	case PostOnly:
		return "PostOnly"
	default:
		return "Unknown"
	}
}

// OrderStatus represents the lifecycle state of an order.
type OrderStatus int

const (
	OrderNew            OrderStatus = iota
	OrderPartiallyFilled
	OrderFilled
	OrderCanceled
	OrderRejected
)

func (s OrderStatus) String() string {
	switch s {
	case OrderNew:
		return "New"
	case OrderPartiallyFilled:
		return "PartiallyFilled"
	case OrderFilled:
		return "Filled"
	case OrderCanceled:
		return "Canceled"
	case OrderRejected:
		return "Rejected"
	default:
		return "Unknown"
	}
}

// Order represents an order submitted to the matching engine.
type Order struct {
	ID            string
	UserID        string
	Symbol        string
	Side          Side
	Type          OrderType
	Price         decimal.Decimal
	Quantity      decimal.Decimal
	RemainingQty  decimal.Decimal
	TimeInForce   TimeInForce
	ReduceOnly    bool
	IsLiquidation bool
	Timestamp     time.Time
	Sequence      int64
}

// Fill represents a trade produced by the matching engine.
type Fill struct {
	TradeID      string
	Symbol       string
	MakerOrderID string
	MakerUserID  string
	TakerOrderID string
	TakerUserID  string
	TakerSide    Side
	Price        decimal.Decimal
	Quantity     decimal.Decimal
	Timestamp    time.Time
	Sequence     int64
}

// OrderUpdate is an acknowledgement of an order state change.
type OrderUpdate struct {
	OrderID      string
	Status       OrderStatus
	FilledQty    decimal.Decimal
	RemainingQty decimal.Decimal
	Timestamp    time.Time
}

// PriceLevel groups all orders resting at a single price.
// Orders within a level are maintained in FIFO (time-priority) order.
type PriceLevel struct {
	Price  decimal.Decimal
	Orders []*Order
}

// totalQuantity returns the total remaining quantity at this price level.
func (pl *PriceLevel) totalQuantity() decimal.Decimal {
	total := common.Zero
	for _, o := range pl.Orders {
		total = total.Add(o.RemainingQty)
	}
	return total
}

// OrderBook is a deterministic price-time priority order book for a single symbol.
//
// Bids are sorted in descending price order (best/highest bid first).
// Asks are sorted in ascending price order (best/lowest ask first).
// Within each price level, orders are matched in FIFO order (earliest first).
//
// The sequence counter provides a monotonically increasing identifier for
// events, ensuring deterministic replay.
type OrderBook struct {
	symbol   string
	bids     []PriceLevel
	asks     []PriceLevel
	orders   map[string]*Order // orderID -> *Order for O(1) lookup/cancel
	sequence int64
}

// NewOrderBook creates an empty order book for the given symbol.
func NewOrderBook(symbol string) *OrderBook {
	return &OrderBook{
		symbol: symbol,
		bids:   make([]PriceLevel, 0),
		asks:   make([]PriceLevel, 0),
		orders: make(map[string]*Order),
	}
}

// nextSequence increments and returns the next sequence number.
func (ob *OrderBook) nextSequence() int64 {
	ob.sequence++
	return ob.sequence
}

// PlaceOrder processes an incoming order against the book and returns
// any resulting fills and order updates. The behavior depends on the
// order type and time-in-force:
//
//   - Limit GTC: match against opposite side, rest remainder on book.
//   - Limit IOC: match against opposite side, cancel unfilled remainder.
//   - Limit FOK: fill entirely or reject (no partial fill).
//   - Limit PostOnly: reject if it would match (maker only).
//   - Market: match until filled or book exhausted, reject any remainder.
func (ob *OrderBook) PlaceOrder(order *Order) (fills []Fill, updates []OrderUpdate) {
	now := order.Timestamp
	order.Sequence = ob.nextSequence()
	order.RemainingQty = order.Quantity

	switch order.Type {
	case Market:
		return ob.processMarketOrder(order, now)
	case Limit:
		return ob.processLimitOrder(order, now)
	default:
		// Unknown order type: reject.
		updates = append(updates, OrderUpdate{
			OrderID:      order.ID,
			Status:       OrderRejected,
			FilledQty:    common.Zero,
			RemainingQty: order.Quantity,
			Timestamp:    now,
		})
		return fills, updates
	}
}

// processMarketOrder matches a market order against the opposite side of the
// book. Any unfilled remainder is rejected (market orders never rest).
func (ob *OrderBook) processMarketOrder(order *Order, now time.Time) ([]Fill, []OrderUpdate) {
	fills, updates := ob.match(order, now)

	if order.RemainingQty.IsPositive() {
		// Unfilled remainder is rejected for market orders.
		updates = append(updates, OrderUpdate{
			OrderID:      order.ID,
			Status:       OrderRejected,
			FilledQty:    order.Quantity.Sub(order.RemainingQty),
			RemainingQty: order.RemainingQty,
			Timestamp:    now,
		})
	}
	return fills, updates
}

// processLimitOrder handles all limit order TIF variants.
func (ob *OrderBook) processLimitOrder(order *Order, now time.Time) ([]Fill, []OrderUpdate) {
	switch order.TimeInForce {
	case PostOnly:
		return ob.processPostOnly(order, now)
	case FOK:
		return ob.processFOK(order, now)
	case IOC:
		return ob.processIOC(order, now)
	default: // GTC
		return ob.processGTC(order, now)
	}
}

// processPostOnly adds a limit order to the book only if it would not
// immediately match. If it would cross the spread, the order is rejected.
func (ob *OrderBook) processPostOnly(order *Order, now time.Time) ([]Fill, []OrderUpdate) {
	if ob.wouldMatch(order) {
		return nil, []OrderUpdate{{
			OrderID:      order.ID,
			Status:       OrderRejected,
			FilledQty:    common.Zero,
			RemainingQty: order.Quantity,
			Timestamp:    now,
		}}
	}

	ob.addToBook(order)
	return nil, []OrderUpdate{{
		OrderID:      order.ID,
		Status:       OrderNew,
		FilledQty:    common.Zero,
		RemainingQty: order.Quantity,
		Timestamp:    now,
	}}
}

// processFOK checks whether the order can be entirely filled. If not,
// the order is rejected without any partial execution.
func (ob *OrderBook) processFOK(order *Order, now time.Time) ([]Fill, []OrderUpdate) {
	available := ob.availableQuantity(order)
	if available.LessThan(order.Quantity) {
		return nil, []OrderUpdate{{
			OrderID:      order.ID,
			Status:       OrderRejected,
			FilledQty:    common.Zero,
			RemainingQty: order.Quantity,
			Timestamp:    now,
		}}
	}
	// Full fill is possible; proceed with matching.
	return ob.match(order, now)
}

// processIOC matches as much as possible and cancels the unfilled remainder.
func (ob *OrderBook) processIOC(order *Order, now time.Time) ([]Fill, []OrderUpdate) {
	fills, updates := ob.match(order, now)

	if order.RemainingQty.IsPositive() {
		updates = append(updates, OrderUpdate{
			OrderID:      order.ID,
			Status:       OrderCanceled,
			FilledQty:    order.Quantity.Sub(order.RemainingQty),
			RemainingQty: order.RemainingQty,
			Timestamp:    now,
		})
	}
	return fills, updates
}

// processGTC matches what it can and rests the remainder on the book.
func (ob *OrderBook) processGTC(order *Order, now time.Time) ([]Fill, []OrderUpdate) {
	fills, updates := ob.match(order, now)

	if order.RemainingQty.IsPositive() {
		ob.addToBook(order)
		status := OrderNew
		if order.RemainingQty.LessThan(order.Quantity) {
			status = OrderPartiallyFilled
		}
		updates = append(updates, OrderUpdate{
			OrderID:      order.ID,
			Status:       status,
			FilledQty:    order.Quantity.Sub(order.RemainingQty),
			RemainingQty: order.RemainingQty,
			Timestamp:    now,
		})
	}
	return fills, updates
}

// wouldMatch returns true if the order would immediately match against
// resting orders on the opposite side.
func (ob *OrderBook) wouldMatch(order *Order) bool {
	if order.Side == Buy {
		if len(ob.asks) == 0 {
			return false
		}
		return order.Price.GreaterThanOrEqual(ob.asks[0].Price)
	}
	if len(ob.bids) == 0 {
		return false
	}
	return order.Price.LessThanOrEqual(ob.bids[0].Price)
}

// availableQuantity computes how much quantity is available to fill against
// at matchable price levels. This is used by FOK to check feasibility
// without mutating the book.
func (ob *OrderBook) availableQuantity(order *Order) decimal.Decimal {
	total := common.Zero
	var levels []PriceLevel
	if order.Side == Buy {
		levels = ob.asks
	} else {
		levels = ob.bids
	}
	for _, lvl := range levels {
		if order.Type == Limit && !ob.priceMatchable(order, lvl.Price) {
			break
		}
		total = total.Add(lvl.totalQuantity())
		if total.GreaterThanOrEqual(order.Quantity) {
			return total
		}
	}
	return total
}

// priceMatchable returns true if the price level is matchable for the given
// incoming order.
func (ob *OrderBook) priceMatchable(order *Order, levelPrice decimal.Decimal) bool {
	if order.Side == Buy {
		return order.Price.GreaterThanOrEqual(levelPrice)
	}
	return order.Price.LessThanOrEqual(levelPrice)
}

// match walks the opposite side of the book, generating fills for each
// matched resting order. It mutates both the incoming order and the book.
func (ob *OrderBook) match(order *Order, now time.Time) ([]Fill, []OrderUpdate) {
	var fills []Fill
	var updates []OrderUpdate

	oppositeSide := ob.oppositeLevels(order.Side)

	for order.RemainingQty.IsPositive() && len(*oppositeSide) > 0 {
		bestLevel := &(*oppositeSide)[0]

		// For limit orders, check that the price is matchable.
		if order.Type == Limit && !ob.priceMatchable(order, bestLevel.Price) {
			break
		}

		// Walk orders within this price level (time priority).
		for order.RemainingQty.IsPositive() && len(bestLevel.Orders) > 0 {
			makerOrder := bestLevel.Orders[0]
			fillQty := common.MinD(order.RemainingQty, makerOrder.RemainingQty)

			seq := ob.nextSequence()

			fill := Fill{
				TradeID:      common.NewID(),
				Symbol:       ob.symbol,
				MakerOrderID: makerOrder.ID,
				MakerUserID:  makerOrder.UserID,
				TakerOrderID: order.ID,
				TakerUserID:  order.UserID,
				TakerSide:    order.Side,
				Price:        makerOrder.Price, // Trade at the maker's (resting) price.
				Quantity:     fillQty,
				Timestamp:    now,
				Sequence:     seq,
			}
			fills = append(fills, fill)

			// Update quantities.
			order.RemainingQty = order.RemainingQty.Sub(fillQty)
			makerOrder.RemainingQty = makerOrder.RemainingQty.Sub(fillQty)

			// Determine maker order status.
			if makerOrder.RemainingQty.IsZero() {
				delete(ob.orders, makerOrder.ID)
				// Remove the maker from the front of the level.
				bestLevel.Orders = bestLevel.Orders[1:]
				updates = append(updates, OrderUpdate{
					OrderID:      makerOrder.ID,
					Status:       OrderFilled,
					FilledQty:    makerOrder.Quantity,
					RemainingQty: common.Zero,
					Timestamp:    now,
				})
			} else {
				updates = append(updates, OrderUpdate{
					OrderID:      makerOrder.ID,
					Status:       OrderPartiallyFilled,
					FilledQty:    makerOrder.Quantity.Sub(makerOrder.RemainingQty),
					RemainingQty: makerOrder.RemainingQty,
					Timestamp:    now,
				})
			}
		}

		// If the price level is empty, remove it.
		if len(bestLevel.Orders) == 0 {
			*oppositeSide = (*oppositeSide)[1:]
		}
	}

	// Generate a taker fill-status update if there were fills.
	if len(fills) > 0 {
		status := OrderFilled
		if order.RemainingQty.IsPositive() {
			status = OrderPartiallyFilled
		}
		updates = append(updates, OrderUpdate{
			OrderID:      order.ID,
			Status:       status,
			FilledQty:    order.Quantity.Sub(order.RemainingQty),
			RemainingQty: order.RemainingQty,
			Timestamp:    now,
		})
	}

	return fills, updates
}

// oppositeLevels returns a pointer to the price-level slice on the opposite
// side so it can be mutated during matching.
func (ob *OrderBook) oppositeLevels(side Side) *[]PriceLevel {
	if side == Buy {
		return &ob.asks
	}
	return &ob.bids
}

// addToBook inserts an order into the correct price level on its side.
// If a level at that price already exists, the order is appended (preserving
// time priority). Otherwise, a new level is inserted at the correct sorted
// position via binary search.
func (ob *OrderBook) addToBook(order *Order) {
	ob.orders[order.ID] = order

	if order.Side == Buy {
		ob.bids = insertLevel(ob.bids, order, true)
	} else {
		ob.asks = insertLevel(ob.asks, order, false)
	}
}

// insertLevel inserts an order into the sorted price level slice.
// For descending=true (bids): higher prices come first.
// For descending=false (asks): lower prices come first.
func insertLevel(levels []PriceLevel, order *Order, descending bool) []PriceLevel {
	price := order.Price

	// Binary search for the correct position.
	idx := sort.Search(len(levels), func(i int) bool {
		if descending {
			// Bids: sorted descending. We want the first index where
			// levels[i].Price <= price (i.e., price > levels[i].Price is false).
			return levels[i].Price.LessThanOrEqual(price)
		}
		// Asks: sorted ascending. We want the first index where
		// levels[i].Price >= price.
		return levels[i].Price.GreaterThanOrEqual(price)
	})

	if idx < len(levels) && levels[idx].Price.Equal(price) {
		// Level exists; append order (time priority maintained by arrival order).
		levels[idx].Orders = append(levels[idx].Orders, order)
		return levels
	}

	// Insert a new level at idx.
	newLevel := PriceLevel{
		Price:  price,
		Orders: []*Order{order},
	}
	levels = append(levels, PriceLevel{})
	copy(levels[idx+1:], levels[idx:])
	levels[idx] = newLevel
	return levels
}

// removeFromLevel removes a specific order from its price level and cleans
// up the level if it becomes empty. Returns true if the order was found.
func (ob *OrderBook) removeFromLevel(order *Order) bool {
	var levels *[]PriceLevel
	if order.Side == Buy {
		levels = &ob.bids
	} else {
		levels = &ob.asks
	}

	for i := range *levels {
		if !(*levels)[i].Price.Equal(order.Price) {
			continue
		}
		lvl := &(*levels)[i]
		for j, o := range lvl.Orders {
			if o.ID == order.ID {
				lvl.Orders = append(lvl.Orders[:j], lvl.Orders[j+1:]...)
				if len(lvl.Orders) == 0 {
					*levels = append((*levels)[:i], (*levels)[i+1:]...)
				}
				return true
			}
		}
		return false
	}
	return false
}

// CancelOrder removes a resting order from the book by ID.
// Returns nil if the order is not found.
func (ob *OrderBook) CancelOrder(orderID string) *OrderUpdate {
	order, ok := ob.orders[orderID]
	if !ok {
		return nil
	}

	ob.removeFromLevel(order)
	delete(ob.orders, orderID)

	return &OrderUpdate{
		OrderID:      orderID,
		Status:       OrderCanceled,
		FilledQty:    order.Quantity.Sub(order.RemainingQty),
		RemainingQty: order.RemainingQty,
		Timestamp:    time.Now(),
	}
}

// CancelAllForUser cancels all resting orders for the given user.
func (ob *OrderBook) CancelAllForUser(userID string) []OrderUpdate {
	var updates []OrderUpdate
	var toCancel []string

	for id, order := range ob.orders {
		if order.UserID == userID {
			toCancel = append(toCancel, id)
		}
	}

	// Sort to ensure deterministic cancel order.
	sort.Strings(toCancel)

	for _, id := range toCancel {
		if upd := ob.CancelOrder(id); upd != nil {
			updates = append(updates, *upd)
		}
	}

	return updates
}

// BestBid returns the best (highest) bid price. Returns decimal.Zero if there
// are no bids.
func (ob *OrderBook) BestBid() decimal.Decimal {
	if len(ob.bids) == 0 {
		return common.Zero
	}
	return ob.bids[0].Price
}

// BestAsk returns the best (lowest) ask price. Returns decimal.Zero if there
// are no asks.
func (ob *OrderBook) BestAsk() decimal.Decimal {
	if len(ob.asks) == 0 {
		return common.Zero
	}
	return ob.asks[0].Price
}

// Depth returns up to `levels` price levels from each side of the book.
// The returned PriceLevel structs are shallow copies (they share Order pointers
// with the book) and are intended for read-only use (e.g., depth snapshots).
func (ob *OrderBook) Depth(levels int) (bids []PriceLevel, asks []PriceLevel) {
	bidCount := levels
	if bidCount > len(ob.bids) {
		bidCount = len(ob.bids)
	}
	askCount := levels
	if askCount > len(ob.asks) {
		askCount = len(ob.asks)
	}

	bids = make([]PriceLevel, bidCount)
	copy(bids, ob.bids[:bidCount])

	asks = make([]PriceLevel, askCount)
	copy(asks, ob.asks[:askCount])

	return bids, asks
}

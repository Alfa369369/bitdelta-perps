package matchingengine

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/bitdelta/perps/libs/common"
)

// --------------------------------------------------------------------------
// Helpers
// --------------------------------------------------------------------------

func newLimitOrder(id, userID string, side Side, price, qty string) *Order {
	return &Order{
		ID:          id,
		UserID:      userID,
		Symbol:      "BTC-USD",
		Side:        side,
		Type:        Limit,
		Price:       common.D(price),
		Quantity:    common.D(qty),
		TimeInForce: GTC,
		Timestamp:   time.Now(),
	}
}

func newMarketOrder(id, userID string, side Side, qty string) *Order {
	return &Order{
		ID:          id,
		UserID:      userID,
		Symbol:      "BTC-USD",
		Side:        side,
		Type:        Market,
		Quantity:    common.D(qty),
		TimeInForce: GTC, // ignored for market orders
		Timestamp:   time.Now(),
	}
}

func newIOCOrder(id, userID string, side Side, price, qty string) *Order {
	o := newLimitOrder(id, userID, side, price, qty)
	o.TimeInForce = IOC
	return o
}

func newFOKOrder(id, userID string, side Side, price, qty string) *Order {
	o := newLimitOrder(id, userID, side, price, qty)
	o.TimeInForce = FOK
	return o
}

func newPostOnlyOrder(id, userID string, side Side, price, qty string) *Order {
	o := newLimitOrder(id, userID, side, price, qty)
	o.TimeInForce = PostOnly
	return o
}

func assertDecimalEq(t *testing.T, label string, expected, actual decimal.Decimal) {
	t.Helper()
	if !expected.Equal(actual) {
		t.Errorf("%s: expected %s, got %s", label, expected, actual)
	}
}

func assertStatus(t *testing.T, label string, expected, actual OrderStatus) {
	t.Helper()
	if expected != actual {
		t.Errorf("%s: expected status %s, got %s", label, expected, actual)
	}
}

// --------------------------------------------------------------------------
// Tests
// --------------------------------------------------------------------------

func TestLimitOrderPlacement(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	order := newLimitOrder("o1", "user1", Buy, "50000", "1.5")
	fills, updates := ob.PlaceOrder(order)

	if len(fills) != 0 {
		t.Fatalf("expected 0 fills, got %d", len(fills))
	}
	if len(updates) != 1 {
		t.Fatalf("expected 1 update, got %d", len(updates))
	}

	assertStatus(t, "order status", OrderNew, updates[0].Status)
	assertDecimalEq(t, "remaining qty", common.D("1.5"), updates[0].RemainingQty)
	assertDecimalEq(t, "filled qty", common.Zero, updates[0].FilledQty)

	// Verify the order is on the book.
	assertDecimalEq(t, "best bid", common.D("50000"), ob.BestBid())
	assertDecimalEq(t, "best ask", common.Zero, ob.BestAsk())

	// Verify order is in the map.
	if _, ok := ob.orders["o1"]; !ok {
		t.Error("order o1 should be in the orders map")
	}
}

func TestLimitOrderMatch(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Place a resting sell.
	ob.PlaceOrder(newLimitOrder("sell1", "maker", Sell, "50000", "1"))

	// Place a crossing buy.
	fills, updates := ob.PlaceOrder(newLimitOrder("buy1", "taker", Buy, "50000", "1"))

	if len(fills) != 1 {
		t.Fatalf("expected 1 fill, got %d", len(fills))
	}

	fill := fills[0]
	assertDecimalEq(t, "fill price", common.D("50000"), fill.Price)
	assertDecimalEq(t, "fill qty", common.D("1"), fill.Quantity)
	if fill.MakerOrderID != "sell1" {
		t.Errorf("expected maker sell1, got %s", fill.MakerOrderID)
	}
	if fill.TakerOrderID != "buy1" {
		t.Errorf("expected taker buy1, got %s", fill.TakerOrderID)
	}
	if fill.TakerSide != Buy {
		t.Errorf("expected taker side Buy, got %s", fill.TakerSide)
	}

	// Both orders should be fully filled.
	foundMakerFill := false
	foundTakerFill := false
	for _, u := range updates {
		if u.OrderID == "sell1" {
			assertStatus(t, "maker status", OrderFilled, u.Status)
			foundMakerFill = true
		}
		if u.OrderID == "buy1" {
			assertStatus(t, "taker status", OrderFilled, u.Status)
			foundTakerFill = true
		}
	}
	if !foundMakerFill {
		t.Error("missing maker order update")
	}
	if !foundTakerFill {
		t.Error("missing taker order update")
	}

	// Book should be empty.
	assertDecimalEq(t, "best bid", common.Zero, ob.BestBid())
	assertDecimalEq(t, "best ask", common.Zero, ob.BestAsk())
}

func TestPartialFill(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Place a large resting buy.
	ob.PlaceOrder(newLimitOrder("buy1", "maker", Buy, "50000", "10"))

	// Smaller sell crosses.
	fills, updates := ob.PlaceOrder(newLimitOrder("sell1", "taker", Sell, "50000", "3"))

	if len(fills) != 1 {
		t.Fatalf("expected 1 fill, got %d", len(fills))
	}
	assertDecimalEq(t, "fill qty", common.D("3"), fills[0].Quantity)

	// Taker should be fully filled.
	var takerUpdate, makerUpdate *OrderUpdate
	for i := range updates {
		switch updates[i].OrderID {
		case "sell1":
			takerUpdate = &updates[i]
		case "buy1":
			makerUpdate = &updates[i]
		}
	}

	if takerUpdate == nil {
		t.Fatal("missing taker update")
	}
	assertStatus(t, "taker status", OrderFilled, takerUpdate.Status)

	if makerUpdate == nil {
		t.Fatal("missing maker update")
	}
	assertStatus(t, "maker status", OrderPartiallyFilled, makerUpdate.Status)
	assertDecimalEq(t, "maker remaining", common.D("7"), makerUpdate.RemainingQty)

	// Maker should still be on the book.
	assertDecimalEq(t, "best bid", common.D("50000"), ob.BestBid())
	if ob.orders["buy1"].RemainingQty.String() != "7" {
		t.Errorf("expected remaining 7, got %s", ob.orders["buy1"].RemainingQty)
	}
}

func TestPriceTimePriority(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Second)
	t2 := t0.Add(2 * time.Second)

	// Place three sells at the same price. Order of arrival: s1, s2, s3.
	s1 := newLimitOrder("s1", "u1", Sell, "50000", "1")
	s1.Timestamp = t0
	s2 := newLimitOrder("s2", "u2", Sell, "50000", "1")
	s2.Timestamp = t1
	s3 := newLimitOrder("s3", "u3", Sell, "50000", "1")
	s3.Timestamp = t2

	ob.PlaceOrder(s1)
	ob.PlaceOrder(s2)
	ob.PlaceOrder(s3)

	// Buy 2.5 - should match s1 (full), s2 (full), s3 (partial) in FIFO order.
	buy := newLimitOrder("b1", "buyer", Buy, "50000", "2.5")
	fills, _ := ob.PlaceOrder(buy)

	if len(fills) != 3 {
		t.Fatalf("expected 3 fills, got %d", len(fills))
	}

	// Verify FIFO order.
	if fills[0].MakerOrderID != "s1" {
		t.Errorf("first fill should be s1, got %s", fills[0].MakerOrderID)
	}
	assertDecimalEq(t, "fill[0] qty", common.D("1"), fills[0].Quantity)

	if fills[1].MakerOrderID != "s2" {
		t.Errorf("second fill should be s2, got %s", fills[1].MakerOrderID)
	}
	assertDecimalEq(t, "fill[1] qty", common.D("1"), fills[1].Quantity)

	if fills[2].MakerOrderID != "s3" {
		t.Errorf("third fill should be s3, got %s", fills[2].MakerOrderID)
	}
	assertDecimalEq(t, "fill[2] qty", common.D("0.5"), fills[2].Quantity)

	// s3 should have 0.5 remaining.
	if ob.orders["s3"].RemainingQty.String() != "0.5" {
		t.Errorf("s3 remaining should be 0.5, got %s", ob.orders["s3"].RemainingQty)
	}
}

func TestMarketOrder(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Place resting limit sells.
	ob.PlaceOrder(newLimitOrder("s1", "m1", Sell, "50000", "1"))
	ob.PlaceOrder(newLimitOrder("s2", "m2", Sell, "50100", "2"))

	// Market buy for 2.5.
	fills, updates := ob.PlaceOrder(newMarketOrder("mb1", "taker", Buy, "2.5"))

	if len(fills) != 2 {
		t.Fatalf("expected 2 fills, got %d", len(fills))
	}

	// First fill at best ask (50000), second at next level (50100).
	assertDecimalEq(t, "fill[0] price", common.D("50000"), fills[0].Price)
	assertDecimalEq(t, "fill[0] qty", common.D("1"), fills[0].Quantity)
	assertDecimalEq(t, "fill[1] price", common.D("50100"), fills[1].Price)
	assertDecimalEq(t, "fill[1] qty", common.D("1.5"), fills[1].Quantity)

	// Verify taker is fully filled.
	var takerFilled bool
	for _, u := range updates {
		if u.OrderID == "mb1" && u.Status == OrderFilled {
			takerFilled = true
		}
	}
	if !takerFilled {
		t.Error("market order should be fully filled")
	}
}

func TestMarketOrderNoLiquidity(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Market buy on empty book.
	fills, updates := ob.PlaceOrder(newMarketOrder("mb1", "taker", Buy, "1"))

	if len(fills) != 0 {
		t.Fatalf("expected 0 fills, got %d", len(fills))
	}

	// Should get a rejection.
	if len(updates) != 1 {
		t.Fatalf("expected 1 update, got %d", len(updates))
	}
	assertStatus(t, "market order", OrderRejected, updates[0].Status)
	assertDecimalEq(t, "remaining", common.D("1"), updates[0].RemainingQty)
}

func TestIOCOrder(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Place a small resting sell.
	ob.PlaceOrder(newLimitOrder("s1", "maker", Sell, "50000", "1"))

	// IOC buy for 3 - should fill 1, cancel 2.
	fills, updates := ob.PlaceOrder(newIOCOrder("ioc1", "taker", Buy, "50000", "3"))

	if len(fills) != 1 {
		t.Fatalf("expected 1 fill, got %d", len(fills))
	}
	assertDecimalEq(t, "fill qty", common.D("1"), fills[0].Quantity)

	// Check for the cancel update on the IOC remainder.
	var cancelFound bool
	for _, u := range updates {
		if u.OrderID == "ioc1" && u.Status == OrderCanceled {
			cancelFound = true
			assertDecimalEq(t, "canceled remaining", common.D("2"), u.RemainingQty)
			assertDecimalEq(t, "canceled filled", common.D("1"), u.FilledQty)
		}
	}
	if !cancelFound {
		t.Error("IOC remainder should be canceled")
	}

	// Nothing should rest on the book from the IOC.
	if _, ok := ob.orders["ioc1"]; ok {
		t.Error("IOC order should not rest on book")
	}
}

func TestFOKOrder(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Place insufficient liquidity.
	ob.PlaceOrder(newLimitOrder("s1", "maker", Sell, "50000", "1"))

	// FOK buy for 5 - not enough liquidity, should be rejected.
	fills, updates := ob.PlaceOrder(newFOKOrder("fok1", "taker", Buy, "50000", "5"))

	if len(fills) != 0 {
		t.Fatalf("expected 0 fills, got %d", len(fills))
	}
	if len(updates) != 1 {
		t.Fatalf("expected 1 update, got %d", len(updates))
	}
	assertStatus(t, "FOK rejected", OrderRejected, updates[0].Status)
	assertDecimalEq(t, "remaining", common.D("5"), updates[0].RemainingQty)

	// The resting sell should be untouched.
	if ob.orders["s1"].RemainingQty.String() != "1" {
		t.Errorf("resting order should be untouched, got %s", ob.orders["s1"].RemainingQty)
	}
}

func TestFOKOrderSuccess(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Place enough liquidity.
	ob.PlaceOrder(newLimitOrder("s1", "maker1", Sell, "50000", "3"))
	ob.PlaceOrder(newLimitOrder("s2", "maker2", Sell, "50000", "2"))

	// FOK buy for 5 - exactly enough.
	fills, updates := ob.PlaceOrder(newFOKOrder("fok1", "taker", Buy, "50000", "5"))

	if len(fills) != 2 {
		t.Fatalf("expected 2 fills, got %d", len(fills))
	}

	totalFilled := common.Zero
	for _, f := range fills {
		totalFilled = totalFilled.Add(f.Quantity)
	}
	assertDecimalEq(t, "total filled", common.D("5"), totalFilled)

	// Taker should be fully filled.
	var takerFilled bool
	for _, u := range updates {
		if u.OrderID == "fok1" && u.Status == OrderFilled {
			takerFilled = true
		}
	}
	if !takerFilled {
		t.Error("FOK should be fully filled")
	}
}

func TestPostOnlyOrder(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Place a resting sell at 50000.
	ob.PlaceOrder(newLimitOrder("s1", "maker", Sell, "50000", "1"))

	// PostOnly buy at 50000 would cross - should be rejected.
	fills, updates := ob.PlaceOrder(newPostOnlyOrder("po1", "taker", Buy, "50000", "1"))

	if len(fills) != 0 {
		t.Fatalf("expected 0 fills, got %d", len(fills))
	}
	if len(updates) != 1 {
		t.Fatalf("expected 1 update, got %d", len(updates))
	}
	assertStatus(t, "post-only rejected", OrderRejected, updates[0].Status)

	// PostOnly buy above ask should also be rejected.
	fills2, updates2 := ob.PlaceOrder(newPostOnlyOrder("po2", "taker", Buy, "51000", "1"))
	if len(fills2) != 0 {
		t.Fatalf("expected 0 fills, got %d", len(fills2))
	}
	assertStatus(t, "post-only above ask", OrderRejected, updates2[0].Status)
}

func TestPostOnlyOrderRests(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Place a resting sell at 50000.
	ob.PlaceOrder(newLimitOrder("s1", "maker", Sell, "50000", "1"))

	// PostOnly buy at 49000 does not cross - should rest.
	fills, updates := ob.PlaceOrder(newPostOnlyOrder("po1", "taker", Buy, "49000", "2"))

	if len(fills) != 0 {
		t.Fatalf("expected 0 fills, got %d", len(fills))
	}
	if len(updates) != 1 {
		t.Fatalf("expected 1 update, got %d", len(updates))
	}
	assertStatus(t, "post-only rests", OrderNew, updates[0].Status)
	assertDecimalEq(t, "best bid", common.D("49000"), ob.BestBid())

	if _, ok := ob.orders["po1"]; !ok {
		t.Error("post-only order should be on the book")
	}
}

func TestCancelOrder(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	ob.PlaceOrder(newLimitOrder("o1", "user1", Buy, "50000", "5"))
	ob.PlaceOrder(newLimitOrder("o2", "user1", Buy, "49000", "3"))

	update := ob.CancelOrder("o1")
	if update == nil {
		t.Fatal("cancel should return an update")
	}
	assertStatus(t, "cancel status", OrderCanceled, update.Status)
	assertDecimalEq(t, "remaining", common.D("5"), update.RemainingQty)

	// Order should be gone from the map and the book.
	if _, ok := ob.orders["o1"]; ok {
		t.Error("canceled order should be removed from map")
	}

	// Best bid should now be o2.
	assertDecimalEq(t, "best bid after cancel", common.D("49000"), ob.BestBid())

	// Canceling a non-existent order should return nil.
	if ob.CancelOrder("nonexistent") != nil {
		t.Error("canceling non-existent order should return nil")
	}
}

func TestCancelAllForUser(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	ob.PlaceOrder(newLimitOrder("u1-1", "user1", Buy, "50000", "1"))
	ob.PlaceOrder(newLimitOrder("u1-2", "user1", Sell, "51000", "2"))
	ob.PlaceOrder(newLimitOrder("u2-1", "user2", Buy, "49500", "3"))

	updates := ob.CancelAllForUser("user1")

	if len(updates) != 2 {
		t.Fatalf("expected 2 cancels, got %d", len(updates))
	}
	for _, u := range updates {
		assertStatus(t, "cancel all status", OrderCanceled, u.Status)
	}

	// user2's order should still be on the book.
	if _, ok := ob.orders["u2-1"]; !ok {
		t.Error("user2 order should still be on book")
	}

	// user1's orders should be gone.
	if _, ok := ob.orders["u1-1"]; ok {
		t.Error("user1 order u1-1 should be gone")
	}
	if _, ok := ob.orders["u1-2"]; ok {
		t.Error("user1 order u1-2 should be gone")
	}
}

func TestMultipleFills(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Place sells at multiple price levels.
	ob.PlaceOrder(newLimitOrder("s1", "m1", Sell, "50000", "1"))
	ob.PlaceOrder(newLimitOrder("s2", "m2", Sell, "50100", "1"))
	ob.PlaceOrder(newLimitOrder("s3", "m3", Sell, "50200", "1"))
	ob.PlaceOrder(newLimitOrder("s4", "m4", Sell, "50300", "1"))

	// Buy walks through multiple levels.
	fills, updates := ob.PlaceOrder(newLimitOrder("b1", "taker", Buy, "50250", "2.5"))

	if len(fills) != 3 {
		t.Fatalf("expected 3 fills, got %d", len(fills))
	}

	// Verify price levels are consumed in order.
	assertDecimalEq(t, "fill[0] price", common.D("50000"), fills[0].Price)
	assertDecimalEq(t, "fill[0] qty", common.D("1"), fills[0].Quantity)

	assertDecimalEq(t, "fill[1] price", common.D("50100"), fills[1].Price)
	assertDecimalEq(t, "fill[1] qty", common.D("1"), fills[1].Quantity)

	assertDecimalEq(t, "fill[2] price", common.D("50200"), fills[2].Price)
	assertDecimalEq(t, "fill[2] qty", common.D("0.5"), fills[2].Quantity)

	// s4 at 50300 should not be touched (price above limit).
	if _, ok := ob.orders["s4"]; !ok {
		t.Error("s4 should still be on book")
	}

	// Taker had remaining qty (partial fill at limit), check it rested.
	var takerUpdate *OrderUpdate
	for i := range updates {
		if updates[i].OrderID == "b1" {
			// Find the last update for b1 which should be the resting update.
			takerUpdate = &updates[i]
		}
	}
	if takerUpdate == nil {
		t.Fatal("missing taker update")
	}

	// The buy for 2.5 filled exactly 2.5 (1+1+0.5), nothing remains.
	// Actually the buy price is 50250 and s3 is at 50200, so 50200 <= 50250.
	// So it fills s1(1) + s2(1) + s3(0.5) = 2.5 and is fully filled.
	assertStatus(t, "taker status", OrderFilled, takerUpdate.Status)
}

func TestDepth(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Build a book.
	ob.PlaceOrder(newLimitOrder("b1", "u1", Buy, "50000", "1"))
	ob.PlaceOrder(newLimitOrder("b2", "u2", Buy, "49900", "2"))
	ob.PlaceOrder(newLimitOrder("b3", "u3", Buy, "49800", "3"))
	ob.PlaceOrder(newLimitOrder("b4", "u4", Buy, "50000", "0.5")) // same level as b1

	ob.PlaceOrder(newLimitOrder("s1", "u5", Sell, "50100", "1"))
	ob.PlaceOrder(newLimitOrder("s2", "u6", Sell, "50200", "2"))

	bids, asks := ob.Depth(2)

	if len(bids) != 2 {
		t.Fatalf("expected 2 bid levels, got %d", len(bids))
	}
	if len(asks) != 2 {
		t.Fatalf("expected 2 ask levels, got %d", len(asks))
	}

	// Bids: highest first.
	assertDecimalEq(t, "bid[0] price", common.D("50000"), bids[0].Price)
	assertDecimalEq(t, "bid[0] total qty", common.D("1.5"), bids[0].totalQuantity())
	if len(bids[0].Orders) != 2 {
		t.Errorf("expected 2 orders at bid[0], got %d", len(bids[0].Orders))
	}

	assertDecimalEq(t, "bid[1] price", common.D("49900"), bids[1].Price)
	assertDecimalEq(t, "bid[1] total qty", common.D("2"), bids[1].totalQuantity())

	// Asks: lowest first.
	assertDecimalEq(t, "ask[0] price", common.D("50100"), asks[0].Price)
	assertDecimalEq(t, "ask[0] total qty", common.D("1"), asks[0].totalQuantity())

	assertDecimalEq(t, "ask[1] price", common.D("50200"), asks[1].Price)
	assertDecimalEq(t, "ask[1] total qty", common.D("2"), asks[1].totalQuantity())

	// Requesting more levels than available should not panic.
	bids2, asks2 := ob.Depth(100)
	if len(bids2) != 3 {
		t.Errorf("expected 3 bid levels, got %d", len(bids2))
	}
	if len(asks2) != 2 {
		t.Errorf("expected 2 ask levels, got %d", len(asks2))
	}
}

// --------------------------------------------------------------------------
// Additional edge-case tests
// --------------------------------------------------------------------------

func TestSellSidePriceTimePriority(t *testing.T) {
	// Ensure asks are sorted ascending and FIFO within a level.
	ob := NewOrderBook("BTC-USD")

	ob.PlaceOrder(newLimitOrder("s3", "u3", Sell, "50200", "1"))
	ob.PlaceOrder(newLimitOrder("s1", "u1", Sell, "50000", "1"))
	ob.PlaceOrder(newLimitOrder("s2", "u2", Sell, "50100", "1"))

	bids, asks := ob.Depth(10)
	_ = bids

	if len(asks) != 3 {
		t.Fatalf("expected 3 ask levels, got %d", len(asks))
	}

	// Asks should be ascending.
	assertDecimalEq(t, "ask[0]", common.D("50000"), asks[0].Price)
	assertDecimalEq(t, "ask[1]", common.D("50100"), asks[1].Price)
	assertDecimalEq(t, "ask[2]", common.D("50200"), asks[2].Price)
}

func TestBidSideSorting(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	ob.PlaceOrder(newLimitOrder("b1", "u1", Buy, "49800", "1"))
	ob.PlaceOrder(newLimitOrder("b2", "u2", Buy, "50000", "1"))
	ob.PlaceOrder(newLimitOrder("b3", "u3", Buy, "49900", "1"))

	bids, _ := ob.Depth(10)

	if len(bids) != 3 {
		t.Fatalf("expected 3 bid levels, got %d", len(bids))
	}

	// Bids should be descending.
	assertDecimalEq(t, "bid[0]", common.D("50000"), bids[0].Price)
	assertDecimalEq(t, "bid[1]", common.D("49900"), bids[1].Price)
	assertDecimalEq(t, "bid[2]", common.D("49800"), bids[2].Price)
}

func TestMarketOrderPartialFillRejection(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Only 2 available, but market order wants 5.
	ob.PlaceOrder(newLimitOrder("s1", "m1", Sell, "50000", "2"))

	fills, updates := ob.PlaceOrder(newMarketOrder("mb1", "taker", Buy, "5"))

	if len(fills) != 1 {
		t.Fatalf("expected 1 fill, got %d", len(fills))
	}
	assertDecimalEq(t, "fill qty", common.D("2"), fills[0].Quantity)

	// Should have a partial fill update and a rejection for the remainder.
	var partialFound, rejectedFound bool
	for _, u := range updates {
		if u.OrderID == "mb1" {
			if u.Status == OrderPartiallyFilled {
				partialFound = true
			}
			if u.Status == OrderRejected {
				rejectedFound = true
				assertDecimalEq(t, "rejected remaining", common.D("3"), u.RemainingQty)
			}
		}
	}
	if !partialFound {
		t.Error("expected partial fill update for market order")
	}
	if !rejectedFound {
		t.Error("expected rejection for unfilled market order remainder")
	}
}

func TestSequenceMonotonic(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	o1 := newLimitOrder("o1", "u1", Buy, "50000", "1")
	ob.PlaceOrder(o1)

	o2 := newLimitOrder("o2", "u2", Sell, "50000", "1")
	fills, _ := ob.PlaceOrder(o2)

	if o1.Sequence >= o2.Sequence {
		t.Errorf("o1.Sequence (%d) should be < o2.Sequence (%d)", o1.Sequence, o2.Sequence)
	}

	if len(fills) > 0 {
		if fills[0].Sequence <= o2.Sequence {
			t.Errorf("fill sequence (%d) should be > o2.Sequence (%d)", fills[0].Sequence, o2.Sequence)
		}
	}
}

func TestCancelPartiallyFilledOrder(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Place a large buy.
	ob.PlaceOrder(newLimitOrder("b1", "maker", Buy, "50000", "10"))

	// Partially fill it.
	ob.PlaceOrder(newLimitOrder("s1", "taker", Sell, "50000", "3"))

	// Now cancel the remainder.
	update := ob.CancelOrder("b1")
	if update == nil {
		t.Fatal("cancel should return an update")
	}
	assertStatus(t, "cancel status", OrderCanceled, update.Status)
	assertDecimalEq(t, "filled qty", common.D("3"), update.FilledQty)
	assertDecimalEq(t, "remaining qty", common.D("7"), update.RemainingQty)
}

func TestTradeAtMakerPrice(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Maker sell at 50000.
	ob.PlaceOrder(newLimitOrder("s1", "maker", Sell, "50000", "1"))

	// Taker buy at 50500 (higher) - should trade at maker's price.
	fills, _ := ob.PlaceOrder(newLimitOrder("b1", "taker", Buy, "50500", "1"))

	if len(fills) != 1 {
		t.Fatalf("expected 1 fill, got %d", len(fills))
	}
	assertDecimalEq(t, "trade price", common.D("50000"), fills[0].Price)
}

func TestFOKAcrossMultipleLevels(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	// Spread liquidity across levels.
	ob.PlaceOrder(newLimitOrder("s1", "m1", Sell, "50000", "1"))
	ob.PlaceOrder(newLimitOrder("s2", "m2", Sell, "50100", "1"))
	ob.PlaceOrder(newLimitOrder("s3", "m3", Sell, "50200", "1"))

	// FOK buy for 2.5 at 50200 - enough liquidity across 3 levels.
	fills, _ := ob.PlaceOrder(newFOKOrder("fok1", "taker", Buy, "50200", "2.5"))

	if len(fills) != 3 {
		t.Fatalf("expected 3 fills, got %d", len(fills))
	}

	totalFilled := common.Zero
	for _, f := range fills {
		totalFilled = totalFilled.Add(f.Quantity)
	}
	assertDecimalEq(t, "total filled", common.D("2.5"), totalFilled)
}

func TestEmptyBookDepth(t *testing.T) {
	ob := NewOrderBook("BTC-USD")

	bids, asks := ob.Depth(5)
	if len(bids) != 0 {
		t.Errorf("expected 0 bid levels, got %d", len(bids))
	}
	if len(asks) != 0 {
		t.Errorf("expected 0 ask levels, got %d", len(asks))
	}
}

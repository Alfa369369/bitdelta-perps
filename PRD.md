# BitDelta Perpetual Futures — Product Requirements Document

## 1. Overview

BitDelta Perpetual Futures is a USDT/USDC-margined perpetual futures trading platform with an internal orderbook matching engine, institutional-grade risk management, multi-venue liquidity aggregation, and A-book/B-book internalization controls.

The system supports:
- **Linear perpetual futures** settled in USDT or USDC
- **Cross-margin and isolated-margin** modes per position
- **Hedge mode** (simultaneous long/short) and **one-way netting** mode
- **Real-time mark price** derived from multi-venue index with dampening
- **Funding rate mechanism** every 8 hours (configurable)
- **Automatic liquidation** with insurance fund and ADL (Auto-Deleveraging)
- **A-book/B-book routing** with configurable internalization ratios

## 2. User Roles

| Role | Description |
|------|-------------|
| **Trader** | Places orders, manages positions, deposits/withdraws margin |
| **Market Maker** | Special fee tier, higher rate limits, direct API |
| **Admin** | Kill switch, symbol management, A/B book controls |
| **Risk Operator** | Monitor margin utilization, liquidation queue, insurance fund |
| **Liquidity Operator** | Configure venue bridges, hedge parameters |

## 3. Trading Instruments

### 3.1 Perpetual Futures Contract Specification

| Field | Value |
|-------|-------|
| Type | Linear Perpetual |
| Quote/Settlement | USDT or USDC |
| Tick Size | Configurable per symbol (e.g., 0.01 for BTCUSDT) |
| Lot Size | Configurable per symbol (e.g., 0.001 BTC) |
| Max Leverage | 1x–125x (configurable per symbol, per tier) |
| Funding Interval | 8 hours (00:00, 08:00, 16:00 UTC) |
| Settlement | Continuous (no expiry) |

### 3.2 Leverage Tiers

Position size brackets determine maximum leverage (Binance-style tiered margin):

| Tier | Max Position (USDT) | Max Leverage | Maintenance Margin Rate |
|------|---------------------|--------------|------------------------|
| 1 | 50,000 | 125x | 0.4% |
| 2 | 250,000 | 100x | 0.5% |
| 3 | 1,000,000 | 50x | 1.0% |
| 4 | 5,000,000 | 20x | 2.5% |
| 5 | 25,000,000 | 10x | 5.0% |
| 6 | 100,000,000 | 5x | 10.0% |

## 4. User Flows

### 4.1 Deposit & Margin Allocation

1. User deposits USDT/USDC to their futures wallet (ledger credit).
2. System creates `LedgerEntry` (debit: exchange_pool, credit: user_futures_wallet).
3. In **cross-margin** mode, entire wallet balance is available margin.
4. In **isolated-margin** mode, user allocates specific margin to a position.

### 4.2 Place Order

1. User submits order via REST/WebSocket (symbol, side, type, quantity, price, leverage).
2. API gateway validates parameters, authenticates, rate-limits.
3. **Risk engine pre-check**: sufficient available margin for initial margin requirement.
4. Order forwarded to matching engine for the symbol's orderbook.
5. Matching engine executes price-time priority matching.
6. Fills emitted → position engine updates positions → ledger posts margin locks and PnL.

### 4.3 Order Types

| Type | Behavior |
|------|----------|
| **Limit** | Rests on book at specified price |
| **Market** | Executes immediately at best available; rejects unfilled remainder |
| **Stop-Limit** | Activates limit order when trigger price hit |
| **Stop-Market** | Activates market order when trigger price hit |
| **Trailing Stop** | Stop price trails by callback rate/amount |
| **Post-Only** | Rejected if would immediately match (maker only) |
| **IOC** | Immediate-or-Cancel; unfilled portion cancelled |
| **FOK** | Fill-or-Kill; entire order or nothing |
| **Reduce-Only** | Can only reduce existing position size |

### 4.4 Position Management

- **One-Way Mode**: Net position per symbol. Buy reduces short, sell reduces long.
- **Hedge Mode**: Separate long and short positions per symbol. Each independently margined.
- Position PnL computed against mark price (unrealized) or fill price (realized).
- Users can adjust leverage, add/remove isolated margin, switch margin modes (when no open positions).

### 4.5 Liquidation Flow

1. Risk engine continuously monitors: `margin_ratio = maintenance_margin / (wallet_balance + unrealized_pnl)`.
2. When `margin_ratio >= 100%` (equity ≤ maintenance margin):
   a. **Cross-margin**: Cancel all open orders for that symbol first.
   b. Emit liquidation order to matching engine at bankruptcy price.
   c. If fills at better price, surplus goes to insurance fund.
   d. If insurance fund insufficient, trigger **ADL** (Auto-Deleveraging) against profitable counterparties.
3. Liquidation fee (configurable, e.g., 0.5%) charged.

### 4.6 Funding Rate

1. Computed every 8 hours based on premium index (deviation of mark from index).
2. `funding_rate = clamp(premium_index + clamp(interest_rate - premium_index, -0.05%, 0.05%), -0.75%, 0.75%)`
3. Interest rate default: 0.01% per interval (0.03% daily).
4. At funding timestamp, funding payments exchanged between long and short holders:
   - `funding_payment = position_size * mark_price * funding_rate`
   - Positive rate: longs pay shorts. Negative rate: shorts pay longs.
5. All payments posted as ledger entries.

## 5. Risk Model

### 5.1 Margin Calculations

**Initial Margin (IM)**:
```
IM = abs(quantity * mark_price) / leverage
```

**Maintenance Margin (MM)**:
```
MM = abs(quantity * mark_price) * maintenance_margin_rate - maintenance_amount
```
Where `maintenance_amount` is the cumulative discount from lower tiers.

**Unrealized PnL**:
```
Long:  unrealized_pnl = quantity * (mark_price - entry_price)
Short: unrealized_pnl = quantity * (entry_price - mark_price)
```

**Available Balance (Cross)**:
```
available = wallet_balance - sum(initial_margins) + sum(unrealized_pnls) - sum(frozen_for_orders)
```

### 5.2 Liquidation Price

**Isolated Long**:
```
liq_price = entry_price * (1 - 1/leverage + maintenance_margin_rate)
         = entry_price - (isolated_margin - maintenance_margin) / quantity
```

**Isolated Short**:
```
liq_price = entry_price * (1 + 1/leverage - maintenance_margin_rate)
         = entry_price + (isolated_margin - maintenance_margin) / quantity
```

**Cross-margin**: Liquidation price dynamically changes as wallet balance changes.

### 5.3 Mark Price

```
mark_price = median(venue_1_mid, venue_2_mid, venue_3_mid, ...) * (1 + funding_basis)
```

With EMA dampening over 5-minute window to prevent manipulation spikes. Bounded to ±1% of index within any 1-second window.

### 5.4 Index Price

Weighted median of spot prices from 3+ venues (Binance, Bybit, OKX, etc.), with outlier rejection (prices deviating >2% from median are excluded).

### 5.5 Insurance Fund

- Receives surplus from liquidations that fill better than bankruptcy price.
- Receives liquidation fees.
- Used to cover socialized losses when liquidation fills worse than bankruptcy.
- Tracked as a system account in the ledger.

### 5.6 Auto-Deleveraging (ADL)

When insurance fund is depleted:
1. Rank profitable positions by `unrealized_pnl * leverage` (most profitable, highest leverage first).
2. Force-close top-ranked positions at bankruptcy price.
3. ADL indicator shown to users in 5 quantile buckets.

## 6. A-Book / B-Book Model

### 6.1 Internalization

- **B-Book (internalized)**: Matched internally against other users' orders. Platform takes counterparty risk.
- **A-Book (hedged)**: Excess risk hedged on external venues via the liquidity bridge.

### 6.2 Routing Logic

```
if unhedged_notional > max_unhedged_notional:
    route = A_BOOK  # hedge on external venue
elif internalization_ratio < target_ratio:
    route = B_BOOK  # internalize
else:
    route = A_BOOK
```

### 6.3 Admin Controls

| Control | Description | Default |
|---------|-------------|---------|
| `internalization_ratio` | Target % of flow to internalize | 70% |
| `max_unhedged_notional` | Max unhedged exposure per symbol | $1M |
| `hedge_delay_ms` | Delay before hedging to allow natural offset | 500ms |
| `kill_switch` | Halt all matching per symbol or globally | OFF |
| `max_order_size` | Per-symbol max order notional | $500K |
| `max_position_size` | Per-user-per-symbol max position | Tier-based |

## 7. Ledger Requirements

### 7.1 Double-Entry Invariants

Every balance change produces a debit and credit entry of equal magnitude. The sum of all debits equals the sum of all credits at all times.

### 7.2 Account Types

| Account | Type | Description |
|---------|------|-------------|
| `user:{id}:futures:{currency}` | Liability | User futures wallet |
| `user:{id}:margin:{symbol}` | Liability | Isolated margin for position |
| `exchange:fee_revenue` | Revenue | Trading fee income |
| `exchange:insurance_fund:{currency}` | Asset | Insurance fund pool |
| `exchange:liquidation_fee` | Revenue | Liquidation fee income |
| `exchange:funding_pool` | Transit | Funding payment clearing |
| `exchange:hedge:{venue}:{currency}` | Asset | Hedged balance on external venue |

### 7.3 Entry Types

- `DEPOSIT`, `WITHDRAWAL`
- `MARGIN_LOCK`, `MARGIN_RELEASE`
- `REALIZED_PNL`
- `TRADING_FEE`
- `FUNDING_PAYMENT`
- `LIQUIDATION`, `LIQUIDATION_FEE`
- `INSURANCE_FUND_CONTRIBUTION`, `INSURANCE_FUND_DEDUCTION`
- `ADL_SETTLEMENT`
- `HEDGE_TRANSFER`

## 8. Non-Functional Requirements

| Requirement | Target |
|-------------|--------|
| Order-to-ack latency (p99) | < 5ms |
| Matching throughput | > 100K orders/sec per symbol |
| WebSocket update latency | < 10ms |
| Mark price update frequency | 100ms |
| System availability | 99.95% |
| Data consistency | Strong (ledger), eventual (market data) |
| Audit trail | Full, immutable, replayable event log |

## 9. Compliance & Risk Controls

- All trades logged with timestamps, user IDs, IP addresses.
- Rate limiting: per-user, per-IP, configurable per endpoint.
- Position limits enforced at order submission time.
- Abnormal trading detection (wash trading, spoofing) via offline analytics.
- Kill switch accessible within 1 second.

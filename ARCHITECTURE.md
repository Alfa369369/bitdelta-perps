# BitDelta Perpetual Futures — Architecture Document

## 1. System Overview

```
                    ┌─────────────────────────────────────────────┐
                    │              External Venues                │
                    │    (Binance, Bybit, OKX, KuCoin)           │
                    └─────────┬──────────────┬────────────────────┘
                              │ WS/REST      │ WS/REST
                    ┌─────────▼──────┐ ┌─────▼──────────┐
                    │  Price Engine  │ │    Bridge       │
                    │  (index/mark)  │ │  (hedge exec)   │
                    └───────┬────────┘ └────┬───────────┘
                            │ Kafka          │ Kafka
            ┌───────────────┼────────────────┼────────────────┐
            │               │   Kafka Bus    │                │
            │  ┌────────────┴────────────────┴─────────────┐  │
            │  │  Topics: orders, fills, positions, prices, │  │
            │  │  ledger, liquidations, funding, admin      │  │
            │  └────┬───────┬───────┬────────┬─────┬───────┘  │
            │       │       │       │        │     │           │
   ┌────────▼──┐ ┌──▼────┐ ┌▼──────▼┐ ┌─────▼┐ ┌─▼────────┐ │
   │  Matching │ │ Risk  │ │Funding │ │Ledger│ │ MarketData│ │
   │  Engine   │ │Engine │ │Engine  │ │      │ │ WS        │ │
   │ (per-sym) │ │       │ │        │ │      │ │           │ │
   └───────────┘ └───────┘ └────────┘ └──┬───┘ └───────────┘ │
                                         │                    │
                                    ┌────▼─────┐              │
                                    │ Postgres │              │
                                    │ (ledger) │              │
                                    └──────────┘              │
            │                                                 │
            │  ┌────────────────┐    ┌──────────────────┐     │
            │  │  API Gateway   │◄───│   Traders/Users  │     │
            │  │  (REST + Auth) │    │   (Web/Mobile)   │     │
            │  └────────────────┘    └──────────────────┘     │
            └─────────────────────────────────────────────────┘
```

## 2. Services

### 2.1 Matching Engine (`/services/matching-engine`)

**Language**: Go
**Responsibilities**:
- One goroutine per symbol — deterministic, single-threaded matching
- Price-time priority orderbook (limit order book)
- Processes: new orders, cancels, liquidation orders
- Emits: fills, order status updates, book snapshots

**State**: In-memory orderbook per symbol. Rebuilt from Kafka on restart (event sourcing).

**Key Design**:
- Orders arrive via Kafka partition (keyed by symbol → one partition per symbol)
- No shared state between symbol processors
- Sequence numbers for determinism and replay

```
Input Topics:  orders.{symbol}
Output Topics: fills.{symbol}, order-updates.{symbol}, book-snapshots.{symbol}
```

### 2.2 Risk Engine (`/services/risk-engine`)

**Language**: Go
**Responsibilities**:
- Pre-trade margin validation (sync path via gRPC for low latency)
- Continuous position monitoring (consumes fills, price updates)
- Computes: margin ratio, liquidation price, available balance
- Emits: liquidation orders, margin calls, risk alerts

**State**: In-memory position/margin state per user. Checkpointed to Redis.

```
Input Topics:  fills.*, price-updates, positions.*
Output Topics: liquidations.{symbol}, risk-alerts, margin-updates.{user}
gRPC:          PreTradeCheck(order) → Approved/Rejected
```

### 2.3 Price Engine (`/services/price-engine`)

**Language**: Go
**Responsibilities**:
- Connects to external venues via WebSocket (Binance, Bybit, OKX)
- Computes index price: weighted median of spot prices with outlier rejection
- Computes mark price: index + EMA of funding basis, with dampening
- Publishes at 100ms intervals

**State**: In-memory price buffers per symbol per venue.

```
Output Topics: price-updates (index_price, mark_price, per symbol, 100ms)
```

### 2.4 Funding Engine (`/services/funding-engine`)

**Language**: Go
**Responsibilities**:
- Computes premium index every minute from mark/index deviation
- Calculates funding rate every 8 hours
- At funding time, computes per-position funding payments
- Emits funding entries to ledger

**State**: Premium index history (in-memory, 8-hour rolling window).

```
Input Topics:  price-updates, positions.*
Output Topics: funding-payments, funding-rates
```

### 2.5 Ledger (`/services/ledger`)

**Language**: Go
**Datastore**: PostgreSQL (ACID transactions)
**Responsibilities**:
- Double-entry bookkeeping for all balance changes
- Consumes events (fills, funding, liquidations, deposits, withdrawals)
- Posts debit+credit entries atomically
- Provides balance queries (available, locked, total)
- Audit log with full traceability

**Schema** (core tables):
```sql
accounts (id, account_type, currency, user_id, symbol, balance, created_at)
ledger_entries (id, tx_id, account_id, entry_type, amount, balance_after, sequence, created_at)
transactions (id, tx_type, reference_id, metadata, created_at)
```

**Invariant**: `SUM(debits) = SUM(credits)` enforced per transaction and globally.

```
Input Topics:  fills.*, funding-payments, liquidations.*, deposits, withdrawals
Output Topics: balance-updates.{user}
gRPC:          GetBalance(user, currency) → Balance
```

### 2.6 Bridge (`/services/bridge`)

**Language**: Go
**Responsibilities**:
- Multi-venue connectivity: Binance, Bybit, KuCoin (adapters)
- Market data ingestion (feeds to price engine)
- Hedge execution: places orders on external venues to offset internal risk
- A-book/B-book routing decisions
- Tracks external positions and balances

**Adapters**: Pluggable per venue — implements `VenueAdapter` interface.

```
Input Topics:  hedge-requests, admin-config
Output Topics: hedge-fills, venue-market-data, venue-status
```

### 2.7 API Gateway (`/services/api-gateway`)

**Language**: TypeScript (Node.js)
**Responsibilities**:
- REST API for order management, account queries, position queries
- Authentication (JWT/API keys) and authorization
- Rate limiting (per-user, per-IP, per-endpoint)
- Request validation and sanitization
- Routes orders to matching engine via Kafka
- Queries risk engine and ledger via gRPC

```
Endpoints:
  POST   /api/v1/order          → Place order
  DELETE /api/v1/order/:id      → Cancel order
  GET    /api/v1/positions      → List positions
  GET    /api/v1/account        → Account balance
  POST   /api/v1/leverage       → Set leverage
  POST   /api/v1/margin-type    → Switch cross/isolated
  GET    /api/v1/funding-rate   → Current funding rates
  POST   /admin/kill-switch     → Toggle kill switch
  POST   /admin/symbol-config   → Update symbol parameters
  POST   /admin/ab-book         → Update A/B book controls
```

### 2.8 Market Data WebSocket (`/services/marketdata-ws`)

**Language**: TypeScript (Node.js)
**Responsibilities**:
- WebSocket server for real-time market data
- Channels: orderbook (L2 depth), trades, ticker, klines, mark price, funding
- Per-user channels: order updates, position updates, balance updates
- Consumes Kafka topics and fans out to connected clients

```
Input Topics:  book-snapshots.*, fills.*, price-updates, funding-rates,
               order-updates.*, balance-updates.*
WS Channels:
  Public:  {symbol}@depth, {symbol}@trade, {symbol}@ticker, {symbol}@markPrice
  Private: order, position, balance
```

## 3. Kafka Topics

| Topic Pattern | Key | Partitioning | Consumers |
|---------------|-----|-------------|-----------|
| `orders.{symbol}` | order_id | 1 partition per symbol | Matching Engine |
| `fills.{symbol}` | trade_id | By symbol | Risk, Ledger, MarketData, Bridge |
| `order-updates.{symbol}` | order_id | By symbol | API Gateway, MarketData |
| `book-snapshots.{symbol}` | — | By symbol | MarketData |
| `price-updates` | symbol | By symbol | Risk, Funding, MarketData |
| `positions.{user}` | user_id | By user | Risk, Funding |
| `liquidations.{symbol}` | — | By symbol | Matching Engine, Ledger |
| `funding-payments` | user_id | By user | Ledger |
| `funding-rates` | symbol | By symbol | MarketData |
| `balance-updates.{user}` | user_id | By user | MarketData |
| `hedge-requests` | symbol | By symbol | Bridge |
| `hedge-fills` | — | By symbol | Ledger, Risk |
| `admin-config` | — | Single | All services |
| `deposits` | user_id | By user | Ledger |
| `withdrawals` | user_id | By user | Ledger |

## 4. Data Stores

| Store | Technology | Purpose | Data |
|-------|-----------|---------|------|
| Ledger DB | PostgreSQL 15 | Double-entry ledger, ACID | Accounts, entries, transactions |
| Config DB | PostgreSQL 15 | Symbol config, user settings | Symbols, leverage tiers, user prefs |
| Cache | Redis 7 | Session, rate limits, risk snapshots | Balances, positions, rate counters |
| Event Log | Kafka (Redpanda) | Event sourcing, audit trail | All events, indefinite retention |
| Time Series | TimescaleDB | Candles, metrics, analytics | OHLCV, funding history, PnL |

## 5. Communication Patterns

### 5.1 Synchronous (gRPC)

Used for latency-critical paths:
- `API Gateway → Risk Engine`: Pre-trade margin check (~1ms)
- `API Gateway → Ledger`: Balance query (~2ms)
- `Risk Engine → Matching Engine`: Liquidation order injection

### 5.2 Asynchronous (Kafka)

Used for event-driven processing:
- Order flow: API → Kafka → Matching → Kafka → Risk/Ledger/MarketData
- Price flow: Bridge → Kafka → Price Engine → Kafka → Risk/MarketData
- Funding flow: Funding Engine → Kafka → Ledger

## 6. Order Lifecycle

```
1. User → API Gateway (REST POST /order)
2. API Gateway → Risk Engine (gRPC PreTradeCheck)
3. Risk Engine validates margin → Approved
4. API Gateway → Kafka (orders.{symbol})
5. Matching Engine consumes, matches against book
6. Matching Engine → Kafka (fills.{symbol}, order-updates.{symbol})
7. Risk Engine consumes fill → updates position, margin state
8. Ledger consumes fill → posts entries (margin lock, fee, realized PnL)
9. MarketData WS consumes → pushes to user WebSocket
10. Bridge evaluates → if A-book, sends hedge to external venue
```

## 7. Deployment Architecture

### 7.1 Container Layout (Docker Compose / Kubernetes)

```yaml
Services:
  matching-engine:    # Stateless (rebuilt from Kafka), 1 instance per symbol group
  risk-engine:        # Stateful (Redis checkpoint), 2+ instances
  price-engine:       # Stateless, 2 instances (HA)
  funding-engine:     # Stateless, 1 instance (leader election)
  ledger:             # Stateless compute + PostgreSQL state, 2+ instances
  bridge:             # Stateless, 1 per venue adapter
  api-gateway:        # Stateless, 3+ instances behind LB
  marketdata-ws:      # Stateless, 3+ instances behind LB

Infrastructure:
  kafka (redpanda):   # 3 brokers, replication factor 3
  postgresql:         # Primary + replica, WAL shipping
  redis:              # Sentinel or cluster mode
  timescaledb:        # For analytics (optional in dev)
```

### 7.2 Scaling Strategy

| Service | Scaling | Notes |
|---------|---------|-------|
| Matching Engine | Horizontal by symbol partition | Each symbol on one thread |
| Risk Engine | Horizontal by user partition | Kafka consumer group |
| Price Engine | Active-passive HA | Single writer of truth |
| Funding Engine | Single leader | Idempotent, leader-elected |
| Ledger | Horizontal by Kafka partition | Serialized per account via partitioning |
| Bridge | Per-venue horizontal | One adapter instance per venue |
| API Gateway | Horizontal, stateless | Behind load balancer |
| MarketData WS | Horizontal, sticky sessions | User affinity optional |

## 8. Failure Modes & Recovery

| Failure | Detection | Recovery |
|---------|-----------|----------|
| Matching engine crash | Kafka consumer lag | Restart, replay from last committed offset |
| Risk engine crash | Health check | Restart, rebuild state from Redis + Kafka replay |
| Ledger DB down | Connection timeout | Retry with backoff, circuit breaker |
| Kafka broker down | Broker health | Automatic rebalance (replication factor 3) |
| Price feed loss | Stale price detection | Switch to backup venue, halt if all feeds lost |
| Bridge venue disconnect | WebSocket disconnect | Reconnect with backoff, alert operator |

## 9. Monitoring & Observability

- **Metrics**: Prometheus + Grafana (latencies, throughput, error rates, margin utilization)
- **Logging**: Structured JSON → stdout → collected by Loki/ELK
- **Tracing**: OpenTelemetry distributed traces across services
- **Alerting**: PagerDuty/Slack for critical conditions (liquidation surge, price feed loss, kill switch)

## 10. Security

- All inter-service communication over mTLS
- API authentication via HMAC-signed API keys (trading) or JWT (web)
- Admin endpoints require separate admin JWT with IP whitelist
- Kafka ACLs per service (each service only reads/writes its topics)
- PostgreSQL row-level security for multi-tenant isolation
- Rate limiting at API gateway layer (sliding window per user/IP)

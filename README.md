# BitDelta Perpetual Futures

USDT/USDC-margined perpetual futures trading platform with internal orderbook matching, institutional-grade risk management, multi-venue liquidity aggregation, and A-book/B-book internalization controls.

## Architecture

```
Traders ──► API Gateway ──► Matching Engine ──► Risk Engine ──► Ledger
               │                    │                │            │
               └── WebSocket ◄──────┴────────────────┘            │
                                                                  │
Price Engine ◄── Bridge ◄── External Venues (Binance/Bybit/OKX)  │
     │                                                            │
     └──────► Funding Engine ─────────────────────────────────────┘
```

See [ARCHITECTURE.md](ARCHITECTURE.md) for full system design and [PRD.md](PRD.md) for product requirements.

## Monorepo Structure

```
bitdelta-perps/
├── services/
│   ├── matching-engine/   # Go — Deterministic price-time priority orderbook
│   ├── risk-engine/       # Go — Margin computation, liquidation, pre-trade checks
│   ├── price-engine/      # Go — Index/mark price from multi-venue feeds
│   ├── funding-engine/    # Go — Funding rate computation and settlement
│   ├── ledger/            # Go — Double-entry bookkeeping (+ PostgreSQL)
│   ├── bridge/            # Go — Multi-venue liquidity, A/B book routing
│   ├── api-gateway/       # TypeScript — REST API, auth, rate limiting
│   └── marketdata-ws/     # TypeScript — WebSocket market data server
├── libs/
│   ├── contracts/         # Protobuf schemas + OpenAPI spec
│   │   ├── proto/         # .proto definitions
│   │   └── openapi.yaml   # REST API specification
│   └── common/            # Go shared utilities (logging, config, decimal)
├── simulation/            # Integration test harness with invariant validation
├── deployments/           # SQL migrations, Kubernetes manifests
├── docker-compose.yml     # Local development stack
├── PRD.md                 # Product Requirements Document
└── ARCHITECTURE.md        # System Architecture Document
```

## Quick Start

### Prerequisites

- Go 1.22+
- Node.js 20+
- Docker & Docker Compose

### Run Tests (No Docker Required)

```bash
# Run all Go tests
go test ./... -v

# Run specific service tests
go test ./services/matching-engine/ -v
go test ./services/risk-engine/ -v
go test ./services/ledger/ -v
go test ./services/price-engine/ -v
go test ./services/funding-engine/ -v
go test ./services/bridge/ -v

# Run simulation harness
go test ./simulation/ -v -run TestSimulation
```

### Local Development with Docker Compose

```bash
# Start infrastructure (Kafka/Redpanda, PostgreSQL, Redis)
docker compose up -d postgres redis redpanda

# Wait for services to be healthy
docker compose ps

# Start all application services
docker compose up -d

# View logs
docker compose logs -f matching-engine
docker compose logs -f risk-engine

# Access services
# REST API:     http://localhost:3000
# WebSocket:    ws://localhost:4000
# Redpanda UI:  http://localhost:8080
```

### API Usage

```bash
# Place a limit order
curl -X POST http://localhost:3000/api/v1/order \
  -H "Content-Type: application/json" \
  -H "X-BD-APIKEY: testkey123456" \
  -d '{
    "symbol": "BTCUSDT",
    "side": "BUY",
    "type": "LIMIT",
    "quantity": "0.1",
    "price": "50000.00",
    "leverage": 10
  }'

# Get account balance
curl http://localhost:3000/api/v1/account \
  -H "X-BD-APIKEY: testkey123456"

# Get positions
curl http://localhost:3000/api/v1/positions \
  -H "X-BD-APIKEY: testkey123456"

# Get funding rates
curl http://localhost:3000/api/v1/funding-rate?symbol=BTCUSDT
```

### WebSocket Usage

```javascript
const ws = new WebSocket('ws://localhost:4000');

ws.onopen = () => {
  // Subscribe to orderbook depth
  ws.send(JSON.stringify({
    method: 'SUBSCRIBE',
    params: ['btcusdt@depth', 'btcusdt@trade', 'btcusdt@markPrice'],
    id: 1
  }));
};

ws.onmessage = (event) => {
  const data = JSON.parse(event.data);
  console.log(data.stream, data.data);
};
```

### Admin Operations

```bash
# Activate kill switch (requires admin JWT)
curl -X POST http://localhost:3000/admin/kill-switch \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer admin-jwt-token-here" \
  -d '{"enabled": true, "symbols": ["BTCUSDT"], "reason": "maintenance"}'

# Update A/B book config
curl -X POST http://localhost:3000/admin/ab-book \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer admin-jwt-token-here" \
  -d '{
    "symbol": "BTCUSDT",
    "internalizationRatio": 0.7,
    "maxUnhedgedNotional": "1000000",
    "hedgeDelayMs": 500,
    "autoHedgeEnabled": true
  }'

# Update symbol limits
curl -X POST http://localhost:3000/admin/symbol-config \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer admin-jwt-token-here" \
  -d '{
    "symbol": "BTCUSDT",
    "maxOrderNotional": "500000",
    "maxLeverage": 125,
    "tradingEnabled": true
  }'
```

## Key Design Decisions

### Deterministic Matching
Each symbol's orderbook runs on a single thread/goroutine. Orders arrive via Kafka partitioned by symbol, ensuring deterministic replay and event sourcing.

### Double-Entry Ledger
Every balance change produces matching debit and credit entries. The system validates `SUM(debits) = SUM(credits)` as a runtime invariant. No balance can go negative for user accounts.

### Mark Price Dampening
Mark price uses EMA smoothing over the index price + funding basis, bounded to ±1% of index within any 1-second window. This prevents flash crash liquidation cascades.

### A-Book / B-Book Routing
Configurable internalization with:
- `internalization_ratio`: Target % of flow to keep internal (default 70%)
- `max_unhedged_notional`: Maximum exposure before forced hedging (default $1M)
- `hedge_delay_ms`: Natural offset window before hedging (default 500ms)

### Simulation Harness
The simulation generates random orders with price walks and validates:
1. Ledger always balanced (sum debits = sum credits)
2. No user balance goes negative
3. Total funds conserved (user balances + fees + insurance = total deposits)
4. Deterministic replay (same seed = same results)

## Schemas

### Protobuf
Located in `libs/contracts/proto/`:
- `common.proto` — Shared enums and Decimal type
- `order.proto` — Order, OrderUpdate, CancelOrder
- `fill.proto` — Fill/trade events
- `position.proto` — Position, MarginState
- `price.proto` — PriceTick, FundingRate, FundingPayment
- `ledger.proto` — LedgerEntry, LedgerTransaction
- `admin.proto` — KillSwitch, SymbolConfig, ABBookConfig, gRPC services

### OpenAPI
Full REST API specification in `libs/contracts/openapi.yaml`.

## Risk Model

| Metric | Formula |
|--------|---------|
| Initial Margin | `abs(qty × price) / leverage` |
| Maintenance Margin | `abs(qty × price) × mm_rate - mm_amount` (tiered) |
| Unrealized PnL (Long) | `qty × (mark_price - entry_price)` |
| Unrealized PnL (Short) | `qty × (entry_price - mark_price)` |
| Liquidation (Isolated Long) | `entry - (margin - MM) / qty` |
| Margin Ratio | `maintenance_margin / margin_balance` |
| Funding Payment | `position_size × mark_price × funding_rate` |

## License

Proprietary — BitDelta Exchange

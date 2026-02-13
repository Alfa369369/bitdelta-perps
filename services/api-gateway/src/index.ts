import express from 'express';
import { v4 as uuidv4 } from 'uuid';
import {
  PlaceOrderSchema,
  SetLeverageSchema,
  SetMarginTypeSchema,
  KillSwitchSchema,
  ABBookConfigSchema,
  SymbolConfigSchema,
  OrderResponse,
  ErrorResponse,
} from './types';
import {
  rateLimitMiddleware,
  authMiddleware,
  adminAuthMiddleware,
  errorHandler,
} from './middleware';

const app = express();
app.use(express.json());

// ── Health ──

app.get('/health', (_req, res) => {
  res.json({ status: 'ok', service: 'api-gateway' });
});

// ── Public Market Endpoints ──

app.get('/api/v1/funding-rate', (_req, res) => {
  // In production: query funding engine via gRPC or Kafka state store
  const symbol = _req.query.symbol as string;
  res.json({
    rates: [
      {
        symbol: symbol || 'BTCUSDT',
        fundingRate: '0.0001',
        markPrice: '50000.00',
        indexPrice: '49995.00',
        fundingTime: Date.now(),
        nextFundingTime: Date.now() + 8 * 3600 * 1000,
      },
    ],
  });
});

// ── Authenticated Trading Endpoints ──

app.use('/api/v1', rateLimitMiddleware, authMiddleware);

// Place Order
app.post('/api/v1/order', async (req, res) => {
  const parsed = PlaceOrderSchema.safeParse(req.body);
  if (!parsed.success) {
    const error: ErrorResponse = {
      code: 400,
      message: 'Invalid order parameters',
      details: parsed.error.flatten().fieldErrors,
    };
    res.status(400).json(error);
    return;
  }

  const userId = (req as any).userId as string;
  const order = parsed.data;

  // In production: call risk engine gRPC PreTradeCheck
  // const preCheck = await riskClient.preTradeCheck({ userId, ...order });
  // if (!preCheck.approved) { return res.status(403).json(...); }

  const orderId = uuidv4();
  const now = Date.now();

  // In production: publish to Kafka topic `orders.{symbol}`
  // await kafka.produce(`orders.${order.symbol}`, { orderId, userId, ...order });

  const response: OrderResponse = {
    orderId,
    clientOrderId: order.clientOrderId,
    symbol: order.symbol,
    side: order.side,
    type: order.type,
    status: 'NEW',
    quantity: order.quantity,
    filledQuantity: '0',
    price: order.price || '0',
    avgFillPrice: '0',
    leverage: order.leverage || 20,
    reduceOnly: order.reduceOnly,
    createdAt: now,
    updatedAt: now,
  };

  res.status(201).json(response);
});

// Cancel Order
app.delete('/api/v1/order/:orderId', async (req, res) => {
  const userId = (req as any).userId as string;
  const { orderId } = req.params;

  // In production: publish cancel to Kafka topic `orders.{symbol}`
  // Verify order belongs to user

  const response: OrderResponse = {
    orderId,
    symbol: 'BTCUSDT',
    side: 'BUY',
    type: 'LIMIT',
    status: 'CANCELED',
    quantity: '0',
    filledQuantity: '0',
    price: '0',
    avgFillPrice: '0',
    leverage: 20,
    reduceOnly: false,
    createdAt: Date.now(),
    updatedAt: Date.now(),
  };

  res.json(response);
});

// List Open Orders
app.get('/api/v1/orders', async (req, res) => {
  const userId = (req as any).userId as string;
  // In production: query matching engine or state store
  res.json({ orders: [] });
});

// Cancel All Orders
app.delete('/api/v1/orders', async (req, res) => {
  const userId = (req as any).userId as string;
  const symbol = req.query.symbol as string;
  // In production: publish cancel-all to matching engine
  res.json({ message: 'All orders cancelled' });
});

// List Positions
app.get('/api/v1/positions', async (req, res) => {
  const userId = (req as any).userId as string;
  // In production: query risk engine via gRPC
  res.json({ positions: [] });
});

// Account Balance
app.get('/api/v1/account', async (req, res) => {
  const userId = (req as any).userId as string;
  // In production: query ledger via gRPC
  res.json({
    currency: 'USDT',
    walletBalance: '0',
    unrealizedPnl: '0',
    marginBalance: '0',
    availableBalance: '0',
    usedMargin: '0',
    orderMargin: '0',
    maintenanceMargin: '0',
    marginRatio: '0',
  });
});

// Set Leverage
app.post('/api/v1/leverage', async (req, res) => {
  const parsed = SetLeverageSchema.safeParse(req.body);
  if (!parsed.success) {
    res.status(400).json({ code: 400, message: 'Invalid parameters' });
    return;
  }
  // In production: update user leverage setting, verify no conflicting positions
  res.json({ symbol: parsed.data.symbol, leverage: parsed.data.leverage });
});

// Set Margin Type
app.post('/api/v1/margin-type', async (req, res) => {
  const parsed = SetMarginTypeSchema.safeParse(req.body);
  if (!parsed.success) {
    res.status(400).json({ code: 400, message: 'Invalid parameters' });
    return;
  }
  // In production: verify no open positions before switching
  res.json({ symbol: parsed.data.symbol, marginType: parsed.data.marginType });
});

// Trade History
app.get('/api/v1/trades', async (req, res) => {
  const userId = (req as any).userId as string;
  // In production: query from TimescaleDB or Kafka state store
  res.json({ trades: [] });
});

// ── Admin Endpoints ──

app.use('/admin', adminAuthMiddleware);

// Kill Switch
app.post('/admin/kill-switch', async (req, res) => {
  const parsed = KillSwitchSchema.safeParse(req.body);
  if (!parsed.success) {
    res.status(400).json({ code: 400, message: 'Invalid parameters' });
    return;
  }

  const operatorId = (req as any).operatorId as string;
  console.log(
    `KILL SWITCH: ${parsed.data.enabled ? 'ACTIVATED' : 'DEACTIVATED'} by ${operatorId}` +
    (parsed.data.symbols ? ` for ${parsed.data.symbols.join(',')}` : ' GLOBALLY') +
    (parsed.data.reason ? ` reason: ${parsed.data.reason}` : '')
  );

  // In production: publish to Kafka admin-config topic
  // All services consume this topic and halt matching/risk checks

  res.json({
    status: parsed.data.enabled ? 'activated' : 'deactivated',
    symbols: parsed.data.symbols || ['ALL'],
    timestamp: Date.now(),
  });
});

// Symbol Config
app.post('/admin/symbol-config', async (req, res) => {
  const parsed = SymbolConfigSchema.safeParse(req.body);
  if (!parsed.success) {
    res.status(400).json({ code: 400, message: 'Invalid parameters' });
    return;
  }
  // In production: publish to Kafka admin-config topic
  res.json({ symbol: parsed.data.symbol, updated: true, timestamp: Date.now() });
});

// A/B Book Config
app.post('/admin/ab-book', async (req, res) => {
  const parsed = ABBookConfigSchema.safeParse(req.body);
  if (!parsed.success) {
    res.status(400).json({ code: 400, message: 'Invalid parameters' });
    return;
  }
  // In production: publish to Kafka admin-config topic, bridge consumes
  res.json({ updated: true, config: parsed.data, timestamp: Date.now() });
});

// ── Error Handler ──

app.use(errorHandler);

// ── Start Server ──

const PORT = parseInt(process.env.PORT || '3000', 10);

if (require.main === module) {
  app.listen(PORT, () => {
    console.log(`API Gateway listening on port ${PORT}`);
  });
}

export { app };

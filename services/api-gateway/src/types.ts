import { z } from 'zod';

// ── Enums ──

export const Side = z.enum(['BUY', 'SELL']);
export type Side = z.infer<typeof Side>;

export const OrderType = z.enum(['LIMIT', 'MARKET', 'STOP_LIMIT', 'STOP_MARKET', 'TRAILING_STOP']);
export type OrderType = z.infer<typeof OrderType>;

export const TimeInForce = z.enum(['GTC', 'IOC', 'FOK', 'POST_ONLY']);
export type TimeInForce = z.infer<typeof TimeInForce>;

export const OrderStatus = z.enum(['NEW', 'PARTIALLY_FILLED', 'FILLED', 'CANCELED', 'REJECTED', 'EXPIRED']);
export type OrderStatus = z.infer<typeof OrderStatus>;

export const MarginType = z.enum(['CROSS', 'ISOLATED']);
export type MarginType = z.infer<typeof MarginType>;

export const PositionSide = z.enum(['BOTH', 'LONG', 'SHORT']);
export type PositionSide = z.infer<typeof PositionSide>;

// ── Request Schemas ──

export const PlaceOrderSchema = z.object({
  symbol: z.string().min(1).max(20),
  side: Side,
  type: OrderType,
  timeInForce: TimeInForce.default('GTC'),
  quantity: z.string().regex(/^\d+\.?\d*$/, 'Invalid quantity'),
  price: z.string().regex(/^\d+\.?\d*$/, 'Invalid price').optional(),
  stopPrice: z.string().regex(/^\d+\.?\d*$/).optional(),
  trailingDelta: z.string().optional(),
  leverage: z.number().int().min(1).max(125).optional(),
  marginType: MarginType.optional(),
  positionSide: PositionSide.default('BOTH'),
  reduceOnly: z.boolean().default(false),
  closePosition: z.boolean().default(false),
  clientOrderId: z.string().max(36).optional(),
}).refine(
  (data) => data.type !== 'LIMIT' || data.price !== undefined,
  { message: 'Price required for LIMIT orders', path: ['price'] }
).refine(
  (data) => !['STOP_LIMIT', 'STOP_MARKET'].includes(data.type) || data.stopPrice !== undefined,
  { message: 'Stop price required for stop orders', path: ['stopPrice'] }
);

export type PlaceOrderRequest = z.infer<typeof PlaceOrderSchema>;

export const SetLeverageSchema = z.object({
  symbol: z.string().min(1),
  leverage: z.number().int().min(1).max(125),
});

export const SetMarginTypeSchema = z.object({
  symbol: z.string().min(1),
  marginType: MarginType,
});

export const KillSwitchSchema = z.object({
  enabled: z.boolean(),
  symbols: z.array(z.string()).optional(),
  reason: z.string().optional(),
});

export const ABBookConfigSchema = z.object({
  symbol: z.string().optional(),
  internalizationRatio: z.number().min(0).max(1).optional(),
  maxUnhedgedNotional: z.string().optional(),
  hedgeDelayMs: z.number().int().min(0).optional(),
  autoHedgeEnabled: z.boolean().optional(),
  preferredHedgeVenue: z.string().optional(),
});

export const SymbolConfigSchema = z.object({
  symbol: z.string().min(1),
  tickSize: z.string().optional(),
  lotSize: z.string().optional(),
  maxOrderNotional: z.string().optional(),
  maxPositionNotional: z.string().optional(),
  maxLeverage: z.number().int().optional(),
  makerFeeRate: z.string().optional(),
  takerFeeRate: z.string().optional(),
  tradingEnabled: z.boolean().optional(),
});

// ── Response Types ──

export interface OrderResponse {
  orderId: string;
  clientOrderId?: string;
  symbol: string;
  side: Side;
  type: OrderType;
  status: OrderStatus;
  quantity: string;
  filledQuantity: string;
  price: string;
  avgFillPrice: string;
  leverage: number;
  reduceOnly: boolean;
  createdAt: number;
  updatedAt: number;
}

export interface PositionResponse {
  symbol: string;
  positionSide: PositionSide;
  marginType: MarginType;
  quantity: string;
  entryPrice: string;
  markPrice: string;
  unrealizedPnl: string;
  realizedPnl: string;
  leverage: number;
  liquidationPrice: string;
  isolatedMargin: string;
  marginRatio: string;
  updatedAt: number;
}

export interface AccountResponse {
  currency: string;
  walletBalance: string;
  unrealizedPnl: string;
  marginBalance: string;
  availableBalance: string;
  usedMargin: string;
  orderMargin: string;
  maintenanceMargin: string;
  marginRatio: string;
}

export interface ErrorResponse {
  code: number;
  message: string;
  details?: Record<string, unknown>;
}

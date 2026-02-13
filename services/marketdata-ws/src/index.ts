import { WebSocketServer, WebSocket } from 'ws';
import { IncomingMessage } from 'http';
import { v4 as uuidv4 } from 'uuid';

// ── Types ──

interface Subscription {
  channel: string; // e.g., "BTCUSDT@depth", "BTCUSDT@trade", "BTCUSDT@markPrice"
}

interface ClientState {
  id: string;
  ws: WebSocket;
  subscriptions: Set<string>;
  userId?: string; // Set for authenticated private channels
  alive: boolean;
}

interface WSMessage {
  method: 'SUBSCRIBE' | 'UNSUBSCRIBE' | 'LIST_SUBSCRIPTIONS';
  params?: string[];
  id?: number;
}

interface DepthUpdate {
  symbol: string;
  bids: [string, string][]; // [price, quantity]
  asks: [string, string][];
  timestamp: number;
}

interface TradeUpdate {
  symbol: string;
  tradeId: string;
  price: string;
  quantity: string;
  side: string;
  timestamp: number;
}

interface MarkPriceUpdate {
  symbol: string;
  markPrice: string;
  indexPrice: string;
  fundingRate: string;
  nextFundingTime: number;
  timestamp: number;
}

// ── Channel Registry ──

// Maps channel name → set of client IDs subscribed to it
const channelSubscribers = new Map<string, Set<string>>();
const clients = new Map<string, ClientState>();

function addSubscription(clientId: string, channel: string): void {
  const client = clients.get(clientId);
  if (!client) return;

  client.subscriptions.add(channel);

  if (!channelSubscribers.has(channel)) {
    channelSubscribers.set(channel, new Set());
  }
  channelSubscribers.get(channel)!.add(clientId);
}

function removeSubscription(clientId: string, channel: string): void {
  const client = clients.get(clientId);
  if (client) {
    client.subscriptions.delete(channel);
  }

  const subscribers = channelSubscribers.get(channel);
  if (subscribers) {
    subscribers.delete(clientId);
    if (subscribers.size === 0) {
      channelSubscribers.delete(channel);
    }
  }
}

function removeClient(clientId: string): void {
  const client = clients.get(clientId);
  if (!client) return;

  for (const channel of client.subscriptions) {
    const subscribers = channelSubscribers.get(channel);
    if (subscribers) {
      subscribers.delete(clientId);
      if (subscribers.size === 0) {
        channelSubscribers.delete(channel);
      }
    }
  }

  clients.delete(clientId);
}

// ── Broadcast ──

export function broadcast(channel: string, data: unknown): void {
  const subscribers = channelSubscribers.get(channel);
  if (!subscribers || subscribers.size === 0) return;

  const message = JSON.stringify({ stream: channel, data });

  for (const clientId of subscribers) {
    const client = clients.get(clientId);
    if (client && client.ws.readyState === WebSocket.OPEN) {
      client.ws.send(message);
    }
  }
}

// Broadcast to all subscribers of a pattern (e.g., all depth channels)
export function broadcastDepth(update: DepthUpdate): void {
  broadcast(`${update.symbol.toLowerCase()}@depth`, update);
}

export function broadcastTrade(update: TradeUpdate): void {
  broadcast(`${update.symbol.toLowerCase()}@trade`, update);
}

export function broadcastMarkPrice(update: MarkPriceUpdate): void {
  broadcast(`${update.symbol.toLowerCase()}@markPrice`, update);
}

// Private channel broadcast (per-user)
export function broadcastToUser(userId: string, channel: string, data: unknown): void {
  const message = JSON.stringify({ stream: channel, data });

  for (const [, client] of clients) {
    if (client.userId === userId && client.ws.readyState === WebSocket.OPEN) {
      if (client.subscriptions.has(channel)) {
        client.ws.send(message);
      }
    }
  }
}

// ── Message Handler ──

function handleMessage(clientId: string, raw: string): void {
  const client = clients.get(clientId);
  if (!client) return;

  let msg: WSMessage;
  try {
    msg = JSON.parse(raw);
  } catch {
    client.ws.send(JSON.stringify({ error: 'Invalid JSON', id: null }));
    return;
  }

  switch (msg.method) {
    case 'SUBSCRIBE': {
      if (!msg.params || !Array.isArray(msg.params)) {
        client.ws.send(JSON.stringify({ error: 'Missing params', id: msg.id }));
        return;
      }

      const validChannels = msg.params.filter(isValidChannel);
      for (const channel of validChannels) {
        addSubscription(clientId, channel);
      }

      client.ws.send(
        JSON.stringify({
          result: null,
          id: msg.id,
          subscribed: validChannels,
        })
      );
      break;
    }

    case 'UNSUBSCRIBE': {
      if (!msg.params || !Array.isArray(msg.params)) {
        client.ws.send(JSON.stringify({ error: 'Missing params', id: msg.id }));
        return;
      }

      for (const channel of msg.params) {
        removeSubscription(clientId, channel);
      }

      client.ws.send(
        JSON.stringify({
          result: null,
          id: msg.id,
          unsubscribed: msg.params,
        })
      );
      break;
    }

    case 'LIST_SUBSCRIPTIONS': {
      client.ws.send(
        JSON.stringify({
          result: Array.from(client.subscriptions),
          id: msg.id,
        })
      );
      break;
    }

    default:
      client.ws.send(JSON.stringify({ error: `Unknown method: ${msg.method}`, id: msg.id }));
  }
}

// Validate channel format: {symbol}@{stream}
function isValidChannel(channel: string): boolean {
  const validStreams = ['depth', 'trade', 'ticker', 'markPrice', 'kline', 'fundingRate'];
  const parts = channel.split('@');
  if (parts.length !== 2) return false;
  const [, stream] = parts;
  // Allow kline with intervals like kline_1m
  const baseStream = stream.split('_')[0];
  return validStreams.includes(baseStream);
}

// ── Server Setup ──

export function createServer(port: number = 4000): WebSocketServer {
  const wss = new WebSocketServer({ port });

  wss.on('connection', (ws: WebSocket, req: IncomingMessage) => {
    const clientId = uuidv4();
    const client: ClientState = {
      id: clientId,
      ws,
      subscriptions: new Set(),
      alive: true,
    };

    // Extract auth token from query string for private channels
    const url = new URL(req.url || '/', `http://${req.headers.host}`);
    const token = url.searchParams.get('token');
    if (token) {
      // In production: verify JWT, extract userId
      client.userId = `user_${token.substring(0, 8)}`;
    }

    clients.set(clientId, client);

    ws.on('message', (data) => {
      handleMessage(clientId, data.toString());
    });

    ws.on('close', () => {
      removeClient(clientId);
    });

    ws.on('pong', () => {
      client.alive = true;
    });

    // Send welcome message
    ws.send(
      JSON.stringify({
        event: 'connected',
        clientId,
        timestamp: Date.now(),
      })
    );
  });

  // Heartbeat: ping clients every 30 seconds, terminate dead ones
  const heartbeat = setInterval(() => {
    for (const [clientId, client] of clients) {
      if (!client.alive) {
        client.ws.terminate();
        removeClient(clientId);
        continue;
      }
      client.alive = false;
      client.ws.ping();
    }
  }, 30_000);

  wss.on('close', () => {
    clearInterval(heartbeat);
  });

  console.log(`MarketData WebSocket server listening on port ${port}`);
  return wss;
}

// ── Kafka Consumer Simulation ──
// In production, this would consume from Kafka topics and broadcast updates.
// For the skeleton, we expose the broadcast functions for the simulation harness.

export function getClientCount(): number {
  return clients.size;
}

export function getChannelCount(): number {
  return channelSubscribers.size;
}

// ── Start ──

if (require.main === module) {
  const port = parseInt(process.env.WS_PORT || '4000', 10);
  createServer(port);
}

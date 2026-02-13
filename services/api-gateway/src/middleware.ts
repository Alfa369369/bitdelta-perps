import { Request, Response, NextFunction } from 'express';
import { ErrorResponse } from './types';

// ── Rate Limiter (sliding window in-memory) ──

interface RateLimitEntry {
  timestamps: number[];
}

export class RateLimiter {
  private limits: Map<string, RateLimitEntry> = new Map();
  private readonly maxRequests: number;
  private readonly windowMs: number;

  constructor(maxRequests: number = 1200, windowMs: number = 60_000) {
    this.maxRequests = maxRequests;
    this.windowMs = windowMs;
  }

  isAllowed(key: string): boolean {
    const now = Date.now();
    let entry = this.limits.get(key);

    if (!entry) {
      entry = { timestamps: [] };
      this.limits.set(key, entry);
    }

    // Remove timestamps outside the window
    const cutoff = now - this.windowMs;
    entry.timestamps = entry.timestamps.filter((t) => t > cutoff);

    if (entry.timestamps.length >= this.maxRequests) {
      return false;
    }

    entry.timestamps.push(now);
    return true;
  }

  // Periodic cleanup of stale entries
  cleanup(): void {
    const now = Date.now();
    const cutoff = now - this.windowMs;
    for (const [key, entry] of this.limits) {
      entry.timestamps = entry.timestamps.filter((t) => t > cutoff);
      if (entry.timestamps.length === 0) {
        this.limits.delete(key);
      }
    }
  }
}

const rateLimiter = new RateLimiter();

// Cleanup every 60 seconds
setInterval(() => rateLimiter.cleanup(), 60_000);

export function rateLimitMiddleware(req: Request, res: Response, next: NextFunction): void {
  // Rate limit by API key or IP
  const key = (req.headers['x-bd-apikey'] as string) || req.ip || 'unknown';

  if (!rateLimiter.isAllowed(key)) {
    const error: ErrorResponse = {
      code: 429,
      message: 'Rate limit exceeded. Max 1200 requests per minute.',
    };
    res.status(429).json(error);
    return;
  }

  next();
}

// ── Authentication ──

// In production this would verify HMAC signatures or JWT tokens.
// For the skeleton, we extract the API key and attach a user ID.
export function authMiddleware(req: Request, res: Response, next: NextFunction): void {
  const apiKey = req.headers['x-bd-apikey'] as string;

  if (!apiKey) {
    const error: ErrorResponse = { code: 401, message: 'Missing API key' };
    res.status(401).json(error);
    return;
  }

  // In production: look up API key → user_id, verify HMAC signature
  // For skeleton: derive user ID from API key
  (req as any).userId = `user_${apiKey.substring(0, 8)}`;
  next();
}

// Admin auth: requires Bearer JWT in Authorization header
export function adminAuthMiddleware(req: Request, res: Response, next: NextFunction): void {
  const auth = req.headers.authorization;

  if (!auth || !auth.startsWith('Bearer ')) {
    const error: ErrorResponse = { code: 401, message: 'Admin authentication required' };
    res.status(401).json(error);
    return;
  }

  // In production: verify JWT, check admin role, check IP whitelist
  const token = auth.substring(7);
  if (token.length < 10) {
    const error: ErrorResponse = { code: 403, message: 'Invalid admin token' };
    res.status(403).json(error);
    return;
  }

  (req as any).operatorId = 'admin';
  next();
}

// ── Error Handler ──

export function errorHandler(err: Error, _req: Request, res: Response, _next: NextFunction): void {
  console.error('Unhandled error:', err.message);
  const error: ErrorResponse = {
    code: 500,
    message: 'Internal server error',
  };
  res.status(500).json(error);
}

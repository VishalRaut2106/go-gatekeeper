import crypto from 'crypto';
import { Request, Response, NextFunction } from 'express';
import { config } from '../../config.js';

function timingSafeMatch(a: string, b: string): boolean {
  const bufA = Buffer.from(a, 'utf8');
  const bufB = Buffer.from(b, 'utf8');
  if (bufA.length !== bufB.length) {
    return false;
  }
  return crypto.timingSafeEqual(bufA, bufB);
}

export function requireAdminAuth(req: Request, res: Response, next: NextFunction): void {
  const authHeader = req.headers.authorization;
  const apiKeyHeader = req.headers['x-api-key'] as string | undefined;

  let token: string | undefined;

  if (apiKeyHeader) {
    token = apiKeyHeader;
  } else if (authHeader && authHeader.startsWith('Bearer ')) {
    token = authHeader.substring(7).trim();
  }

  if (!token || !timingSafeMatch(token, config.adminApiKey)) {
    res.status(401).json({
      error: 'Unauthorized',
      message: 'A valid admin API key is required to perform this action. Provide it via "x-api-key" or "Authorization: Bearer <token>" header.',
    });
    return;
  }

  next();
}

import { createHash, timingSafeEqual } from "node:crypto";
import { createServer as createHttpServer, type IncomingMessage, type Server, type ServerResponse } from "node:http";
import { Bridge, BridgeError, type Logger } from "./bridge.js";

export interface ServerOptions {
  bridge: Bridge;
  token: string;
  log: Logger;
}

// The longest valid text (4096 UTF-16 units) escaped by Go's json.Marshal as 6-byte \uXXXX is
// ~24.6 KB, plus the recipient and JSON overhead.
const MAX_BODY = 32 * 1024;
const DEFAULT_LIMIT = 100;
const MAX_LIMIT = 500;

class HttpError extends Error {
  constructor(readonly status: number, message: string) {
    super(message);
  }
}

function digest(s: string): Buffer {
  return createHash("sha256").update(s).digest();
}

function tokenOk(header: string | undefined, token: string): boolean {
  const m = /^Bearer (.+)$/i.exec(header ?? "");
  // Hash both sides so the comparison is constant-time regardless of length.
  const given = digest(m?.[1] ?? "");
  const want = digest(token);
  return timingSafeEqual(given, want) && m !== null;
}

function json(res: ServerResponse, status: number, body: unknown, headers: Record<string, string> = {}): void {
  const payload = JSON.stringify(body);
  res.writeHead(status, { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(payload), "Cache-Control": "no-store", ...headers });
  res.end(payload);
}

async function readJson(req: IncomingMessage): Promise<Record<string, unknown>> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req) {
    const b = chunk as Buffer;
    size += b.length;
    if (size > MAX_BODY) {
      throw new HttpError(413, "request body too large");
    }
    chunks.push(b);
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(Buffer.concat(chunks).toString("utf8"));
  } catch {
    throw new HttpError(400, "invalid JSON body");
  }
  if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new HttpError(400, "body must be a JSON object");
  }
  return parsed as Record<string, unknown>;
}

function parseSince(raw: string): number {
  if (/^\d+(\.\d+)?$/.test(raw)) {
    return Number(raw) * 1000;
  }
  const t = Date.parse(raw);
  if (Number.isNaN(t)) {
    throw new HttpError(400, "since must be an RFC 3339 time or unix seconds");
  }
  return t;
}

const ERROR_STATUS: Record<BridgeError["code"], number> = {
  bad_recipient: 400,
  bad_text: 400,
  not_connected: 409,
  rate_limited: 429,
  send_failed: 502,
};

/**
 * The bridge's HTTP API. Every route needs the bearer token. Request bodies, recipients
 * and the token are never logged: only method, route and status.
 */
export function createServer(opts: ServerOptions): Server {
  const { bridge, token, log } = opts;

  async function route(req: IncomingMessage, res: ServerResponse, path: string, url: URL): Promise<void> {
    const method = req.method ?? "GET";
    const allowed: Record<string, string> = { "/status": "GET", "/qr": "GET", "/messages": "GET", "/send": "POST", "/logout": "POST" };
    const want = allowed[path];
    if (want === undefined) {
      throw new HttpError(404, "not found");
    }
    if (method !== want) {
      throw new HttpError(405, "method not allowed");
    }
    switch (path) {
      case "/status":
        return json(res, 200, bridge.status());
      case "/qr": {
        const qr = await bridge.qr();
        if (qr === null) {
          throw new HttpError(404, "not pairing");
        }
        return json(res, 200, qr);
      }
      case "/messages": {
        const sinceRaw = url.searchParams.get("since");
        const limitRaw = url.searchParams.get("limit");
        let limit = DEFAULT_LIMIT;
        if (limitRaw !== null) {
          limit = Number(limitRaw);
          if (!Number.isInteger(limit) || limit < 1 || limit > MAX_LIMIT) {
            throw new HttpError(400, `limit must be an integer between 1 and ${MAX_LIMIT}`);
          }
        }
        const page = bridge.page({
          ...(sinceRaw ? { sinceMs: parseSince(sinceRaw) } : {}),
          ...(url.searchParams.get("chat") ? { chat: url.searchParams.get("chat") as string } : {}),
          limit,
        });
        return json(res, 200, page);
      }
      case "/send": {
        const body = await readJson(req);
        if (typeof body["to"] !== "string" || typeof body["text"] !== "string") {
          throw new HttpError(400, "to and text must be strings");
        }
        await bridge.send(body["to"], body["text"]);
        return json(res, 200, { ok: true });
      }
      default: // "/logout"
        await bridge.logout();
        return json(res, 200, { ok: true });
    }
  }

  return createHttpServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://localhost");
    const path = url.pathname;
    const done = (status: number) => log.info("request", { method: req.method, path, status });
    res.on("finish", () => done(res.statusCode));
    if (!tokenOk(req.headers.authorization, token)) {
      json(res, 401, { error: "unauthorized" }, { "WWW-Authenticate": 'Bearer realm="wa-bridge"' });
      return;
    }
    route(req, res, path, url).catch((err: unknown) => {
      if (err instanceof HttpError) {
        json(res, err.status, { error: err.message });
      } else if (err instanceof BridgeError) {
        const headers: Record<string, string> = err.retryAfterSeconds !== undefined ? { "Retry-After": String(err.retryAfterSeconds) } : {};
        json(res, ERROR_STATUS[err.code], { error: err.message, code: err.code }, headers);
      } else {
        log.error("unhandled error", { path });
        json(res, 500, { error: "internal error" });
      }
    });
  });
}

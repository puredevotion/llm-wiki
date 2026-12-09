import { RateLimiter } from "./rate-limiter.js";
import type { InboundMessage, WaSocket } from "./socket.js";

export type BridgeState = "disconnected" | "qr" | "connected";

export type BridgeErrorCode = "bad_recipient" | "bad_text" | "not_connected" | "rate_limited" | "send_failed";

export class BridgeError extends Error {
  constructor(
    readonly code: BridgeErrorCode,
    message: string,
    readonly retryAfterSeconds?: number,
  ) {
    super(message);
    this.name = "BridgeError";
  }
}

export interface Logger {
  info(msg: string, fields?: Record<string, unknown>): void;
  warn(msg: string, fields?: Record<string, unknown>): void;
  error(msg: string, fields?: Record<string, unknown>): void;
}

export interface BridgeOptions {
  socket: WaSocket;
  sendPerMinute: number;
  bufferSize: number;
  now?: () => number;
  schedule?: (fn: () => void | Promise<void>, ms: number) => void;
  renderQr?: (qr: string) => Promise<string>;
  log?: Logger;
}

export interface StoredMessage {
  id: string;
  chat: string;
  sender: string;
  /** The sender's own WhatsApp name (untrusted); absent when unknown. */
  sender_name?: string;
  /** RFC 3339 time the message was sent. */
  time: string;
  /** RFC 3339 time the bridge received it (bridge clock); `since` filters on this. */
  received: string;
  text: string;
  /** Set when this message edits an earlier one: the id of that message. */
  edit_of?: string;
}

export interface MessageQuery {
  sinceMs?: number;
  chat?: string;
  limit?: number;
}

/**
 * One page of buffered messages. With since the oldest matching messages come first, and when
 * more match than the limit `more` is true and `next_since` is the since for the next page. Without
 * since the newest are kept and `more` says older ones were left out.
 */
export interface MessagePage {
  messages: StoredMessage[];
  more: boolean;
  next_since?: string;
}

const MAX_TEXT = 4096;
const JID_RE = /^\d{6,20}(-\d+)?@(s\.whatsapp\.net|g\.us|lid)$/;
const BASE_DELAY_MS = 2000;
const MAX_DELAY_MS = 60_000;

const noopLog: Logger = { info: () => {}, warn: () => {}, error: () => {} };

/**
 * Turns a phone number ("+31 6 1234-5678") or a JID (phone number, group or LID) into a JID, or
 * null when it is neither.
 */
export function toJid(to: string): string | null {
  const t = to.trim();
  if (t.includes("@")) {
    // A phone-number JID is the international number without "+": it never starts with 0.
    return JID_RE.test(t) && !t.startsWith("0") ? t : null;
  }
  // ASCII separators only: a Unicode space could hide a digit from the human approving the send.
  const digits = t.replace(/[ ()+-]/g, "");
  // International format only (E.164 without "+"): a national number such as 0612345678 names
  // no WhatsApp account, and a send to it can report success while nobody receives it.
  if (!/^[1-9]\d{6,14}$/.test(digits)) {
    return null;
  }
  return `${digits}@s.whatsapp.net`;
}

/**
 * Connection state, the bounded inbound buffer and the outbound rate limit. It never
 * logs message bodies or recipients.
 */
export class Bridge {
  private state: BridgeState = "disconnected";
  private number: string | null = null;
  private currentQr: string | null = null;
  private buffer: StoredMessage[] = [];
  /** Receive time of the newest buffered message: receive times are kept strictly increasing. */
  private lastReceivedMs = 0;
  private seen = new Set<string>();
  private attempts = 0;
  private stopped = false;
  private restartPending = false;
  /** Bumped by every scheduled restart: only the newest timer may start the socket. */
  private restartGen = 0;
  private readonly limiter: RateLimiter;
  private readonly now: () => number;
  private readonly schedule: (fn: () => void | Promise<void>, ms: number) => void;
  private readonly renderQr: (qr: string) => Promise<string>;
  private readonly log: Logger;

  constructor(private readonly opts: BridgeOptions) {
    this.now = opts.now ?? Date.now;
    this.limiter = new RateLimiter(opts.sendPerMinute, 60_000, this.now);
    this.schedule = opts.schedule ?? ((fn, ms) => void setTimeout(() => void fn(), ms).unref());
    this.renderQr = opts.renderQr ?? (async () => Promise.reject(new Error("no renderer")));
    this.log = opts.log ?? noopLog;
  }

  status(): { state: BridgeState; number: string | null } {
    return { state: this.state, number: this.number };
  }

  /** The pairing QR, only while pairing. */
  async qr(): Promise<{ qr: string; png: string | null } | null> {
    if (this.state !== "qr" || this.currentQr === null) {
      return null;
    }
    const qr = this.currentQr;
    let png: string | null = null;
    try {
      png = await this.renderQr(qr);
    } catch {
      png = null;
    }
    return { qr, png };
  }

  async start(): Promise<void> {
    this.stopped = false;
    this.restartPending = false;
    try {
      await this.opts.socket.start({
        onQr: (qr) => {
          this.state = "qr";
          this.currentQr = qr;
          this.number = null;
          // A QR means the connection to WhatsApp works: a close after it expires is not a failure
          // worth backing off for, or pairing would wait up to a minute between QR batches.
          this.attempts = 0;
        },
        onOpen: (number) => {
          this.state = "connected";
          this.number = number;
          this.currentQr = null;
          this.attempts = 0;
          this.log.info("whatsapp connected");
        },
        onClose: (info) => this.handleClose(info.loggedOut),
        onMessage: (m) => this.addMessage(m),
      });
    } catch {
      this.log.error("whatsapp socket failed to start");
      this.state = "disconnected";
      this.scheduleRestart();
    }
  }

  async stop(): Promise<void> {
    this.stopped = true;
    await this.opts.socket.stop();
  }

  async send(to: string, text: string): Promise<void> {
    const jid = toJid(to);
    if (jid === null) {
      throw new BridgeError("bad_recipient", "to must be a phone number or a WhatsApp JID");
    }
    if (text.trim() === "" || text.length > MAX_TEXT) {
      throw new BridgeError("bad_text", `text must be 1 to ${MAX_TEXT} characters`);
    }
    if (this.state !== "connected") {
      throw new BridgeError("not_connected", "whatsapp is not connected");
    }
    if (!this.limiter.tryAcquire()) {
      throw new BridgeError("rate_limited", "send rate limit reached", Math.ceil(this.limiter.retryAfterMs() / 1000));
    }
    try {
      await this.opts.socket.sendText(jid, text);
    } catch {
      this.log.error("whatsapp send failed");
      throw new BridgeError("send_failed", "message could not be sent");
    }
  }

  messages(q: MessageQuery): StoredMessage[] {
    return this.page(q).messages;
  }

  page(q: MessageQuery): MessagePage {
    let out = this.buffer;
    if (q.sinceMs !== undefined) {
      const since = q.sinceMs;
      // On the receive time: a message from the offline queue can arrive after a poll with an
      // older sent time, and must still be returned to an agent polling with since=<last poll>.
      out = out.filter((m) => Date.parse(m.received) >= since);
    }
    if (q.chat) {
      const chat = toJid(q.chat);
      if (chat === null) {
        throw new BridgeError("bad_recipient", "chat must be a phone number or a WhatsApp JID");
      }
      out = out.filter((m) => m.chat === chat);
    }
    const more = q.limit !== undefined && out.length > q.limit;
    let nextSince: string | undefined;
    if (more && q.limit !== undefined) {
      if (q.sinceMs !== undefined) {
        // Paging forward: the oldest first, so nothing between two polls is skipped. Receive
        // times are strictly increasing, so the next page starts one millisecond after this one.
        out = out.slice(0, q.limit);
        nextSince = new Date(Date.parse(out[out.length - 1]!.received) + 1).toISOString();
      } else {
        out = out.slice(out.length - q.limit);
      }
    }
    return { messages: out.map((m) => ({ ...m })), more, ...(nextSince ? { next_since: nextSince } : {}) };
  }

  /** Unlinks the device, forgets the session and the buffered messages, and starts pairing again. */
  async logout(): Promise<void> {
    this.restartPending = true; // the close event the unlink triggers must not schedule a second restart
    try {
      await this.opts.socket.logout();
    } catch {
      this.log.warn("remote unlink failed; clearing local session anyway");
    }
    try {
      await this.opts.socket.clearAuth();
    } catch {
      this.log.error("could not clear the local session");
    } finally {
      this.state = "disconnected";
      this.number = null;
      this.currentQr = null;
      this.buffer = [];
      this.seen.clear();
      this.restartPending = false;
      this.scheduleRestart();
    }
  }

  private handleClose(loggedOut: boolean): void {
    this.state = "disconnected";
    this.number = null;
    this.currentQr = null;
    if (this.stopped || this.restartPending) {
      return;
    }
    if (loggedOut) {
      this.log.warn("whatsapp session was unlinked; starting a new pairing");
      this.restartPending = true;
      void this.opts.socket
        .clearAuth()
        .catch(() => this.log.error("could not clear the local session"))
        .finally(() => {
          this.restartPending = false;
          this.scheduleRestart();
        });
      return;
    }
    this.scheduleRestart();
  }

  private scheduleRestart(): void {
    if (this.stopped || this.restartPending) {
      return;
    }
    this.restartPending = true;
    const delay = Math.min(BASE_DELAY_MS * 2 ** this.attempts, MAX_DELAY_MS);
    this.attempts++;
    const gen = ++this.restartGen;
    // A timer superseded by a later restart (logout while a reconnect was pending) does nothing,
    // so two sockets never share the auth directory.
    this.schedule(() => (gen === this.restartGen ? this.start() : undefined), delay);
  }

  /** The bridge clock, but always after the previous message, so receive times page cleanly. */
  private nextReceivedMs(): number {
    this.lastReceivedMs = Math.max(this.now(), this.lastReceivedMs + 1);
    return this.lastReceivedMs;
  }

  /**
   * An edit is credited to its original only when that original is buffered and came from the
   * same sender in the same chat: anyone in a group can name another member's message id, and
   * WhatsApp clients reject such edits. Otherwise it stays a plain message.
   */
  private validEdit(m: InboundMessage): boolean {
    if (!m.editOf) {
      return false;
    }
    const original = this.buffer.find((b) => b.id === m.editOf);
    return original !== undefined && original.chat === m.chat && original.sender === m.sender;
  }

  private addMessage(m: InboundMessage): void {
    if (this.seen.has(m.id)) {
      return;
    }
    this.seen.add(m.id);
    this.buffer.push({
      id: m.id,
      chat: m.chat,
      sender: m.sender,
      ...(m.senderName ? { sender_name: m.senderName } : {}),
      time: new Date(m.timestamp * 1000).toISOString(),
      received: new Date(this.nextReceivedMs()).toISOString(),
      text: m.text,
      ...(this.validEdit(m) ? { edit_of: m.editOf } : {}),
    });
    while (this.buffer.length > this.opts.bufferSize) {
      const dropped = this.buffer.shift();
      if (dropped) {
        this.seen.delete(dropped.id);
      }
    }
  }
}

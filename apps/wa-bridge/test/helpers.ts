import type { InboundMessage, SocketEvents, WaSocket } from "../src/socket.js";

export class FakeSocket implements WaSocket {
  events!: SocketEvents;
  starts = 0;
  sent: { jid: string; text: string }[] = [];
  loggedOut = false;
  stopped = 0;
  authCleared = 0;
  sendError: Error | null = null;
  logoutError: Error | null = null;
  startError: Error | null = null;
  clearAuthError: Error | null = null;

  async start(events: SocketEvents): Promise<void> {
    this.starts++;
    this.events = events;
    if (this.startError) {
      throw this.startError;
    }
  }
  async sendText(jid: string, text: string): Promise<void> {
    if (this.sendError) {
      throw this.sendError;
    }
    this.sent.push({ jid, text });
  }
  async logout(): Promise<void> {
    if (this.logoutError) {
      throw this.logoutError;
    }
    this.loggedOut = true;
  }
  async stop(): Promise<void> {
    this.stopped++;
  }
  async clearAuth(): Promise<void> {
    this.authCleared++;
    if (this.clearAuthError) {
      throw this.clearAuthError;
    }
  }
}

export function msg(over: Partial<InboundMessage> = {}): InboundMessage {
  return {
    id: "m1",
    chat: "31611111111@s.whatsapp.net",
    sender: "31611111111@s.whatsapp.net",
    timestamp: 1_700_000_000,
    text: "hallo",
    ...over,
  };
}

export const silentLog = { info: () => {}, warn: () => {}, error: () => {} };

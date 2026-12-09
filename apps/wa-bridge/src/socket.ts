// The seam between the bridge logic and the WhatsApp library. The real implementation
// (baileys-socket.ts) needs a live session; tests use a fake.

export interface InboundMessage {
  id: string;
  /** Chat JID, for example 31612345678@s.whatsapp.net or 1203...@g.us. */
  chat: string;
  /** Sender JID (differs from chat in groups). */
  sender: string;
  /** The name the sender set for themselves in WhatsApp (pushName); untrusted, may be absent. */
  senderName?: string;
  /** Unix time in seconds. */
  timestamp: number;
  text: string;
  /** Set when this message edits an earlier one: the id of that message. */
  editOf?: string;
}

export interface CloseInfo {
  /** True when the account unlinked this device; the stored session is no longer valid. */
  loggedOut: boolean;
}

export interface SocketEvents {
  onQr(qr: string): void;
  /** number is the linked phone number (digits only). */
  onOpen(number: string): void;
  onClose(info: CloseInfo): void;
  onMessage(message: InboundMessage): void;
}

export interface WaSocket {
  /** Opens a connection and keeps reporting through events until stop() or logout(). */
  start(events: SocketEvents): Promise<void>;
  sendText(jid: string, text: string): Promise<void>;
  /** Unlinks the device on the WhatsApp side. */
  logout(): Promise<void>;
  /** Drops the connection without unlinking. */
  stop(): Promise<void>;
  /** Deletes the persisted auth state (after logout or a rejected session). */
  clearAuth(): Promise<void>;
}

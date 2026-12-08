import { rm } from "node:fs/promises";
import makeWASocket, {
  DisconnectReason,
  fetchLatestBaileysVersion,
  useMultiFileAuthState,
  type WASocket,
} from "@whiskeysockets/baileys";
import { pino } from "pino";
import { toInbound } from "./inbound.js";
import type { SocketEvents, WaSocket } from "./socket.js";

/**
 * The real WhatsApp connection. Auth state lives in authDir (a mounted volume). Baileys'
 * own logger is silenced: it can print protocol payloads that include message content.
 */
export class BaileysSocket implements WaSocket {
  private sock: WASocket | null = null;

  constructor(private readonly authDir: string) {}

  async start(events: SocketEvents): Promise<void> {
    const { state, saveCreds } = await useMultiFileAuthState(this.authDir);
    const { version } = await fetchLatestBaileysVersion();
    const sock = makeWASocket({
      version,
      auth: state,
      logger: pino({ level: "silent" }),
      printQRInTerminal: false,
      markOnlineOnConnect: false,
      syncFullHistory: false,
    });
    const previous = this.sock;
    this.sock = sock;
    if (previous) {
      // Never two live sockets on one auth directory: the old one could overwrite the new creds.
      try {
        previous.end(undefined);
      } catch {
        // already closed
      }
    }
    sock.ev.on("creds.update", () => {
      if (this.sock === sock) {
        void saveCreds();
      }
    });
    sock.ev.on("connection.update", (u) => {
      if (this.sock !== sock) {
        return; // a stale socket
      }
      if (u.qr) {
        events.onQr(u.qr);
      }
      if (u.connection === "open") {
        const id = sock.user?.id ?? "";
        events.onOpen(id.split(":")[0]?.split("@")[0] ?? "");
      }
      if (u.connection === "close") {
        const code = (u.lastDisconnect?.error as { output?: { statusCode?: number } } | undefined)?.output?.statusCode;
        events.onClose({ loggedOut: code === DisconnectReason.loggedOut });
      }
    });
    sock.ev.on("messages.upsert", ({ messages, type }) => {
      if (this.sock !== sock) {
        return; // a stale socket
      }
      const now = Math.floor(Date.now() / 1000);
      for (const m of messages) {
        const msg = toInbound(m, type, now);
        if (msg) {
          events.onMessage(msg);
        }
      }
    });
  }

  async sendText(jid: string, text: string): Promise<void> {
    if (!this.sock) {
      throw new Error("not started");
    }
    await this.sock.sendMessage(jid, { text });
  }

  async logout(): Promise<void> {
    await this.sock?.logout();
  }

  async stop(): Promise<void> {
    const s = this.sock;
    this.sock = null;
    s?.end(undefined);
  }

  async clearAuth(): Promise<void> {
    this.sock = null;
    await rm(this.authDir, { recursive: true, force: true });
  }
}

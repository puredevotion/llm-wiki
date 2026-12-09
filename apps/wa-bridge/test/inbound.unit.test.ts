import { describe, expect, it } from "vitest";
import { MAX_APPEND_AGE_SECONDS, toInbound } from "../src/inbound.js";

const NOW = 1_800_000_000;

function msg(over: Record<string, unknown> = {}): Parameters<typeof toInbound>[0] {
  return {
    key: { remoteJid: "31612345678@s.whatsapp.net", id: "M1", fromMe: false },
    messageTimestamp: NOW - 60,
    message: { conversation: "hello" },
    ...over,
  } as Parameters<typeof toInbound>[0];
}

describe("toInbound", () => {
  it("accepts a live (notify) text message", () => {
    expect(toInbound(msg(), "notify", NOW)).toEqual({
      id: "M1",
      chat: "31612345678@s.whatsapp.net",
      sender: "31612345678@s.whatsapp.net",
      timestamp: NOW - 60,
      text: "hello",
    });
  });

  it("uses the chat as sender when Baileys gives an empty participant (direct chat)", () => {
    const m = msg({ key: { remoteJid: "31612345678@s.whatsapp.net", participant: "", id: "M1", fromMe: false } });
    expect(toInbound(m, "notify", NOW)?.sender).toBe("31612345678@s.whatsapp.net");
  });

  it("passes the sender's pushName on, trimmed and stripped of control characters", () => {
    const m = msg({ pushName: "  Jaap\u0000 de\nVries  " });
    expect(toInbound(m, "notify", NOW)?.senderName).toBe("Jaap de Vries");
    expect(toInbound(msg({ pushName: "   " }), "notify", NOW)).not.toHaveProperty("senderName");
    expect(toInbound(msg(), "notify", NOW)).not.toHaveProperty("senderName");
    expect(toInbound(msg({ pushName: "x".repeat(500) }), "notify", NOW)?.senderName).toHaveLength(100);
  });

  it("accepts messages delivered from the offline queue (append)", () => {
    // Baileys upserts messages that arrived while the bridge was offline with type "append"
    // and has already sent the delivery receipt, so WhatsApp never sends them again.
    expect(toInbound(msg(), "append", NOW)?.text).toBe("hello");
  });

  it("drops append messages older than the cutoff or without a timestamp", () => {
    expect(toInbound(msg({ messageTimestamp: NOW - MAX_APPEND_AGE_SECONDS - 1 }), "append", NOW)).toBeNull();
    expect(toInbound(msg({ messageTimestamp: undefined }), "append", NOW)).toBeNull();
    expect(toInbound(msg({ messageTimestamp: 0 }), "append", NOW)).toBeNull();
  });

  it("drops own messages, status broadcasts and non-text messages", () => {
    expect(toInbound(msg({ key: { remoteJid: "31612345678@s.whatsapp.net", id: "M1", fromMe: true } }), "notify", NOW)).toBeNull();
    expect(toInbound(msg({ key: { remoteJid: "status@broadcast", id: "M1" } }), "notify", NOW)).toBeNull();
    expect(toInbound(msg({ message: { imageMessage: {} } }), "notify", NOW)).toBeNull();
    expect(toInbound(msg({ key: { remoteJid: "31612345678@s.whatsapp.net" } }), "notify", NOW)).toBeNull();
  });

  it("ignores other upsert types", () => {
    expect(toInbound(msg(), "other" as "notify", NOW)).toBeNull();
  });

  it("unwraps disappearing, view-once and edited messages", () => {
    expect(toInbound(msg({ message: { ephemeralMessage: { message: { extendedTextMessage: { text: "secret" } } } } }), "notify", NOW)?.text).toBe("secret");
    expect(toInbound(msg({ message: { viewOnceMessageV2: { message: { conversation: "once" } } } }), "notify", NOW)?.text).toBe("once");
  });

  it("returns an edit's new text, marked as an edit of the original message", () => {
    const edit = msg({
      key: { remoteJid: "31612345678@s.whatsapp.net", id: "N", fromMe: false },
      message: { editedMessage: { message: { protocolMessage: { key: { id: "O" }, type: 14, editedMessage: { conversation: "meet at 5" } } } } },
    });
    expect(toInbound(edit, "notify", NOW)).toMatchObject({ id: "N", text: "meet at 5", editOf: "O" });
    const extended = msg({
      message: { protocolMessage: { key: { id: "O" }, type: 14, editedMessage: { extendedTextMessage: { text: "meet at 6" } } } },
    });
    expect(toInbound(extended, "notify", NOW)).toMatchObject({ text: "meet at 6", editOf: "O" });
    // Other protocol messages (revoke, ...) are not text.
    expect(toInbound(msg({ message: { protocolMessage: { key: { id: "O" }, type: 0 } } }), "notify", NOW)).toBeNull();
  });

  it("caps long texts at 4096 UTF-16 units and marks the cut", () => {
    const long = toInbound(msg({ message: { conversation: "\u6f22".repeat(65536) } }), "notify", NOW);
    expect(long?.text.endsWith(" [truncated]")).toBe(true);
    expect(long?.text.length).toBe(4096 + " [truncated]".length);
    // A surrogate pair is never split.
    const emoji = toInbound(msg({ message: { conversation: "a" + "\u{1F600}".repeat(3000) } }), "notify", NOW);
    expect(emoji?.text).not.toMatch(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])/);
    expect(toInbound(msg(), "notify", NOW)?.text).toBe("hello");
  });

  it("uses now when a live message has no timestamp", () => {
    expect(toInbound(msg({ messageTimestamp: undefined }), "notify", NOW)?.timestamp).toBe(NOW);
  });
});

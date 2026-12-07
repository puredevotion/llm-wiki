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

  it("uses now when a live message has no timestamp", () => {
    expect(toInbound(msg({ messageTimestamp: undefined }), "notify", NOW)?.timestamp).toBe(NOW);
  });
});

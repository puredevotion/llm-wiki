import { describe, expect, it, vi } from "vitest";
import { Bridge, BridgeError, toJid } from "../src/bridge.js";
import { addressOf } from "../src/inbound.js";
import { FakeSocket, msg, silentLog } from "./helpers.js";

function setup(opts: { max?: number; buffer?: number; now?: () => number } = {}) {
  const sock = new FakeSocket();
  const timers: { fn: () => void; ms: number }[] = [];
  const bridge = new Bridge({
    socket: sock,
    sendPerMinute: opts.max ?? 3,
    bufferSize: opts.buffer ?? 3,
    now: opts.now ?? (() => 1_000_000),
    schedule: (fn, ms) => {
      timers.push({ fn, ms });
    },
    renderQr: async (s) => `data:image/png;base64,${Buffer.from(s).toString("base64")}`,
    log: silentLog,
  });
  return { sock, bridge, timers };
}

describe("Bridge state", () => {
  it("starts disconnected and connects the socket", async () => {
    const { sock, bridge } = setup();
    expect(bridge.status()).toEqual({ state: "disconnected", number: null });
    await bridge.start();
    expect(sock.starts).toBe(1);
  });

  it("shows the QR only while pairing", async () => {
    const { sock, bridge } = setup();
    await bridge.start();
    expect(await bridge.qr()).toBeNull();
    sock.events.onQr("2@abc");
    expect(bridge.status().state).toBe("qr");
    const qr = await bridge.qr();
    expect(qr).toEqual({ qr: "2@abc", png: `data:image/png;base64,${Buffer.from("2@abc").toString("base64")}` });
    sock.events.onOpen("31699999999");
    expect(bridge.status()).toEqual({ state: "connected", number: "31699999999" });
    expect(await bridge.qr()).toBeNull();
  });

  it("falls back to the string when PNG rendering fails", async () => {
    const sock = new FakeSocket();
    const bridge = new Bridge({
      socket: sock, sendPerMinute: 1, bufferSize: 1, log: silentLog,
      renderQr: async () => { throw new Error("boom"); },
    });
    await bridge.start();
    sock.events.onQr("2@x");
    expect(await bridge.qr()).toEqual({ qr: "2@x", png: null });
  });

  it("reconnects after a drop and keeps the session", async () => {
    const { sock, bridge, timers } = setup();
    await bridge.start();
    sock.events.onOpen("316");
    sock.events.onClose({ loggedOut: false });
    expect(bridge.status()).toEqual({ state: "disconnected", number: null });
    expect(timers).toHaveLength(1);
    await timers[0]!.fn();
    expect(sock.starts).toBe(2);
    expect(sock.authCleared).toBe(0);
  });

  it("backs off exponentially, resets after a successful open and caps the delay", async () => {
    const { sock, bridge, timers } = setup();
    await bridge.start();
    for (let i = 0; i < 12; i++) {
      sock.events.onClose({ loggedOut: false });
      await timers[timers.length - 1]!.fn();
    }
    const delays = timers.map((t) => t.ms);
    expect(delays[0]).toBe(2000);
    expect(delays[1]).toBe(4000);
    expect(Math.max(...delays)).toBe(60000);
    sock.events.onOpen("316");
    sock.events.onClose({ loggedOut: false });
    expect(timers[timers.length - 1]!.ms).toBe(2000);
  });

  it("keeps the restart delay short while pairing: a QR means the connection works", async () => {
    const { sock, bridge, timers } = setup();
    await bridge.start();
    for (let i = 0; i < 6; i++) {
      sock.events.onQr(`qr${i}`);
      sock.events.onClose({ loggedOut: false });
      await timers[timers.length - 1]!.fn();
    }
    expect(timers.map((t) => t.ms)).toEqual([2000, 2000, 2000, 2000, 2000, 2000]);
  });

  it("clears auth and restarts for a new QR after being logged out remotely", async () => {
    const { sock, bridge, timers } = setup();
    await bridge.start();
    sock.events.onOpen("316");
    sock.events.onClose({ loggedOut: true });
    await vi.waitFor(() => expect(timers).toHaveLength(1));
    expect(sock.authCleared).toBe(1);
    expect(bridge.status().state).toBe("disconnected");
  });

  it("retries when starting the socket fails", async () => {
    const { sock, bridge, timers } = setup();
    sock.startError = new Error("net down");
    await bridge.start();
    expect(timers).toHaveLength(1);
    sock.startError = null;
    await timers[0]!.fn();
    expect(sock.starts).toBe(2);
  });

  it("does not reconnect after stop", async () => {
    const { sock, bridge, timers } = setup();
    await bridge.start();
    await bridge.stop();
    sock.events.onClose({ loggedOut: false });
    expect(timers).toHaveLength(0);
    expect(sock.stopped).toBe(1);
  });
});

describe("Bridge send", () => {
  async function connected(opts?: Parameters<typeof setup>[0]) {
    const s = setup(opts);
    await s.bridge.start();
    s.sock.events.onOpen("316");
    return s;
  }

  it("normalises numbers to JIDs", async () => {
    const { sock, bridge } = await connected();
    await bridge.send("+31 6 1234-5678", "hoi");
    await bridge.send("31611111111@s.whatsapp.net", "hoi2");
    await bridge.send("120363000000000000@g.us", "groep");
    expect(sock.sent.map((s) => s.jid)).toEqual([
      "31612345678@s.whatsapp.net",
      "31611111111@s.whatsapp.net",
      "120363000000000000@g.us",
    ]);
  });

  it.each([["", "bad_recipient"], ["abc", "bad_recipient"], ["12", "bad_recipient"], ["1234567890123456", "bad_recipient"], ["x@evil.com", "bad_recipient"]])(
    "rejects recipient %j",
    async (to, code) => {
      const { bridge } = await connected();
      await expect(bridge.send(to, "hi")).rejects.toMatchObject({ code });
    },
  );

  it("rejects empty and oversized text", async () => {
    const { bridge } = await connected();
    await expect(bridge.send("31611111111", "  ")).rejects.toMatchObject({ code: "bad_text" });
    await expect(bridge.send("31611111111", "x".repeat(4097))).rejects.toMatchObject({ code: "bad_text" });
  });

  it("refuses to send while not connected", async () => {
    const { bridge } = setup();
    await bridge.start();
    await expect(bridge.send("31611111111", "hi")).rejects.toMatchObject({ code: "not_connected" });
  });

  it("rate limits and reports retry-after", async () => {
    let t = 1_000_000;
    const { bridge, sock } = await connected({ max: 2, now: () => t });
    await bridge.send("31611111111", "1");
    await bridge.send("31611111111", "2");
    const err = (await bridge.send("31611111111", "3").catch((e: unknown) => e)) as BridgeError;
    expect(err).toBeInstanceOf(BridgeError);
    expect(err.code).toBe("rate_limited");
    expect(err.retryAfterSeconds).toBe(60);
    expect(sock.sent).toHaveLength(2);
    t += 60_001;
    await bridge.send("31611111111", "4");
    expect(sock.sent).toHaveLength(3);
  });

  it("does not leak the library error", async () => {
    const { bridge, sock } = await connected();
    sock.sendError = new Error("secret detail 31611111111");
    const err = (await bridge.send("31611111111", "hi").catch((e: unknown) => e)) as BridgeError;
    expect(err.code).toBe("send_failed");
    expect(err.message).not.toContain("secret");
  });
});

describe("Bridge messages", () => {
  it("buffers inbound messages, bounded, oldest dropped", async () => {
    const { sock, bridge } = setup({ buffer: 3 });
    await bridge.start();
    for (let i = 1; i <= 5; i++) {
      sock.events.onMessage(msg({ id: `m${i}`, timestamp: 1_700_000_000 + i }));
    }
    const out = bridge.messages({});
    expect(out.map((m) => m.id)).toEqual(["m3", "m4", "m5"]);
    expect(out[0]).toMatchObject({ chat: "31611111111@s.whatsapp.net", text: "hallo", time: new Date((1_700_000_000 + 3) * 1000).toISOString() });
  });

  it("filters by since and chat and limits", async () => {
    let now = 100_000;
    const { sock, bridge } = setup({ buffer: 10, now: () => now });
    await bridge.start();
    sock.events.onMessage(msg({ id: "a", timestamp: 100, chat: "31612345678@s.whatsapp.net" }));
    now = 200_000;
    sock.events.onMessage(msg({ id: "b", timestamp: 200, chat: "31699999999@s.whatsapp.net" }));
    now = 300_000;
    sock.events.onMessage(msg({ id: "c", timestamp: 300, chat: "31612345678@s.whatsapp.net" }));
    expect(bridge.messages({ sinceMs: 200_000 }).map((m) => m.id)).toEqual(["b", "c"]);
    expect(bridge.messages({ chat: "31612345678@s.whatsapp.net" }).map((m) => m.id)).toEqual(["a", "c"]);
    expect(bridge.messages({ chat: "31612345678" }).map((m) => m.id)).toEqual(["a", "c"]);
    // Every format the tool advertises matches.
    expect(bridge.messages({ chat: "+31612345678" }).map((m) => m.id)).toEqual(["a", "c"]);
    expect(bridge.messages({ chat: "+31 6 1234-5678" }).map((m) => m.id)).toEqual(["a", "c"]);
    expect(bridge.messages({ limit: 1 }).map((m) => m.id)).toEqual(["c"]);
  });

  it("filters since on the time the bridge received a message, so late offline deliveries are not skipped", async () => {
    const T0 = 1_800_000_000_000;
    let now = T0;
    const { sock, bridge } = setup({ buffer: 10, now: () => now });
    await bridge.start();
    sock.events.onMessage(msg({ id: "live", timestamp: T0 / 1000 }));
    expect(bridge.messages({ sinceMs: T0 }).map((m) => m.id)).toEqual(["live"]);
    // Sent 30 s before the last poll, delivered from the offline queue a minute after it.
    now = T0 + 60_000;
    sock.events.onMessage(msg({ id: "late", timestamp: (T0 - 30_000) / 1000 }));
    const out = bridge.messages({ sinceMs: T0 + 1 });
    expect(out.map((m) => m.id)).toEqual(["late"]);
    expect(out[0]).toMatchObject({ time: new Date(T0 - 30_000).toISOString(), received: new Date(T0 + 60_000).toISOString() });
  });

  it("pages by since: the oldest messages first, with more and next_since, so none are skipped", async () => {
    const T0 = 1_800_000_000_000;
    const { sock, bridge } = setup({ buffer: 500, now: () => T0 }); // a burst in one millisecond
    await bridge.start();
    for (let i = 0; i < 120; i++) {
      sock.events.onMessage(msg({ id: `m${i}`, timestamp: T0 / 1000 }));
    }
    const seen: string[] = [];
    let since = T0;
    for (let round = 0; round < 10; round++) {
      const page = bridge.page({ sinceMs: since, limit: 50 });
      seen.push(...page.messages.map((m) => m.id));
      if (!page.more) {
        expect(page.next_since).toBeUndefined();
        break;
      }
      expect(page.next_since).toBeDefined();
      since = Date.parse(page.next_since as string);
    }
    expect(seen).toEqual(Array.from({ length: 120 }, (_, i) => `m${i}`));
    // Without since the newest are kept and the cut is reported.
    const recent = bridge.page({ limit: 50 });
    expect(recent.messages[0]?.id).toBe("m70");
    expect(recent.more).toBe(true);
    expect(bridge.page({ limit: 500 }).more).toBe(false);
  });

  it("keeps the edit marker of an edited message", async () => {
    const { sock, bridge } = setup({ buffer: 10 });
    await bridge.start();
    sock.events.onMessage(msg({ id: "o", text: "meet at 4" }));
    sock.events.onMessage(msg({ id: "n", text: "meet at 5", editOf: "o" }));
    expect(bridge.messages({})[1]).toMatchObject({ id: "n", text: "meet at 5", edit_of: "o" });
  });

  it("stores the sender name next to the message", async () => {
    const { sock, bridge } = setup({ buffer: 10 });
    await bridge.start();
    sock.events.onMessage(msg({ id: "n1", senderName: "Jaap" }));
    sock.events.onMessage(msg({ id: "n2" }));
    const out = bridge.messages({});
    expect(out.find((m) => m.id === "n1")?.sender_name).toBe("Jaap");
    expect(out.find((m) => m.id === "n2")).not.toHaveProperty("sender_name");
  });

  it("drops the edit marker unless the original is from the same sender in the same chat", async () => {
    const group = "120363000000000000@g.us";
    const { sock, bridge } = setup({ buffer: 10 });
    await bridge.start();
    sock.events.onMessage(msg({ id: "alice", chat: group, sender: "31611111111@s.whatsapp.net", text: "meet at 4" }));
    // Another member names Alice's message: WhatsApp would reject that edit, so it is a plain message.
    sock.events.onMessage(msg({ id: "forged", chat: group, sender: "31699999999@s.whatsapp.net", text: "cancelled", editOf: "alice" }));
    // Same sender, other chat.
    sock.events.onMessage(msg({ id: "other", sender: "31611111111@s.whatsapp.net", text: "x", editOf: "alice" }));
    // Original not buffered: cannot be checked.
    sock.events.onMessage(msg({ id: "unknown", text: "y", editOf: "gone" }));
    for (const m of bridge.messages({}).slice(1)) {
      expect(m.edit_of).toBeUndefined();
    }
  });

  it("rejects a chat filter that is not a number or JID", async () => {
    const { bridge } = setup();
    await bridge.start();
    expect(() => bridge.messages({ chat: "nope" })).toThrow(BridgeError);
  });

  it("ignores duplicate ids", async () => {
    const { sock, bridge } = setup();
    await bridge.start();
    sock.events.onMessage(msg());
    sock.events.onMessage(msg());
    expect(bridge.messages({})).toHaveLength(1);
  });
});

describe("Bridge LID addressing", () => {
  it("accepts LID JIDs as recipients", () => {
    expect(toJid("123456789012345@lid")).toBe("123456789012345@lid");
    expect(toJid("x@lid")).toBeNull();
  });

  it("rejects national-format numbers, which are not valid WhatsApp ids", () => {
    expect(toJid("0612345678")).toBeNull();
    expect(toJid("+0612345678")).toBeNull();
    expect(toJid("0612345678@s.whatsapp.net")).toBeNull();
    expect(toJid("+31 6 1234 5678")).toBe("31612345678@s.whatsapp.net");
  });

  it("rejects numbers padded with non-ASCII spaces, which could hide digits from the approver", () => {
    expect(toJid("+31 6 1234 567\u2003\u2003\u20038")).toBeNull();
    expect(toJid("+31\u00a0612345678")).toBeNull();
    expect(toJid("+31 (6) 1234-5678")).toBe("31612345678@s.whatsapp.net");
  });

  it("can reply to a chat it read that is addressed by LID", async () => {
    const { sock, bridge } = setup({ buffer: 10 });
    await bridge.start();
    sock.events.onOpen("316");
    sock.events.onMessage(msg({ id: "m1", chat: "123456789012345@lid", sender: "123456789012345@lid" }));
    const [m] = bridge.messages({});
    await bridge.send(m!.chat, "reply");
    expect(sock.sent).toEqual([{ jid: "123456789012345@lid", text: "reply" }]);
  });

  it("prefers the phone-number JID Baileys gives next to a LID", () => {
    expect(addressOf({ remoteJid: "123456789012345@lid", remoteJidAlt: "31612345678@s.whatsapp.net" })).toEqual({
      chat: "31612345678@s.whatsapp.net",
      sender: "31612345678@s.whatsapp.net",
    });
    expect(
      addressOf({ remoteJid: "120363000000000000@g.us", participant: "123456789012345@lid", participantAlt: "31612345678:3@s.whatsapp.net" }),
    ).toEqual({ chat: "120363000000000000@g.us", sender: "31612345678@s.whatsapp.net" });
    // No phone number known: the LID stays, which can be replied to.
    expect(addressOf({ remoteJid: "123456789012345@lid" })).toEqual({ chat: "123456789012345@lid", sender: "123456789012345@lid" });
    expect(addressOf({ remoteJid: "31611111111@s.whatsapp.net" })).toEqual({
      chat: "31611111111@s.whatsapp.net",
      sender: "31611111111@s.whatsapp.net",
    });
    expect(addressOf({ remoteJid: null })).toBeNull();
  });
});

describe("Bridge logout", () => {
  it("unlinks, clears auth and restarts pairing", async () => {
    const { sock, bridge, timers } = setup();
    await bridge.start();
    sock.events.onOpen("316");
    sock.events.onMessage(msg());
    await bridge.logout();
    expect(sock.loggedOut).toBe(true);
    expect(sock.authCleared).toBe(1);
    expect(bridge.status()).toEqual({ state: "disconnected", number: null });
    expect(bridge.messages({})).toHaveLength(0);
    expect(timers).toHaveLength(1);
  });

  it("resets and restarts even when clearing the local session fails", async () => {
    const { sock, bridge, timers } = setup();
    await bridge.start();
    sock.events.onOpen("31600000000");
    sock.clearAuthError = new Error("EACCES");
    await bridge.logout();
    expect(bridge.status()).toEqual({ state: "disconnected", number: null });
    expect(timers).toHaveLength(1);
  });

  it("restarts after a remote logout even when clearing the session fails", async () => {
    const { sock, bridge, timers } = setup();
    await bridge.start();
    sock.events.onOpen("316");
    sock.clearAuthError = new Error("EACCES");
    sock.events.onClose({ loggedOut: true });
    await vi.waitFor(() => expect(timers).toHaveLength(1));
  });

  it("starts the socket once when logout runs while a reconnect is pending", async () => {
    const { sock, bridge, timers } = setup();
    await bridge.start();
    sock.events.onClose({ loggedOut: false }); // dropped: a backoff restart is scheduled
    await bridge.logout();
    for (const t of timers) await t.fn();
    expect(sock.starts).toBe(2); // the first start and one restart, never two sockets at once
  });

  it("still clears local auth when the remote unlink fails", async () => {
    const { sock, bridge } = setup();
    await bridge.start();
    sock.logoutError = new Error("offline");
    await bridge.logout();
    expect(sock.authCleared).toBe(1);
  });
});

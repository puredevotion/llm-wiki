import { describe, expect, it, vi } from "vitest";
import { Bridge, BridgeError } from "../src/bridge.js";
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

  it("clears auth and restarts for a new QR after being logged out remotely", async () => {
    const { sock, bridge, timers } = setup();
    await bridge.start();
    sock.events.onOpen("316");
    sock.events.onClose({ loggedOut: true });
    await vi.waitFor(() => expect(sock.authCleared).toBe(1));
    expect(bridge.status().state).toBe("disconnected");
    expect(timers).toHaveLength(1);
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
    const { sock, bridge } = setup({ buffer: 10 });
    await bridge.start();
    sock.events.onMessage(msg({ id: "a", timestamp: 100, chat: "1@s.whatsapp.net" }));
    sock.events.onMessage(msg({ id: "b", timestamp: 200, chat: "2@s.whatsapp.net" }));
    sock.events.onMessage(msg({ id: "c", timestamp: 300, chat: "1@s.whatsapp.net" }));
    expect(bridge.messages({ sinceMs: 200_000 }).map((m) => m.id)).toEqual(["b", "c"]);
    expect(bridge.messages({ chat: "1@s.whatsapp.net" }).map((m) => m.id)).toEqual(["a", "c"]);
    expect(bridge.messages({ chat: "1" }).map((m) => m.id)).toEqual(["a", "c"]);
    expect(bridge.messages({ limit: 1 }).map((m) => m.id)).toEqual(["c"]);
  });

  it("ignores duplicate ids", async () => {
    const { sock, bridge } = setup();
    await bridge.start();
    sock.events.onMessage(msg());
    sock.events.onMessage(msg());
    expect(bridge.messages({})).toHaveLength(1);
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

  it("still clears local auth when the remote unlink fails", async () => {
    const { sock, bridge } = setup();
    await bridge.start();
    sock.logoutError = new Error("offline");
    await bridge.logout();
    expect(sock.authCleared).toBe(1);
  });
});

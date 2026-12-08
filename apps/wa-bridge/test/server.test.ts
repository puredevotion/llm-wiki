import type { AddressInfo } from "node:net";
import type { Server } from "node:http";
import { afterEach, describe, expect, it } from "vitest";
import { Bridge } from "../src/bridge.js";
import { createServer } from "../src/server.js";
import { FakeSocket, msg, silentLog } from "./helpers.js";

const TOKEN = "t".repeat(32);
let server: Server | undefined;

afterEach(() => {
  server?.close();
  server = undefined;
});

async function boot(max = 2, now: () => number = Date.now) {
  const sock = new FakeSocket();
  const lines: string[] = [];
  const bridge = new Bridge({
    socket: sock, sendPerMinute: max, bufferSize: 10, log: silentLog, now,
    schedule: () => {},
    renderQr: async () => "data:image/png;base64,AAAA",
  });
  await bridge.start();
  server = createServer({ bridge, token: TOKEN, log: { ...silentLog, info: (m, f) => lines.push(m + JSON.stringify(f ?? {})) } });
  await new Promise<void>((r) => server!.listen(0, "127.0.0.1", r));
  const base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  const call = (method: string, path: string, body?: unknown, token: string | null = TOKEN, raw?: string) =>
    fetch(base + path, {
      method,
      headers: { ...(token ? { Authorization: `Bearer ${token}` } : {}), ...(body !== undefined || raw ? { "Content-Type": "application/json" } : {}) },
      body: raw ?? (body === undefined ? undefined : JSON.stringify(body)),
    });
  return { sock, bridge, call, lines };
}

describe("auth", () => {
  it("rejects missing and wrong tokens on every route", async () => {
    const { call } = await boot();
    for (const [m, p] of [["GET", "/status"], ["GET", "/qr"], ["POST", "/send"], ["GET", "/messages"], ["POST", "/logout"]] as const) {
      expect((await call(m, p, undefined, null)).status).toBe(401);
      const wrong = await call(m, p, undefined, "x".repeat(32));
      expect(wrong.status).toBe(401);
      expect(wrong.headers.get("www-authenticate")).toContain("Bearer");
      expect((await call(m, p, undefined, "short")).status).toBe(401);
    }
  });
});

describe("GET /status and /qr", () => {
  it("reports state and number", async () => {
    const { call, sock } = await boot();
    expect(await (await call("GET", "/status")).json()).toEqual({ state: "disconnected", number: null });
    sock.events.onOpen("31699999999");
    expect(await (await call("GET", "/status")).json()).toEqual({ state: "connected", number: "31699999999" });
  });

  it("serves the QR only while pairing, never cached", async () => {
    const { call, sock } = await boot();
    const none = await call("GET", "/qr");
    expect(none.status).toBe(404);
    sock.events.onQr("2@abc");
    const r = await call("GET", "/qr");
    expect(r.status).toBe(200);
    expect(r.headers.get("cache-control")).toBe("no-store");
    expect(await r.json()).toEqual({ qr: "2@abc", png: "data:image/png;base64,AAAA" });
    sock.events.onOpen("316");
    expect((await call("GET", "/qr")).status).toBe(404);
  });
});

describe("POST /send", () => {
  it("sends and validates", async () => {
    const { call, sock } = await boot();
    expect((await call("POST", "/send", { to: "31611111111", text: "hi" })).status).toBe(409);
    sock.events.onOpen("316");
    const ok = await call("POST", "/send", { to: "31611111111", text: "hi" });
    expect(ok.status).toBe(200);
    expect(await ok.json()).toEqual({ ok: true });
    expect(sock.sent).toEqual([{ jid: "31611111111@s.whatsapp.net", text: "hi" }]);
    expect((await call("POST", "/send", { to: "nope", text: "hi" })).status).toBe(400);
    expect((await call("POST", "/send", { to: "31611111111", text: "" })).status).toBe(400);
    expect((await call("POST", "/send", { to: 5, text: "hi" })).status).toBe(400);
    expect((await call("POST", "/send", undefined, TOKEN, "{not json")).status).toBe(400);
    expect((await call("POST", "/send", undefined, TOKEN, "[]")).status).toBe(400);
  });

  it("returns 429 with Retry-After when rate limited", async () => {
    const { call, sock } = await boot(1);
    sock.events.onOpen("316");
    expect((await call("POST", "/send", { to: "31611111111", text: "1" })).status).toBe(200);
    const r = await call("POST", "/send", { to: "31611111111", text: "2" });
    expect(r.status).toBe(429);
    expect(Number(r.headers.get("retry-after"))).toBeGreaterThan(0);
  });

  it("maps send failures to 502 without detail", async () => {
    const { call, sock } = await boot();
    sock.events.onOpen("316");
    sock.sendError = new Error("internal secret");
    const r = await call("POST", "/send", { to: "31611111111", text: "hi" });
    expect(r.status).toBe(502);
    expect(await r.text()).not.toContain("secret");
  });

  it("accepts the longest valid text even when the Go client escapes every character", async () => {
    const { call, sock } = await boot();
    sock.events.onOpen("316");
    // Go's json.Marshal writes "<" as the 6-byte \u003c: 4096 of them are ~24.6 KB.
    const raw = `{"to":"31611111111","text":"${"\\u003c".repeat(4096)}"}`;
    const r = await call("POST", "/send", undefined, undefined, raw);
    expect(r.status).toBe(200);
  });

  it("rejects oversized bodies", async () => {
    const { call } = await boot();
    const r = await call("POST", "/send", { to: "31611111111", text: "x".repeat(40_000) });
    expect(r.status).toBe(413);
  });
});

describe("GET /messages", () => {
  it("returns buffered messages with filters", async () => {
    // since filters on the bridge's receive time.
    let now = 100_000;
    const { call, sock } = await boot(2, () => now);
    sock.events.onMessage(msg({ id: "a", timestamp: 100, chat: "31612345678@s.whatsapp.net" }));
    now = 200_000;
    sock.events.onMessage(msg({ id: "b", timestamp: 200, chat: "31699999999@s.whatsapp.net" }));
    const all = (await (await call("GET", "/messages")).json()) as { messages: { id: string }[] };
    expect(all.messages.map((m) => m.id)).toEqual(["a", "b"]);
    const since = (await (await call("GET", `/messages?since=${encodeURIComponent(new Date(150_000).toISOString())}`)).json()) as { messages: { id: string }[] };
    expect(since.messages.map((m) => m.id)).toEqual(["b"]);
    const epoch = (await (await call("GET", "/messages?since=150")).json()) as { messages: { id: string }[] };
    expect(epoch.messages.map((m) => m.id)).toEqual(["b"]);
    const chat = (await (await call("GET", "/messages?chat=31612345678@s.whatsapp.net&limit=5")).json()) as { messages: { id: string }[] };
    expect(chat.messages.map((m) => m.id)).toEqual(["a"]);
    const plus = (await (await call("GET", `/messages?chat=${encodeURIComponent("+31612345678")}`)).json()) as { messages: { id: string }[] };
    expect(plus.messages.map((m) => m.id)).toEqual(["a"]);
    const page = (await (await call("GET", "/messages?since=50&limit=1")).json()) as { messages: { id: string }[]; more: boolean; next_since?: string };
    expect(page.messages.map((m) => m.id)).toEqual(["a"]);
    expect(page.more).toBe(true);
    expect(Date.parse(page.next_since as string)).toBe(100_001);
    expect((await call("GET", "/messages?chat=nope")).status).toBe(400);
    expect((await call("GET", "/messages?since=yesterday")).status).toBe(400);
    expect((await call("GET", "/messages?limit=0")).status).toBe(400);
  });
});

describe("POST /logout and misc", () => {
  it("logs out", async () => {
    const { call, sock } = await boot();
    sock.events.onOpen("316");
    const r = await call("POST", "/logout");
    expect(r.status).toBe(200);
    expect(sock.loggedOut).toBe(true);
  });

  it("404s unknown paths and 405s wrong methods", async () => {
    const { call } = await boot();
    expect((await call("GET", "/nope")).status).toBe(404);
    expect((await call("DELETE", "/status")).status).toBe(405);
  });

  it("never logs bodies, recipients or the token", async () => {
    const { call, sock, lines } = await boot();
    sock.events.onOpen("316");
    await call("POST", "/send", { to: "31611111111", text: "TOPSECRETBODY" });
    const logged = lines.join("\n");
    expect(logged).toContain("/send");
    expect(logged).not.toContain("TOPSECRETBODY");
    expect(logged).not.toContain("31611111111");
    expect(logged).not.toContain(TOKEN);
  });
});

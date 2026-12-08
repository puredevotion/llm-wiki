import { describe, expect, it } from "vitest";
import { loadConfig } from "../src/config.js";
import { RateLimiter } from "../src/rate-limiter.js";

describe("loadConfig", () => {
  const good = { WA_BRIDGE_TOKEN: "a".repeat(24) };

  it("applies safe defaults", () => {
    expect(loadConfig(good)).toEqual({
      token: "a".repeat(24), host: "127.0.0.1", port: 8787, authDir: "/data/auth", sendPerMinute: 6, bufferSize: 500,
    });
  });

  it("requires a long token", () => {
    expect(() => loadConfig({})).toThrow(/WA_BRIDGE_TOKEN/);
    expect(() => loadConfig({ WA_BRIDGE_TOKEN: "short" })).toThrow(/WA_BRIDGE_TOKEN/);
  });

  it("trims the token, as the backend trims the value it sends (a Secret made from a file ends in a newline)", () => {
    expect(loadConfig({ WA_BRIDGE_TOKEN: "a".repeat(30) + "\n" }).token).toBe("a".repeat(30));
    expect(() => loadConfig({ WA_BRIDGE_TOKEN: " " + "a".repeat(22) + "\n" })).toThrow(/WA_BRIDGE_TOKEN/);
  });

  it("reads overrides and validates numbers", () => {
    const c = loadConfig({ ...good, WA_BRIDGE_HOST: "0.0.0.0", WA_BRIDGE_PORT: "9000", WA_AUTH_DIR: "/x", WA_SEND_PER_MINUTE: "2", WA_BUFFER_SIZE: "10" });
    expect(c).toMatchObject({ host: "0.0.0.0", port: 9000, authDir: "/x", sendPerMinute: 2, bufferSize: 10 });
    expect(() => loadConfig({ ...good, WA_BRIDGE_PORT: "0" })).toThrow(/WA_BRIDGE_PORT/);
    expect(() => loadConfig({ ...good, WA_SEND_PER_MINUTE: "abc" })).toThrow(/WA_SEND_PER_MINUTE/);
  });
});

describe("RateLimiter", () => {
  it("slides the window", () => {
    let t = 0;
    const l = new RateLimiter(2, 1000, () => t);
    expect(l.retryAfterMs()).toBe(0);
    expect(l.tryAcquire()).toBe(true);
    t = 100;
    expect(l.tryAcquire()).toBe(true);
    expect(l.tryAcquire()).toBe(false);
    expect(l.retryAfterMs()).toBe(900);
    t = 1000;
    expect(l.tryAcquire()).toBe(true);
    expect(l.tryAcquire()).toBe(false);
  });
});

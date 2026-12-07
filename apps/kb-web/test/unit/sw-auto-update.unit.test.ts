import { describe, expect, it, vi } from "vitest";
import { UPDATE_CHECK_MS, wireAutoUpdate } from "../../src/lib/swUpdate";

function setup(options: { hadController: boolean; now?: number }) {
  let now = options.now ?? 1_000_000;
  const swTarget = new EventTarget();
  const docTarget = new EventTarget();
  let visibility = "visible";
  const registration = { update: vi.fn<() => Promise<void>>().mockResolvedValue(undefined) };
  const reload = vi.fn<() => void>();
  const timers: Array<() => void> = [];
  const store = new Map<string, string>();
  const storage = {
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => void store.set(k, v),
  };
  wireAutoUpdate({
    registration,
    serviceWorker: Object.assign(swTarget, { controller: options.hadController ? {} : null }),
    document: Object.assign(docTarget, {
      get visibilityState() {
        return visibility;
      },
    }),
    reload,
    now: () => now,
    storage,
    setInterval: (fn) => void timers.push(fn),
  });
  return {
    registration,
    reload,
    timers,
    takeover: () => swTarget.dispatchEvent(new Event("controllerchange")),
    show: () => docTarget.dispatchEvent(new Event("visibilitychange")),
    hide: () => {
      visibility = "hidden";
    },
    unhide: () => {
      visibility = "visible";
    },
    advance: (ms: number) => {
      now += ms;
    },
  };
}

describe("automatic service worker update", () => {
  it("reloads once when a new worker takes over a page that already had one", () => {
    const s = setup({ hadController: true });
    s.takeover();
    expect(s.reload).toHaveBeenCalledTimes(1);
  });

  it("does not reload on the very first install (no previous controller)", () => {
    const s = setup({ hadController: false });
    s.takeover();
    expect(s.reload).not.toHaveBeenCalled();
  });

  it("cannot reload-loop: a second takeover within the guard window is ignored", () => {
    const s = setup({ hadController: true });
    s.takeover();
    s.advance(2_000);
    s.takeover();
    expect(s.reload).toHaveBeenCalledTimes(1);
    s.advance(60_000);
    s.takeover();
    expect(s.reload).toHaveBeenCalledTimes(2);
  });

  it("checks for a new version on a timer", () => {
    const s = setup({ hadController: true });
    expect(s.timers).toHaveLength(1);
    s.timers[0]?.();
    expect(s.registration.update).toHaveBeenCalledTimes(1);
    expect(UPDATE_CHECK_MS).toBeLessThanOrEqual(30 * 60_000);
  });

  it("checks when the app comes back to the foreground, but not too often", () => {
    const s = setup({ hadController: true });
    s.show(); // the page was only just loaded: nothing to check yet
    expect(s.registration.update).not.toHaveBeenCalled();
    s.advance(120_000);
    s.show();
    expect(s.registration.update).toHaveBeenCalledTimes(1);
    s.advance(5_000);
    s.show();
    expect(s.registration.update).toHaveBeenCalledTimes(1);
    s.advance(120_000);
    s.show();
    expect(s.registration.update).toHaveBeenCalledTimes(2);
  });

  it("does not check while hidden, and swallows a failed check (offline)", async () => {
    const s = setup({ hadController: true });
    s.hide();
    s.show();
    expect(s.registration.update).not.toHaveBeenCalled();
    s.unhide();
    s.registration.update.mockRejectedValueOnce(new Error("offline"));
    s.advance(120_000);
    s.show();
    await Promise.resolve();
    expect(s.registration.update).toHaveBeenCalledTimes(1);
  });
});

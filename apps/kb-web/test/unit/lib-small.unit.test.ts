import { describe, expect, it, vi } from "vitest";
import { createAuthStore } from "../../src/lib/auth";
import { hrefFor, parseHash, sectionOf } from "../../src/lib/router";
import { parseThemePref, resolveTheme } from "../../src/lib/themePref";
import {
  CLEAR_API_CACHE,
  OFFLINE_READ_PATHS,
  isCacheableApiResponse,
  isCacheableAsset,
  isOfflineRead,
  leftToNetwork,
} from "../../src/lib/swCache";
import { webManifest } from "../../src/webManifest";
import { palettes } from "../../src/ui/palette";
import { memoryStorage } from "../support/harness";
import { readFileSync } from "node:fs";
import { join } from "node:path";

const VALUE = "stored-value";
const res = (status: number, type: string) => ({
  status,
  headers: new Headers({ "Content-Type": type }),
});

describe("auth store", () => {
  it("keeps the token in memory by default and never writes it", () => {
    const storage = memoryStorage();
    const setItem = vi.spyOn(storage, "setItem");
    const store = createAuthStore(storage);
    store.set(VALUE, false);
    expect(store.get()).toEqual({ token: VALUE, persisted: false });
    expect(setItem).not.toHaveBeenCalled();
    expect(storage.getItem("kb.token")).toBeNull();
  });

  it("persists only on opt-in, restores it, and clears both", () => {
    const storage = memoryStorage();
    const store = createAuthStore(storage);
    store.set(VALUE, true);
    expect(storage.getItem("kb.token")).toBe(VALUE);
    expect(createAuthStore(storage).get()).toEqual({ token: VALUE, persisted: true });
    store.set("other", false);
    expect(storage.getItem("kb.token")).toBeNull();
    store.set("again", true);
    store.clear();
    expect(storage.getItem("kb.token")).toBeNull();
    expect(store.get().token).toBeUndefined();
  });

  it("notifies subscribers until they unsubscribe", () => {
    const store = createAuthStore(undefined);
    const listener = vi.fn<() => void>();
    const off = store.subscribe(listener);
    store.set("t", true);
    off();
    store.clear();
    expect(listener).toHaveBeenCalledTimes(1);
  });

  it("survives blocked storage", () => {
    const blocked: Storage = {
      ...memoryStorage(),
      getItem: () => {
        throw new Error("blocked");
      },
      setItem: () => {
        throw new Error("blocked");
      },
      removeItem: () => {
        throw new Error("blocked");
      },
    };
    const store = createAuthStore(blocked);
    store.set("t", true);
    expect(store.get().token).toBe("t");
    store.clear();
    expect(store.get().token).toBeUndefined();
  });
});

describe("router", () => {
  it("parses path and query", () => {
    const r = parseHash("#/tasks?view=list&due=overdue");
    expect(r.path).toEqual(["tasks"]);
    expect(r.query.get("due")).toBe("overdue");
    expect(parseHash("").path).toEqual([]);
    expect(parseHash("#/projects/a%20b").path).toEqual(["projects", "a b"]);
    expect(parseHash("#/p/%E0%A4%A").path).toEqual(["p", "%E0%A4%A"]);
  });
  it("builds hrefs", () => {
    expect(hrefFor("/tasks", { view: "list", due: undefined })).toBe("#/tasks?view=list");
    expect(hrefFor("projects/x")).toBe("#/projects/x");
    expect(hrefFor("/")).toBe("#/");
  });
  it("names the section", () => {
    expect(sectionOf([])).toBe("overview");
    expect(sectionOf(["people", "x"])).toBe("people");
  });
});

describe("theme preference", () => {
  it("defaults to dark and resolves system by the device", () => {
    expect(parseThemePref(null)).toBe("dark");
    expect(parseThemePref("nonsense")).toBe("dark");
    expect(parseThemePref("light")).toBe("light");
    expect(resolveTheme("system", false)).toBe("light");
    expect(resolveTheme("system", true)).toBe("dark");
    expect(resolveTheme("dark", false)).toBe("dark");
  });
});

describe("service worker cache rules", () => {
  it("caches only overview and tasks reads, under the scope", () => {
    expect(OFFLINE_READ_PATHS).toEqual(["api/v1/overview", "api/v1/tasks"]);
    expect(isOfflineRead("GET", "/api/v1/overview", "/")).toBe(true);
    expect(isOfflineRead("get", "/kb/api/v1/tasks", "/kb/")).toBe(true);
    expect(isOfflineRead("POST", "/api/v1/tasks", "/")).toBe(false);
    expect(isOfflineRead("GET", "/api/v1/approvals", "/")).toBe(false);
    expect(isOfflineRead("GET", "/api/v1/tasks/task-1", "/")).toBe(false);
    expect(isOfflineRead("GET", "/other/api/v1/tasks", "/kb/")).toBe(false);
  });
  it("never serves a sign-in token check from the cache", () => {
    const verify = new Headers({ "X-KB-Verify": "1" });
    expect(isOfflineRead("GET", "/api/v1/overview", "/", verify)).toBe(false);
    expect(isOfflineRead("GET", "/api/v1/overview", "/", new Headers())).toBe(true);
  });
  it("leaves api and health navigations to the network", () => {
    expect(leftToNetwork("/api/v1/x", "/")).toBe(true);
    expect(leftToNetwork("/healthz", "/")).toBe(true);
    expect(leftToNetwork("/tasks", "/")).toBe(false);
    expect(leftToNetwork("/elsewhere/api/", "/kb/")).toBe(false);
  });
  it("does not cache an SPA fallback as a script, nor an error as data", () => {
    expect(isCacheableAsset(res(200, "text/javascript"))).toBe(true);
    expect(isCacheableAsset(res(200, "text/html"))).toBe(false);
    expect(isCacheableAsset(res(404, "text/javascript"))).toBe(false);
    expect(isCacheableApiResponse(res(200, "application/json; charset=utf-8"))).toBe(true);
    expect(isCacheableApiResponse(res(401, "application/json"))).toBe(false);
    expect(isCacheableApiResponse(res(200, "text/html"))).toBe(false);
    expect(CLEAR_API_CACHE).toBe("CLEAR_API_CACHE");
  });
});

describe("web manifest", () => {
  it("names the deploy base for id, start_url, scope and icons", () => {
    const m = webManifest("/kb/");
    expect([m.id, m.start_url, m.scope]).toEqual(["/kb/", "/kb/", "/kb/"]);
    expect(m.icons.map((i) => i.src)).toContain("/kb/icons/icon-512.png");
    expect(m.icons.filter((i) => i.purpose === "maskable")).toHaveLength(1);
    expect(m.display).toBe("standalone");
    expect(m.shortcuts[0]?.url).toBe("/kb/#/tasks");
    expect(m.theme_color).toBe(palettes.dark.bg);
  });
});

describe("pre-paint canvas", () => {
  it("keeps index.html and global.css backgrounds equal to the palette", () => {
    const html = readFileSync(join(process.cwd(), "index.html"), "utf8");
    const css = readFileSync(join(process.cwd(), "src/ui/global.css"), "utf8");
    for (const [theme, palette] of Object.entries(palettes)) {
      expect(html).toContain(palette.bg);
      expect(css).toContain(`background: ${palette.bg}`);
      expect(theme).toBeTruthy();
    }
  });
});

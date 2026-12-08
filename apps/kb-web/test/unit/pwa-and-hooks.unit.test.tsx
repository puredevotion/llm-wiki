import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AppProvider, buildApi } from "../../src/lib/app";
import { createAuthStore } from "../../src/lib/auth";
import { useTasks } from "../../src/lib/useTasks";
import { entityHref } from "../../src/screens/Activity";
import { makeHarness, memoryStorage } from "../support/harness";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.resetModules();
});

describe("entityHref", () => {
  it("links the entities that have a screen", () => {
    expect(entityHref("project", "p 1")).toBe("#/projects/p%201");
    expect(entityHref("actor", "a")).toBe("#/people/a");
    expect(entityHref("person", "a")).toBe("#/people/a");
    expect(entityHref("team", "t")).toBe("#/people/t");
    expect(entityHref("approval", "x")).toBe("#/profile?tab=approvals");
    expect(entityHref("task", "x")).toBe("#/tasks?view=list");
    expect(entityHref("source", "x")).toBeUndefined();
  });
});

describe("buildApi", () => {
  it("uses the mock backend under VITE_API_MOCK and a bearer token", async () => {
    const store = createAuthStore(memoryStorage());
    store.set("human-token", false);
    const api = buildApi(store, true);
    expect((await api.overview()).counts.projects).toBe(4);
  });

  it("calls the same-origin API with fetch otherwise, and signs out on 401", async () => {
    const store = createAuthStore(memoryStorage());
    store.set("t", false);
    const fetchMock = vi.fn<typeof fetch>(async () => new Response("no", { status: 401 }));
    vi.stubGlobal("fetch", fetchMock);
    const api = buildApi(store, false);
    await expect(api.overview()).rejects.toMatchObject({ status: 401 });
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/overview");
    expect(store.get().token).toBeUndefined();
  });
});

describe("useTasks", () => {
  function setup() {
    const h = makeHarness("human-token");
    const wrapper = ({ children }: { children: React.ReactNode }) => (
      <AppProvider api={h.api} store={h.store} mock>
        {children}
      </AppProvider>
    );
    return { h, ...renderHook(() => useTasks(), { wrapper }) };
  }

  it("loads, updates and reports an update failure", async () => {
    const { h, result } = setup();
    await waitFor(() => expect(result.current.tasks).toHaveLength(10));
    await act(() => result.current.update("task-1", { notes: "edited" }));
    expect(result.current.tasks.find((t) => t.id === "task-1")?.notes).toBe("edited");

    const original = h.backend.handle;
    h.backend.handle = (req) =>
      req.method === "PATCH" ? { status: 500, body: "nope" } : original(req);
    await act(() => result.current.update("task-1", { notes: "again" }));
    expect(result.current.error).toBe("Update failed: nope");
  });

  it("reports a move of an unknown task and ignores a no-op move", async () => {
    const { h, result } = setup();
    await waitFor(() => expect(result.current.tasks).toHaveLength(10));
    await act(() => result.current.move("ghost", "next", 0));
    expect(result.current.error).toMatch(/unknown task/);
    const before = h.backend.fixtures().activity.length;
    // task-1 is alone at the top of the inbox after task-2: moving to its own place changes nothing.
    await act(() => result.current.move("task-1", "inbox", 0));
    expect(h.backend.fixtures().activity.length).toBe(before);
  });

  it("surfaces a load error", async () => {
    const h = makeHarness("human-token");
    h.backend.handle = () => ({ status: 503, body: "unavailable" });
    const wrapper = ({ children }: { children: React.ReactNode }) => (
      <AppProvider api={h.api} store={h.store} mock>
        {children}
      </AppProvider>
    );
    const { result } = renderHook(() => useTasks(), { wrapper });
    await waitFor(() => expect(result.current.error).toBe("unavailable"));
    expect(result.current.loading).toBe(false);
  });
});

describe("pwa plumbing", () => {
  async function load() {
    vi.resetModules();
    return import("../../src/lib/pwa");
  }

  it("keeps the install state in step with the browser's events", async () => {
    const pwa = await load();
    const { result } = renderHook(() => pwa.useInstalled());
    expect(result.current).toBe(false);
    pwa.startPwa();
    pwa.startPwa();
    const prompt = Object.assign(new Event("beforeinstallprompt", { cancelable: true }), {
      prompt: async () => undefined,
    });
    window.dispatchEvent(prompt);
    expect(prompt.defaultPrevented).toBe(true);
    // A plain Event without prompt() is ignored.
    window.dispatchEvent(new Event("beforeinstallprompt", { cancelable: true }));
    act(() => {
      window.dispatchEvent(new Event("appinstalled"));
    });
    expect(result.current).toBe(true);
  });

  it("opens the install component, using the real prompt when it is available", async () => {
    const install = vi.fn<() => Promise<void>>(async () => undefined);
    const showDialog = vi.fn<(open: boolean) => void>();
    class FakeInstall extends HTMLElement {
      isInstallAvailable = false;
      externalPromptEvent: unknown;
      install = install;
      showDialog = showDialog;
    }
    if (!customElements.get("pwa-install")) customElements.define("pwa-install", FakeInstall);
    vi.doMock("@khmyznikov/pwa-install", () => ({ PWAInstallElement: FakeInstall }));
    const pwa = await load();
    pwa.startPwa();
    window.dispatchEvent(
      Object.assign(new Event("beforeinstallprompt", { cancelable: true }), {
        prompt: async () => undefined,
      }),
    );
    await pwa.showInstallDialog();
    expect(showDialog).toHaveBeenCalledWith(true);
    const el = document.querySelector<FakeInstall>("pwa-install");
    expect(el?.getAttribute("manifest-url")).toContain("manifest.webmanifest");
    if (el) el.isInstallAvailable = true;
    await pwa.showInstallDialog();
    expect(install).toHaveBeenCalledOnce();
    el?.dispatchEvent(new Event("pwa-install-success-event"));
    vi.doUnmock("@khmyznikov/pwa-install");
  });

  it("asks the worker to drop cached API answers on sign-out", async () => {
    const postMessage = vi.fn<(m: unknown) => void>();
    vi.stubGlobal("navigator", {
      ...navigator,
      serviceWorker: { getRegistration: async () => ({ active: { postMessage } }) },
    });
    const pwa = await load();
    await pwa.clearApiCache();
    expect(postMessage).toHaveBeenCalledWith({ type: "CLEAR_API_CACHE" });
  });

  it("does nothing without service worker support, and applying an update is safe before registration", async () => {
    const pwa = await load();
    vi.stubGlobal("navigator", { userAgent: "x" });
    await expect(pwa.clearApiCache()).resolves.toBeUndefined();
    await expect(pwa.applyUpdate()).resolves.toBeUndefined();
    const { result } = renderHook(() => pwa.useUpdateReady());
    expect(result.current).toBe(false);
  });
});

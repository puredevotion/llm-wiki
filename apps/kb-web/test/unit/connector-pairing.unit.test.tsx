import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { haSyncMarkSchema, whatsappPairingSchema } from "../../src/lib/schemas";
import { App } from "../../src/App";
import { AppProvider } from "../../src/lib/app";
import type { Connector } from "../../src/lib/schemas";
import { NOW, makeHarness, renderApp } from "../support/harness";
import { PAIRING_POLL_MS, PAIRING_WINDOW_MS } from "../../src/screens/ConnectorExtras";

const user = () => userEvent.setup();
const card = (name: string): HTMLElement => screen.getByRole("region", { name });

beforeEach(() => {
  URL.createObjectURL = vi.fn<(obj: Blob | MediaSource) => string>(() => "blob:qr-1");
  URL.revokeObjectURL = vi.fn<(url: string) => void>();
});
afterEach(() => vi.restoreAllMocks());

async function configureWhatsApp(): Promise<void> {
  await screen.findByRole("region", { name: "WhatsApp" });
  const wa = card("WhatsApp");
  await user().type(within(wa).getByLabelText(/Access token/), "s3cret");
  await user().click(within(wa).getByRole("button", { name: "Save" }));
  await within(card("WhatsApp")).findByRole("button", { name: "Pair device" });
}

describe("pairing schemas", () => {
  it("parses the pairing state and marked sync items", () => {
    expect(whatsappPairingSchema.parse({ state: "qr", qr: "2@x", png: null })).toEqual({
      state: "qr",
      qr: "2@x",
    });
    expect(
      haSyncMarkSchema.parse({
        kind: "task",
        kb_id: "t1",
        ha_entity: "todo.x",
        ha_uid: "u",
        state: "ha_deleted",
        last_synced_at: "2026-12-07T09:00:00Z",
      }).note,
    ).toBe("");
  });
});

describe("WhatsApp pairing", () => {
  it("is not offered before the connector is configured", async () => {
    renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "WhatsApp" });
    expect(within(card("WhatsApp")).queryByRole("button", { name: "Pair device" })).toBeNull();
  });

  it("shows the QR, polls without caching and stops once connected", async () => {
    const view = renderApp({ hash: "#/profile" });
    await configureWhatsApp();
    const seen: { path: string }[] = [];
    const original = view.backend.handle;
    let connected = false;
    view.backend.handle = (req) => {
      if (req.path.endsWith("/whatsapp/qr")) {
        seen.push({ path: req.path });
        if (connected) return { status: 200, body: { state: "connected", number: "31612345678" } };
      }
      return original(req);
    };
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      await user().click(within(card("WhatsApp")).getByRole("button", { name: "Pair device" }));
      const img = await within(card("WhatsApp")).findByRole("img", { name: /WhatsApp pairing QR/ });
      expect(img.getAttribute("src")).toMatch(/^data:image\/png;base64,/);
      connected = true;
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3000);
      });
      expect(
        await within(card("WhatsApp")).findByText(/Connected as \+31612345678/),
      ).toBeInTheDocument();
      const calls = seen.length;
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10_000);
      });
      expect(seen.length).toBe(calls);
      expect(within(card("WhatsApp")).queryByRole("img")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("stops polling after the pairing window and says how to start again", async () => {
    const view = renderApp({ hash: "#/profile" });
    await configureWhatsApp();
    let calls = 0;
    const original = view.backend.handle;
    view.backend.handle = (req) => {
      if (req.path.endsWith("/whatsapp/qr")) calls += 1;
      return original(req);
    };
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      await user().click(within(card("WhatsApp")).getByRole("button", { name: "Pair device" }));
      await within(card("WhatsApp")).findByRole("img", { name: /WhatsApp pairing QR/ });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(PAIRING_WINDOW_MS + 5000);
      });
      expect(await within(card("WhatsApp")).findByText(/Pairing timed out/)).toBeInTheDocument();
      expect(within(card("WhatsApp")).queryByRole("img")).toBeNull();
      const after = calls;
      await act(async () => {
        await vi.advanceTimersByTimeAsync(60_000);
      });
      expect(calls).toBe(after);
      expect(calls).toBeLessThanOrEqual(Math.ceil(PAIRING_WINDOW_MS / PAIRING_POLL_MS) + 2);
      expect(
        within(card("WhatsApp")).getByRole("button", { name: "Pair device" }),
      ).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("drops the stale QR on a failed poll and keeps polling until connected", async () => {
    const view = renderApp({ hash: "#/profile" });
    await configureWhatsApp();
    const original = view.backend.handle;
    let step = 0;
    view.backend.handle = (req) => {
      if (req.path.endsWith("/whatsapp/qr")) {
        step += 1;
        if (step === 2) return { status: 502, body: "whatsapp bridge unavailable" };
        if (step >= 3) return { status: 200, body: { state: "connected", number: "31612345678" } };
      }
      return original(req);
    };
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      await user().click(within(card("WhatsApp")).getByRole("button", { name: "Pair device" }));
      await within(card("WhatsApp")).findByRole("img", { name: /WhatsApp pairing QR/ });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3000);
      });
      expect(await within(card("WhatsApp")).findByRole("alert")).toHaveTextContent(
        /bridge unavailable/,
      );
      expect(within(card("WhatsApp")).queryByRole("img")).toBeNull();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10_000);
      });
      expect(
        await within(card("WhatsApp")).findByText(/Connected as \+31612345678/),
      ).toBeInTheDocument();
      expect(within(card("WhatsApp")).queryByRole("alert")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows bridge errors", async () => {
    const view = renderApp({ hash: "#/profile" });
    await configureWhatsApp();
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.path.endsWith("/whatsapp/qr")
        ? { status: 502, body: "whatsapp bridge unavailable" }
        : original(req);
    await user().click(within(card("WhatsApp")).getByRole("button", { name: "Pair device" }));
    expect(await within(card("WhatsApp")).findByRole("alert")).toHaveTextContent(
      /bridge unavailable/,
    );
  });
});

/** Renders the profile with the Signal connector configured (the fixture has it unavailable). */
function renderWithSignal() {
  const h = makeHarness("human-token");
  const original = h.backend.handle;
  h.backend.handle = (req) => {
    const res = original(req);
    if (req.path.endsWith("/connectors") && Array.isArray(res.body)) {
      return {
        ...res,
        body: (res.body as Connector[]).map((c) =>
          c.kind === "signal" ? { ...c, status: "configured", updatable: true } : c,
        ),
      };
    }
    return res;
  };
  window.location.hash = "#/profile";
  render(
    <AppProvider api={h.api} store={h.store} mock now={() => NOW}>
      <App store={h.store} />
    </AppProvider>,
  );
  return { backend: h.backend };
}

describe("Signal linking", () => {
  it("is not offered while the connector is unavailable", async () => {
    renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "Signal" });
    expect(within(card("Signal")).queryByRole("button", { name: "Link device" })).toBeNull();
  });

  it("loads the PNG with the bearer token as a data: URL (the CSP allows data:, not blob:)", async () => {
    const view = renderWithSignal();
    await screen.findByRole("region", { name: "Signal" });
    const tokens: (string | undefined)[] = [];
    const original = view.backend.handle;
    view.backend.handle = (req) => {
      if (req.path.endsWith("/signal/qr")) tokens.push(req.token);
      return original(req);
    };
    await user().click(within(card("Signal")).getByRole("button", { name: "Link device" }));
    const img = await within(card("Signal")).findByRole("img", { name: /Signal link QR/ });
    expect(img.getAttribute("src")).toMatch(/^data:image\/png;base64,/);
    expect(URL.createObjectURL).not.toHaveBeenCalled();
    expect(tokens).toEqual(["human-token"]);
    await user().click(within(card("Signal")).getByRole("button", { name: "Hide" }));
    expect(within(card("Signal")).queryByRole("img")).toBeNull();
  });

  it("explains a missing configuration", async () => {
    const view = renderWithSignal();
    await screen.findByRole("region", { name: "Signal" });
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.path.endsWith("/signal/qr")
        ? { status: 409, body: "signal connector is not configured" }
        : original(req);
    await user().click(within(card("Signal")).getByRole("button", { name: "Link device" }));
    expect(await within(card("Signal")).findByRole("alert")).toHaveTextContent(/not configured/);
  });
});

describe("Home Assistant marked items", () => {
  async function markedList(): Promise<HTMLElement> {
    return within(await screen.findByRole("region", { name: "Home Assistant" })).findByRole(
      "list",
      { name: "Sync items waiting for you" },
    );
  }

  it("lists items deleted on one side with their title and recreates them", async () => {
    const view = renderApp({ hash: "#/profile" });
    const bodies: unknown[] = [];
    const original = view.backend.handle;
    view.backend.handle = (req) => {
      if (req.path.endsWith("/sync/resolve")) bodies.push(req.body);
      return original(req);
    };
    const items = within(await markedList()).getAllByRole("listitem");
    expect(items).toHaveLength(1);
    expect(items[0]).toHaveTextContent(/Deleted in Home Assistant/);
    expect(items[0]).toHaveTextContent(/Milk/);
    expect(items[0]).toHaveTextContent(/todo.house_tasks/);
    await user().click(
      within(items[0]!).getByRole("button", { name: "Recreate in Home Assistant" }),
    );
    await waitFor(() =>
      expect(
        within(card("Home Assistant")).queryByRole("list", { name: "Sync items waiting for you" }),
      ).toBeNull(),
    );
    expect(bodies).toEqual([{ kind: "task", kb_id: "task-1", resolve: "recreate" }]);
  });

  it("marks a task cleared in Home Assistant as done, or keeps it only in kbase", async () => {
    for (const [button, resolve] of [
      ["Mark done", "complete"],
      ["Keep only in kbase", "unlink"],
    ] as const) {
      const view = renderApp({ hash: "#/profile" });
      const bodies: unknown[] = [];
      const original = view.backend.handle;
      view.backend.handle = (req) => {
        if (req.path.endsWith("/sync/resolve")) bodies.push(req.body);
        return original(req);
      };
      const item = within(await markedList()).getAllByRole("listitem")[0]!;
      await user().click(within(item).getByRole("button", { name: button }));
      await waitFor(() => expect(bodies).toEqual([{ kind: "task", kb_id: "task-1", resolve }]));
      view.unmount();
    }
  });
});

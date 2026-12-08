import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { parseHash, sectionOf } from "../../src/lib/router";
import { connectorSchema } from "../../src/lib/schemas";
import { App } from "../../src/App";
import { AppProvider } from "../../src/lib/app";
import { NOW, makeHarness, renderApp } from "../support/harness";

const user = () => userEvent.setup();
afterEach(() => vi.restoreAllMocks());

const card = (name: string): HTMLElement => screen.getByRole("region", { name });

describe("profile routing", () => {
  it("lists Profile (with the pending badge) instead of Approvals and Activity", async () => {
    renderApp({ hash: "#/profile" });
    const nav = await screen.findByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: /Profile/ })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(within(nav).queryByRole("link", { name: /Approvals/ })).toBeNull();
    expect(within(nav).queryByRole("link", { name: /Activity/ })).toBeNull();
    expect(await within(nav).findByLabelText("1 pending")).toBeInTheDocument();
  });

  it("maps approvals and activity to the profile section", () => {
    expect(sectionOf(["approvals"])).toBe("profile");
    expect(sectionOf(["activity"])).toBe("profile");
    expect(sectionOf(["tasks"])).toBe("tasks");
    expect(parseHash("#/profile?tab=activity").query.get("tab")).toBe("activity");
  });

  it("redirects #/approvals and #/activity to the profile tabs", async () => {
    renderApp({ hash: "#/approvals" });
    expect(await screen.findByRole("region", { name: "Pending approvals" })).toBeInTheDocument();
    expect(window.location.hash).toBe("#/profile?tab=approvals");
  });

  it("redirects activity and switches tabs", async () => {
    renderApp({ hash: "#/activity" });
    expect(await screen.findByRole("list", { name: "Audit log" })).toBeInTheDocument();
    expect(window.location.hash).toBe("#/profile?tab=activity");
    await user().click(screen.getByRole("tab", { name: "Accounts" }));
    expect(await screen.findByRole("region", { name: "Gmail" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Accounts" })).toHaveAttribute("aria-selected", "true");
  });

  it("defaults to accounts and treats an unknown tab as accounts", async () => {
    renderApp({ hash: "#/profile?tab=bogus" });
    expect(await screen.findByRole("region", { name: "Gmail" })).toBeInTheDocument();
  });
});

describe("connector schema", () => {
  it("fills defaults and drops nulls", () => {
    const c = connectorSchema.parse({
      kind: "x",
      label: "X",
      description: "d",
      status: "ok",
      updatable: true,
      config: null,
      fields: null,
      configured_secrets: null,
      last_error: null,
    });
    expect(c.config).toEqual({});
    expect(c.fields).toEqual([]);
    expect(c.configured_secrets).toEqual([]);
    expect(c.last_error).toBeUndefined();
  });
});

describe("accounts tab", () => {
  it("renders one card per connector with status, timestamps and errors", async () => {
    renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "Gmail" });
    expect(within(card("Gmail")).getByText("ok")).toBeInTheDocument();
    expect(within(card("Google Calendar")).getByText("configured")).toBeInTheDocument();
    expect(within(card("Home Assistant")).getByText("error")).toBeInTheDocument();
    expect(within(card("Home Assistant")).getByText(/connection refused/)).toBeInTheDocument();
    expect(within(card("WhatsApp")).getByText("not configured")).toBeInTheDocument();
    expect(within(card("Signal")).getByText("unavailable")).toBeInTheDocument();
  });

  it("never prefills secrets and shows a 'set' placeholder", async () => {
    renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "Gmail" });
    const pw = within(card("Gmail")).getByLabelText(/App password/);
    expect(pw).toHaveValue("");
    expect(pw).toHaveAttribute("type", "password");
    expect(pw).toHaveAttribute("placeholder", "set");
    expect(within(card("WhatsApp")).getByLabelText(/Access token/)).not.toHaveAttribute(
      "placeholder",
      "set",
    );
    expect(within(card("Gmail")).getByLabelText(/Address/)).toHaveValue("me@example.com");
    expect(document.body.textContent).not.toContain("hunter2");
  });

  it("saves, keeping an empty secret out of the request", async () => {
    const view = renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "Gmail" });
    const seen: unknown[] = [];
    const original = view.backend.handle;
    view.backend.handle = (req) => {
      if (req.method === "PUT") seen.push(req.body);
      return original(req);
    };
    const gmail = card("Gmail");
    const addr = within(gmail).getByLabelText(/Address/);
    await user().clear(addr);
    await user().type(addr, "new@example.com");
    await user().click(within(gmail).getByRole("button", { name: "Save" }));
    expect(await within(gmail).findByText("Saved.")).toBeInTheDocument();
    expect(seen).toEqual([{ config: { address: "new@example.com" } }]);
  });

  it("sends a typed secret, then clears the field", async () => {
    const view = renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "WhatsApp" });
    const wa = card("WhatsApp");
    await user().type(within(wa).getByLabelText(/Access token/), "s3cret");
    await user().type(within(wa).getByLabelText(/Notes/), "hi");
    await user().click(within(wa).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(
        view.backend.fixtures().connectors.find((c) => c.kind === "whatsapp")?.configured_secrets,
      ).toEqual(["token"]),
    );
    await waitFor(() =>
      expect(within(card("WhatsApp")).getByLabelText(/Access token/)).toHaveValue(""),
    );
    expect(within(card("WhatsApp")).getByLabelText(/Access token/)).toHaveAttribute(
      "placeholder",
      "set",
    );
  });

  it("requires required fields before saving", async () => {
    renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "WhatsApp" });
    const wa = card("WhatsApp");
    await user().click(within(wa).getByRole("button", { name: "Save" }));
    expect(await within(wa).findByRole("alert")).toHaveTextContent(/Access token is required/);
  });

  it("tests a connector and shows the message", async () => {
    renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "Gmail" });
    await user().click(within(card("Gmail")).getByRole("button", { name: "Test" }));
    expect(await within(card("Gmail")).findByText(/Connection works/)).toBeInTheDocument();
    await user().click(within(card("WhatsApp")).getByRole("button", { name: "Test" }));
    expect(await within(card("WhatsApp")).findByText(/Not configured/)).toBeInTheDocument();
  });

  it("removes only after confirmation", async () => {
    const view = renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "Gmail" });
    const confirm = vi.spyOn(window, "confirm").mockReturnValueOnce(false);
    await user().click(within(card("Gmail")).getByRole("button", { name: "Remove" }));
    expect(confirm).toHaveBeenCalled();
    expect(view.backend.fixtures().connectors.find((c) => c.kind === "gmail")?.status).toBe("ok");
    confirm.mockReturnValueOnce(true);
    await user().click(within(card("Gmail")).getByRole("button", { name: "Remove" }));
    await waitFor(() =>
      expect(within(card("Gmail")).getByText("not configured")).toBeInTheDocument(),
    );
  });

  it("refreshes the status chip and last error after a test", async () => {
    renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "Home Assistant" });
    const ha = card("Home Assistant");
    expect(within(ha).getByText(/Last error: connection refused/)).toBeInTheDocument();
    await user().click(within(ha).getByRole("button", { name: "Test" }));
    expect(await within(card("Home Assistant")).findByText(/Connection works/)).toBeInTheDocument();
    await waitFor(() => expect(within(card("Home Assistant")).getByText("ok")).toBeInTheDocument());
    expect(within(card("Home Assistant")).queryByText(/Last error/)).toBeNull();
  });

  it("clears the form after removing an account, so Save cannot re-create it", async () => {
    renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "Gmail" });
    expect(within(card("Gmail")).getByLabelText(/Address/)).toHaveValue("me@example.com");
    vi.spyOn(window, "confirm").mockReturnValue(true);
    await user().click(within(card("Gmail")).getByRole("button", { name: "Remove" }));
    await waitFor(() =>
      expect(within(card("Gmail")).getByText("not configured")).toBeInTheDocument(),
    );
    expect(within(card("Gmail")).getByLabelText(/Address/)).toHaveValue("");
  });

  it("renders unavailable connectors read-only with a note", async () => {
    renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "Signal" });
    const signal = card("Signal");
    expect(within(signal).queryByRole("button")).toBeNull();
    expect(within(signal).getByRole("note")).toHaveTextContent(/read-only/i);
  });

  it("shows save and test failures", async () => {
    const view = renderApp({ hash: "#/profile" });
    await screen.findByRole("region", { name: "Gmail" });
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.method === "GET" ? original(req) : { status: 500, body: "boom" };
    await user().click(within(card("Gmail")).getByRole("button", { name: "Save" }));
    expect(await within(card("Gmail")).findByRole("alert")).toHaveTextContent("boom");
    await user().click(within(card("Gmail")).getByRole("button", { name: "Test" }));
    await waitFor(() => expect(within(card("Gmail")).getByRole("alert")).toHaveTextContent("boom"));
    vi.spyOn(window, "confirm").mockReturnValue(true);
    await user().click(within(card("Gmail")).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(within(card("Gmail")).getByRole("alert")).toHaveTextContent("boom"));
  });

  it("shows empty and error states", async () => {
    const override = (body: unknown, status: number) => {
      const h = makeHarness("human-token");
      const original = h.backend.handle;
      h.backend.handle = (req) =>
        req.path.endsWith("/connectors") ? { status, body } : original(req);
      window.location.hash = "#/profile";
      return render(
        <AppProvider api={h.api} store={h.store} mock now={() => NOW}>
          <App store={h.store} />
        </AppProvider>,
      );
    };
    const empty = override([], 200);
    expect(await screen.findByText(/No accounts to configure/)).toBeInTheDocument();
    empty.unmount();
    override("down", 500);
    expect(await screen.findByRole("alert")).toHaveTextContent(/down/);
  });
});

describe("mock connectors backend", () => {
  it("rejects bad requests", async () => {
    const view = renderApp({ hash: "#/" });
    const h = view.backend.handle;
    const base = { query: new URLSearchParams(), token: "t" };
    expect(h({ ...base, method: "PUT", path: "/api/v1/connectors/gmail", body: {} }).status).toBe(
      400,
    );
    expect(
      h({ ...base, method: "PUT", path: "/api/v1/connectors/nope", body: { config: {} } }).status,
    ).toBe(404);
    expect(
      h({ ...base, method: "PUT", path: "/api/v1/connectors/signal", body: { config: {} } }).status,
    ).toBe(403);
    expect(
      h({ ...base, method: "DELETE", path: "/api/v1/connectors/nope", body: undefined }).status,
    ).toBe(404);
    expect(
      h({ ...base, method: "DELETE", path: "/api/v1/connectors/signal", body: undefined }).status,
    ).toBe(403);
    expect(
      h({ ...base, method: "POST", path: "/api/v1/connectors/nope/test", body: undefined }).status,
    ).toBe(404);
    expect(
      h({ ...base, method: "GET", path: "/api/v1/connectors/gmail", body: undefined }).status,
    ).toBe(405);
    expect(h({ ...base, method: "POST", path: "/api/v1/connectors", body: undefined }).status).toBe(
      405,
    );
    expect(
      h({ ...base, method: "PATCH", path: "/api/v1/connectors/gmail/test", body: undefined })
        .status,
    ).toBe(405);
  });
});

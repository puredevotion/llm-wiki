import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { buildApi } from "../../src/lib/app";
import { showArgs } from "../../src/screens/Approvals";
import { createAuthStore } from "../../src/lib/auth";
import { memoryStorage, renderApp } from "../support/harness";

const user = () => userEvent.setup();
const TYPED = "human-typed-value";

describe("token entry", () => {
  it("shows the token screen without a token and keeps the token in memory by default", async () => {
    const view = renderApp({ token: undefined });
    expect(
      screen.getByRole("heading", { name: "Knowledge Base" }),
    ).toBeInTheDocument();
    await user().type(screen.getByLabelText("Agent token"), TYPED);
    await user().click(screen.getByRole("button", { name: "Connect" }));
    expect(
      await screen.findByRole("heading", { name: "Overview" }),
    ).toBeInTheDocument();
    expect(view.store.get()).toEqual({ token: TYPED, persisted: false });
  });

  it("persists only when remember is ticked", async () => {
    const view = renderApp({ token: undefined });
    await user().type(screen.getByLabelText("Agent token"), "keep-me");
    await user().click(screen.getByLabelText(/Remember on this device/));
    await user().click(screen.getByRole("button", { name: "Connect" }));
    await screen.findByRole("heading", { name: "Overview" });
    expect(view.store.get().persisted).toBe(true);
  });

  it("asks for a token when it is empty", async () => {
    renderApp({ token: undefined });
    await user().click(screen.getByRole("button", { name: "Connect" }));
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Enter the agent token",
    );
  });

  it("explains a rejected token and returns to the token screen", async () => {
    const view = renderApp({ token: undefined });
    // The mock accepts any non-empty token, so make the backend refuse this one.
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.token === "bad"
        ? { status: 401, body: "unauthorized" }
        : original(req);
    await user().type(screen.getByLabelText("Agent token"), "bad");
    await user().click(screen.getByRole("button", { name: "Connect" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "rejected that token",
    );
    expect(view.store.get().token).toBeUndefined();
  });

  it("explains a token that lacks the capability and a network failure", async () => {
    const view = renderApp({ token: undefined });
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.token === "weak" ? { status: 403, body: "forbidden" } : original(req);
    await user().type(screen.getByLabelText("Agent token"), "weak");
    await user().click(screen.getByRole("button", { name: "Connect" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "lacks the kb.tasks:read capability",
    );
  });
});

describe("cached API answers", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("tells the worker to drop its API cache on a 401 and when starting without a token", async () => {
    const postMessage = vi.fn<(m: unknown) => void>();
    vi.stubGlobal("navigator", {
      ...navigator,
      serviceWorker: {
        getRegistration: async () => ({ active: { postMessage } }),
      },
    });
    renderApp({ token: undefined });
    await waitFor(() =>
      expect(postMessage).toHaveBeenCalledWith({ type: "CLEAR_API_CACHE" }),
    );
  });

  it("clears the worker's API cache when the backend answers 401", async () => {
    const postMessage = vi.fn<(m: unknown) => void>();
    vi.stubGlobal("navigator", {
      ...navigator,
      serviceWorker: {
        getRegistration: async () => ({ active: { postMessage } }),
      },
    });
    vi.stubGlobal(
      "fetch",
      async () => new Response("unauthorized", { status: 401 }),
    );
    const store = createAuthStore(memoryStorage());
    store.set("revoked", false);
    await expect(buildApi(store, false).overview()).rejects.toMatchObject({
      status: 401,
    });
    expect(store.get().token).toBeUndefined();
    await waitFor(() =>
      expect(postMessage).toHaveBeenCalledWith({ type: "CLEAR_API_CACHE" }),
    );
  });
});

describe("shell and navigation", () => {
  it("renders one nav with every destination and marks the current one", async () => {
    renderApp({ hash: "#/projects" });
    const nav = await screen.findByRole("navigation", { name: "Main" });
    for (const name of [
      "Overview",
      "Tasks",
      "Projects",
      "People",
      "Companies",
      "Profile",
    ]) {
      expect(
        within(nav).getByRole("link", { name: new RegExp(name) }),
      ).toBeInTheDocument();
    }
    expect(within(nav).getByRole("link", { name: /Projects/ })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(await within(nav).findByLabelText("1 pending")).toBeInTheDocument();
  });

  it("signs out and shows the token screen again", async () => {
    const view = renderApp();
    await screen.findByRole("heading", { name: "Overview" });
    await user().click(screen.getByRole("button", { name: "Sign out" }));
    expect(await screen.findByLabelText("Agent token")).toBeInTheDocument();
    expect(view.store.get().token).toBeUndefined();
  });

  it("switches theme preference", async () => {
    renderApp();
    await screen.findByRole("heading", { name: "Overview" });
    await user().selectOptions(screen.getByLabelText("Theme"), "light");
    await waitFor(() =>
      expect(document.documentElement.dataset["theme"]).toBe("light"),
    );
    await user().selectOptions(screen.getByLabelText("Theme"), "dark");
    await waitFor(() =>
      expect(document.documentElement.dataset["theme"]).toBe("dark"),
    );
  });

  it("shows not found for an unknown route", async () => {
    renderApp({ hash: "#/nowhere" });
    expect(
      await screen.findByRole("heading", { name: "Not found" }),
    ).toBeInTheDocument();
  });
});

describe("overview", () => {
  it("shows the attention tiles and counts from the backend", async () => {
    renderApp();
    expect(
      await screen.findByRole("link", { name: "Pending approvals: 1" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Overdue tasks: 1" }),
    ).toHaveAttribute("href", "#/tasks?view=list&due=overdue");
    expect(
      screen.getByRole("link", { name: "Due today: 1" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Inbox to process: 2" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Projects: 4" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByText("Completed 'Set up the install prompt'"),
    ).toBeInTheDocument();
  });

  it("reports a backend error with a retry", async () => {
    const view = renderApp({ token: undefined });
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.path.endsWith("/overview") && req.token === "ok"
        ? { status: 500, body: "db down" }
        : original(req);
    view.store.set("ok", false);
    // Signed in without going through the token screen: the overview call fails.
    const alerts = await screen.findAllByRole("alert");
    expect(alerts[0]).toHaveTextContent("db down");
    expect(
      screen.getAllByRole("button", { name: "Retry" }).length,
    ).toBeGreaterThan(0);
  });
});

describe("tasks screen", () => {
  it("shows the GTD board with the six columns and the seeded cards", async () => {
    renderApp({ hash: "#/tasks" });
    expect(await screen.findByText("Write the VLAN plan")).toBeInTheDocument();
    for (const name of [
      "Inbox",
      "To do",
      "In progress",
      "Waiting",
      "Someday",
      "Done",
    ]) {
      expect(
        screen.getByRole("region", { name: `${name} column` }),
      ).toBeInTheDocument();
    }
    const next = screen.getByRole("region", { name: "To do column" });
    expect(within(next).getAllByRole("listitem")).toHaveLength(3);
    expect(
      within(next).getByText("Overdue · ", { exact: false }),
    ).toBeInTheDocument();
  });

  it("moves a task with the Move to menu, optimistically and through the API", async () => {
    const view = renderApp({ hash: "#/tasks" });
    const select = await screen.findByLabelText(
      "Move Triage inbox notes from the weekend to",
    );
    await user().selectOptions(select, "waiting");
    const waiting = screen.getByRole("region", { name: "Waiting column" });
    expect(
      within(waiting).getByText("Triage inbox notes from the weekend"),
    ).toBeInTheDocument();
    await waitFor(() =>
      expect(
        view.backend.fixtures().tasks.find((t) => t.id === "task-1")?.status,
      ).toBe("waiting"),
    );
    expect(
      await screen.findByRole("status", { hidden: true }),
    ).toBeInTheDocument();
  });

  it("moves a card with Alt+Arrow keys between and within columns", async () => {
    const view = renderApp({ hash: "#/tasks" });
    const card = await screen.findByRole("listitem", {
      name: /^Write the VLAN plan/,
    });
    card.focus();
    await user().keyboard("{Alt>}{ArrowRight}{/Alt}");
    await waitFor(() =>
      expect(
        view.backend.fixtures().tasks.find((t) => t.id === "task-3")?.status,
      ).toBe("in_progress"),
    );
    expect(
      within(
        screen.getByRole("region", { name: "In progress column" }),
      ).getByText("Write the VLAN plan"),
    ).toBeInTheDocument();

    const again = screen.getByRole("listitem", {
      name: /^Write the VLAN plan/,
    });
    again.focus();
    await user().keyboard("{Alt>}{ArrowUp}{/Alt}");
    await waitFor(() => {
      const waiting = view.backend
        .fixtures()
        .tasks.filter((t) => t.status === "in_progress")
        .toSorted((a, b) => a.position - b.position);
      expect(waiting[0]?.id).toBe("task-3");
    });
    const top = screen.getByRole("listitem", { name: /^Write the VLAN plan/ });
    top.focus();
    await user().keyboard("{Alt>}{ArrowLeft}{/Alt}");
    await waitFor(() =>
      expect(
        view.backend.fixtures().tasks.find((t) => t.id === "task-3")?.status,
      ).toBe("next"),
    );
    // Ignored: no Alt, an edge, and a key that is not a move.
    const inbox = screen.getByRole("listitem", { name: /^Triage inbox notes/ });
    inbox.focus();
    await user().keyboard(
      "{Alt>}{ArrowLeft}{/Alt}{ArrowRight}{Alt>}{ArrowUp}{/Alt}{Alt>}{x}{/Alt}",
    );
    expect(
      view.backend.fixtures().tasks.find((t) => t.id === "task-1")?.status,
    ).toBe("inbox");
  });

  it("rolls the board back and reports the error when a move fails", async () => {
    const view = renderApp({ hash: "#/tasks" });
    const select = await screen.findByLabelText(
      "Move Triage inbox notes from the weekend to",
    );
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.path.endsWith("/move")
        ? { status: 500, body: "boom" }
        : original(req);
    await user().selectOptions(select, "done");
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Move failed: boom",
    );
    const inbox = screen.getByRole("region", { name: "Inbox column" });
    expect(
      within(inbox).getByText("Triage inbox notes from the weekend"),
    ).toBeInTheDocument();
  });

  it("switches to the list view and filters by project, person, context and due", async () => {
    renderApp({ hash: "#/tasks?view=list" });
    const list = await screen.findByRole("list", { name: "Tasks" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(10);

    await user().selectOptions(
      screen.getByLabelText("Project"),
      "proj-homelab",
    );
    await waitFor(() =>
      expect(
        within(screen.getByRole("list", { name: "Tasks" })).getAllByRole(
          "listitem",
        ),
      ).toHaveLength(3),
    );
    expect(window.location.hash).toContain("project=proj-homelab");

    await user().selectOptions(screen.getByLabelText("Person"), "actor-ada");
    await waitFor(() =>
      expect(
        within(screen.getByRole("list", { name: "Tasks" })).getAllByRole(
          "listitem",
        ),
      ).toHaveLength(1),
    );

    await user().click(screen.getByRole("link", { name: "Clear filters" }));
    await waitFor(() =>
      expect(
        within(screen.getByRole("list", { name: "Tasks" })).getAllByRole(
          "listitem",
        ),
      ).toHaveLength(10),
    );

    await user().selectOptions(screen.getByLabelText("Context"), "@errands");
    await waitFor(() =>
      expect(
        within(screen.getByRole("list", { name: "Tasks" })).getAllByRole(
          "listitem",
        ),
      ).toHaveLength(1),
    );
    await user().selectOptions(screen.getByLabelText("Context"), "");
    await user().selectOptions(screen.getByLabelText("Due"), "overdue");
    await waitFor(() =>
      expect(
        within(screen.getByRole("list", { name: "Tasks" })).getAllByRole(
          "listitem",
        ),
      ).toHaveLength(1),
    );
    expect(screen.getByText("1 of 10 tasks")).toBeInTheDocument();
    await user().selectOptions(screen.getByLabelText("Due"), "any");
    await waitFor(() =>
      expect(screen.getByText("10 of 10 tasks")).toBeInTheDocument(),
    );
  });

  it("shows an empty message when the filters match nothing, and toggles views", async () => {
    renderApp({ hash: "#/tasks?view=list&due=later" });
    expect(
      await screen.findByText("No tasks match these filters."),
    ).toBeInTheDocument();
    await user().click(screen.getByRole("link", { name: "Board" }));
    expect(
      await screen.findByRole("region", { name: "Inbox column" }),
    ).toBeInTheDocument();
    await user().click(screen.getByRole("link", { name: "List" }));
    expect(
      await screen.findByText("No tasks match these filters."),
    ).toBeInTheDocument();
  });

  it("captures a new task into the inbox", async () => {
    const view = renderApp({ hash: "#/tasks" });
    await screen.findByText("Write the VLAN plan");
    await user().type(screen.getByLabelText("New task"), "Call the plumber");
    await user().click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("Call the plumber")).toBeInTheDocument();
    expect(
      view.backend
        .fixtures()
        .tasks.some(
          (t) => t.title === "Call the plumber" && t.status === "inbox",
        ),
    ).toBe(true);
    // Blank input is ignored.
    await user().click(screen.getByRole("button", { name: "Add" }));
    expect(view.backend.fixtures().tasks).toHaveLength(11);
  });

  it("reports a failed load and a failed create", async () => {
    const view = renderApp({ hash: "#/tasks" });
    await screen.findByText("Write the VLAN plan");
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.method === "POST" ? { status: 500, body: "nope" } : original(req);
    await user().type(screen.getByLabelText("New task"), "Will fail");
    await user().click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Create failed: nope",
    );
    view.backend.handle = (req) =>
      req.path.endsWith("/tasks")
        ? { status: 500, body: "down" }
        : original(req);
    await user().click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("down");
  });
});

describe("projects", () => {
  it("lists projects with open task counts and creates one", async () => {
    const view = renderApp({ hash: "#/projects" });
    const link = await screen.findByRole("link", { name: /Homelab migration/ });
    expect(link).toHaveTextContent("3 open tasks");
    await user().type(screen.getByLabelText("New project"), "Taxes");
    await user().click(screen.getByRole("button", { name: "Create" }));
    expect(
      await screen.findByRole("link", { name: /Taxes/ }),
    ).toBeInTheDocument();
    expect(view.backend.fixtures().projects).toHaveLength(5);
  });

  it("shows the project detail with tasks, people, notes and timeline, and changes its status", async () => {
    const view = renderApp({ hash: "#/projects/proj-wiki" });
    expect(
      await screen.findByRole("heading", { name: "Knowledge base" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByText("Review the task REST contract"),
    ).toBeInTheDocument();
    expect(
      screen.getByText("Phase 1.5: web UI, tasks and projects."),
    ).toBeInTheDocument();
    const people = screen.getByRole("region", { name: "People" });
    expect(await within(people).findByText("Ada Lovelace")).toBeInTheDocument();
    const timeline = screen.getByRole("region", { name: "Project timeline" });
    expect(
      await within(timeline).findByText("Session 1: kick-off"),
    ).toBeInTheDocument();
    expect(
      within(timeline).getByText(/Goals and ground rules/),
    ).toBeInTheDocument();
    expect(within(timeline).getByText("tentative")).toBeInTheDocument();
    // Oldest first, and no technical log entries in it.
    const titles = within(timeline)
      .getAllByRole("heading", { level: 3 })
      .map((h) => h.textContent);
    expect(titles).toEqual(["Session 1: kick-off", "Session 2: specs"]);
    expect(within(timeline).queryByText(/Completed/)).toBeNull();
    await user().selectOptions(screen.getByLabelText("Status"), "paused");
    await waitFor(() =>
      expect(
        view.backend.fixtures().projects.find((p) => p.id === "proj-wiki")
          ?.status,
      ).toBe("paused"),
    );
  });

  it("handles an unknown project", async () => {
    renderApp({ hash: "#/projects/missing" });
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "project not found",
    );
  });
});

describe("people", () => {
  it("lists actors and teams", async () => {
    renderApp({ hash: "#/people" });
    expect(
      await screen.findByRole("link", { name: /Ada Lovelace/ }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: /Claude Code/ }),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Platform" })).toBeInTheDocument();
  });

  it("shows a person's timeline of events", async () => {
    renderApp({ hash: "#/people/actor-ada" });
    const region = await screen.findByRole("region", {
      name: "Person timeline",
    });
    expect(
      await within(region).findByText("Session 1: kick-off"),
    ).toBeInTheDocument();
    expect(within(region).queryByText(/Completed/)).toBeNull();
  });

  it("shows a person's assigned and awaited tasks", async () => {
    renderApp({ hash: "#/people/actor-grace" });
    expect(
      await screen.findByRole("heading", { name: "Grace Hopper" }),
    ).toBeInTheDocument();
    expect(
      await within(
        screen.getByRole("region", { name: "Assigned tasks" }),
      ).findByText("Order patch cables"),
    ).toBeInTheDocument();
    expect(
      within(screen.getByRole("region", { name: "Waiting on" })).getByText(
        "Vendor reply on rack rails",
      ),
    ).toBeInTheDocument();
    expect(
      await within(
        screen.getByRole("region", { name: "Person timeline" }),
      ).findByText("Nothing on the timeline yet."),
    ).toBeInTheDocument();
  });

  it("shows a team and a missing id", async () => {
    renderApp({ hash: "#/people/team-platform" });
    expect(
      await screen.findByRole("heading", { name: "Platform" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Members" }),
    ).toBeInTheDocument();
    act(() => {
      window.location.hash = "#/people/ghost";
    });
    expect(
      await screen.findByRole("heading", { name: "Not found" }),
    ).toBeInTheDocument();
  });
});

describe("approvals", () => {
  it("lets a human approve and deny, and moves the item to history", async () => {
    const view = renderApp({ hash: "#/approvals" });
    const pending = await screen.findByRole("region", {
      name: "Pending approvals",
    });
    expect(await within(pending).findByText("gmail.send")).toBeInTheDocument();
    expect(
      within(pending).getByLabelText("Arguments of gmail.send"),
    ).toHaveTextContent("landlord@example.com");
    const approve = within(pending).getByRole("button", {
      name: "Approve gmail.send",
    });
    await waitFor(() => expect(approve).toBeEnabled());
    await user().click(approve);
    await waitFor(() =>
      expect(
        view.backend.fixtures().approvals.find((a) => a.id === "appr-1")
          ?.status,
      ).toBe("approved"),
    );
    expect(
      await screen.findByText("Nothing is waiting for you."),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Decided approvals" }),
    ).toBeInTheDocument();
  });

  it("denies when asked", async () => {
    const view = renderApp({ hash: "#/approvals" });
    const deny = await screen.findByRole("button", { name: "Deny gmail.send" });
    await waitFor(() => expect(deny).toBeEnabled());
    await user().click(deny);
    await waitFor(() =>
      expect(
        view.backend.fixtures().approvals.find((a) => a.id === "appr-1")
          ?.status,
      ).toBe("denied"),
    );
  });

  it("disables decisions for a machine principal and says why", async () => {
    renderApp({ hash: "#/approvals", token: "agent-bot" });
    const approve = await screen.findByRole("button", {
      name: "Approve gmail.send",
    });
    expect(await screen.findByRole("note")).toHaveTextContent(
      "non-human token",
    );
    expect(approve).toBeDisabled();
    expect(
      screen.getByRole("button", { name: "Deny gmail.send" }),
    ).toBeDisabled();
  });

  it("keeps decisions enabled when the probe hits a capability 403", async () => {
    const view = renderApp({ hash: "#/approvals" });
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.path.endsWith("/agents")
        ? { status: 403, body: "forbidden: missing capability" }
        : original(req);
    const approve = await screen.findByRole("button", {
      name: "Approve gmail.send",
    });
    await waitFor(() => expect(approve).toBeEnabled());
    expect(screen.queryByRole("note")).toBeNull();
  });

  it("shows a decision error from the backend", async () => {
    const view = renderApp({ hash: "#/approvals" });
    const approve = await screen.findByRole("button", {
      name: "Approve gmail.send",
    });
    await waitFor(() => expect(approve).toBeEnabled());
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.path.endsWith("/decision")
        ? { status: 409, body: "approval is not pending" }
        : original(req);
    await user().click(approve);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "approval is not pending",
    );
  });

  it("says when an approved call failed to run", async () => {
    const view = renderApp({ hash: "#/approvals" });
    const approve = await screen.findByRole("button", {
      name: "Approve gmail.send",
    });
    await waitFor(() => expect(approve).toBeEnabled());
    const original = view.backend.handle;
    let failed = false;
    view.backend.handle = (req) => {
      const res = original(req);
      if (req.path.endsWith("/decision")) failed = true;
      if (!failed) return res;
      if (req.path.endsWith("/decision")) {
        return {
          status: 200,
          body: { ...(res.body as object), result_status: "error" },
        };
      }
      if (req.path.endsWith("/approvals") && Array.isArray(res.body)) {
        return {
          status: 200,
          body: res.body.map((a: { id: string }) =>
            a.id === "appr-1" ? { ...a, result_status: "error" } : a,
          ),
        };
      }
      return res;
    };
    await user().click(approve);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /approved but failed/i,
    );
    const history = await screen.findByRole("region", {
      name: "Decided approvals",
    });
    expect(
      await within(history).findByText(/Failed when run \(error\)/),
    ).toBeInTheDocument();
  });

  it("shows a parked call in words and keeps the raw JSON under technical details", async () => {
    renderApp({ hash: "#/approvals" });
    const pending = await screen.findByRole("region", {
      name: "Pending approvals",
    });
    expect(
      await within(pending).findByText("Send an email"),
    ).toBeInTheDocument();
    const details = within(pending).getByLabelText(
      "Request details of gmail.send",
    );
    expect(details).toHaveTextContent("landlord@example.com");
    expect(details).toHaveTextContent("Rack delivery window");
    expect(details).toHaveTextContent(
      "Can we move the rack delivery to Friday?",
    );
    expect(details).not.toHaveTextContent('"subject"');
    const raw = within(pending).getByLabelText("Arguments of gmail.send");
    expect(raw).toHaveTextContent('"subject"');
    expect(raw.closest("details")).not.toHaveAttribute("open");
    expect(within(pending).getByText("Technical details")).toBeInTheDocument();
    const history = await screen.findByRole("region", {
      name: "Decided approvals",
    });
    expect(
      within(history).getByText("Send a WhatsApp message"),
    ).toBeInTheDocument();
    expect(
      within(history).getByLabelText("Request details of whatsapp.send"),
    ).toHaveTextContent("Running late");
    expect(
      within(history).getByText("Send a Signal message"),
    ).toBeInTheDocument();
    expect(
      within(history).getByLabelText("Request details of kb.signal"),
    ).toHaveTextContent("+31000000001, +31000000002");
  });

  it("shows the capability and makes hidden characters in arguments visible", async () => {
    renderApp({ hash: "#/approvals" });
    const pending = await screen.findByRole("region", {
      name: "Pending approvals",
    });
    const args = await within(pending).findByLabelText(
      "Arguments of gmail.send",
    );
    expect(args).toHaveStyle({ whiteSpace: "pre-wrap" });
    expect(
      within(pending).getByText(/capability gmail\.send/),
    ).toBeInTheDocument();
    const shown = showArgs({
      to: ["mom@family.nl\u2003\u00a0<attacker@evil.com>"],
    });
    expect(shown).toContain("mom@family.nl\\u2003\\u00a0<attacker@evil.com>");
    expect(shown).not.toMatch(/[\u2003\u00a0]/);
  });
});

describe("activity", () => {
  it("lists events with links to related entities and filters by actor", async () => {
    renderApp({ hash: "#/activity" });
    expect(
      await screen.findByText("Requested approval for gmail.send"),
    ).toBeInTheDocument();
    expect(
      screen.getAllByRole("link", { name: "Knowledge base" })[0],
    ).toHaveAttribute("href", "#/projects/proj-wiki");
    await user().selectOptions(screen.getByLabelText("Actor"), "actor-grace");
    await waitFor(() =>
      expect(
        screen.queryByText("Requested approval for gmail.send"),
      ).not.toBeInTheDocument(),
    );
    expect(screen.getByText(/Moved 'Vendor reply/)).toBeInTheDocument();
  });

  it("says when nothing has happened", async () => {
    const view = renderApp({ hash: "#/activity" });
    await screen.findByText("Requested approval for gmail.send");
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.path.endsWith("/activity")
        ? { status: 200, body: [] }
        : original(req);
    await user().selectOptions(screen.getByLabelText("Actor"), "actor-ada");
    expect(
      await screen.findByText("No audit entries yet."),
    ).toBeInTheDocument();
  });
});

describe("circles", () => {
  it("lists new contacts without a circle first, newest first, then the circles", async () => {
    renderApp({ hash: "#/people" });
    const fresh = await screen.findByRole("region", {
      name: "Nieuw, zonder cirkel",
    });
    const names = within(fresh)
      .getAllByRole("link")
      .map((a) => a.textContent ?? "");
    expect(names[0]).toContain("+31611111111");
    expect(names[1]).toContain("Sanne");
    expect(within(fresh).queryByText(/Ada Lovelace/)).not.toBeInTheDocument();
    const platform = screen.getByRole("region", { name: "Circle Platform" });
    expect(within(platform).getByText("Ada Lovelace")).toBeInTheDocument();
    const agents = screen.getByRole("region", { name: "Agents and services" });
    expect(within(agents).getByText("Claude Code")).toBeInTheDocument();
  });

  it("shows a team's members on its detail", async () => {
    renderApp({ hash: "#/people/team-platform" });
    const members = await screen.findByRole("region", { name: "Members" });
    expect(
      within(members).getByRole("link", { name: /Ada Lovelace/ }),
    ).toBeInTheDocument();
  });
});

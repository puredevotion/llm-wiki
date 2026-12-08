import { describe, expect, it, vi } from "vitest";
import { ApiError, createApi } from "../../src/lib/api";
import { createMockBackend, mockFetch } from "../../src/mock/server";
import { NOW } from "../support/harness";

function setup(token: string | null = "human-token") {
  const backend = createMockBackend({ now: () => NOW });
  const onUnauthorized = vi.fn<() => void>();
  const api = createApi({
    baseUrl: "",
    getToken: () => token ?? undefined,
    fetch: mockFetch(backend),
    onUnauthorized,
  });
  return { backend, api, onUnauthorized };
}

describe("api client against the mock backend", () => {
  it("rejects a missing token with 401 and tells the shell", async () => {
    const { api, onUnauthorized } = setup(null);
    await expect(api.overview()).rejects.toMatchObject({ status: 401 });
    expect(onUnauthorized).toHaveBeenCalledOnce();
  });

  it("computes the overview from the data, including overdue and due today", async () => {
    const { api } = setup();
    const o = await api.overview();
    expect(o.counts).toMatchObject({
      inbox: 2,
      next: 3,
      in_progress: 1,
      waiting: 1,
      someday: 2,
      done: 1,
      projects: 4,
      people: 5,
    });
    expect(o.overdue_tasks).toBe(1);
    expect(o.due_today).toBe(1);
    expect(o.pending_approvals).toBe(1);
    expect(o.inbox_count).toBe(2);
  });

  it("lists, filters, creates, patches and moves tasks", async () => {
    const { api } = setup();
    expect((await api.tasks({ status: "waiting" })).map((t) => t.id)).toEqual(["task-6"]);
    expect((await api.tasks({ project_id: "proj-wiki" })).length).toBe(3);
    expect((await api.tasks({ assignee: "actor-ada" })).length).toBe(2);
    expect((await api.tasks({ due_before: "2026-06-09T00:00:00Z" })).map((t) => t.id)).toEqual([
      "task-3",
    ]);

    const created = await api.createTask({
      title: "New thing",
      project_id: "proj-wiki",
    });
    expect(created).toMatchObject({ status: "inbox", project_id: "proj-wiki" });

    const patched = await api.updateTask(created.id, {
      notes: "hello",
      context: "@home",
    });
    expect(patched).toMatchObject({ notes: "hello", context: "@home" });
    const cleared = await api.updateTask(created.id, { project_id: undefined });
    expect(cleared.project_id).toBe("proj-wiki");

    const moved = await api.moveTask(created.id, "done", 5);
    expect(moved).toMatchObject({
      status: "done",
      position: 5,
      completed_at: NOW.toISOString(),
    });
    expect((await api.task(created.id)).status).toBe("done");
    const reopened = await api.moveTask(created.id, "next", 6);
    expect(reopened.completed_at).toBeUndefined();
  });

  it("reports 404, 400 and 405 as ApiError", async () => {
    const { api } = setup();
    await expect(api.task("nope")).rejects.toMatchObject({ status: 404 });
    await expect(api.createTask({ title: "  " })).rejects.toMatchObject({
      status: 400,
    });
    await expect(api.moveTask("nope", "next", 1)).rejects.toMatchObject({
      status: 404,
    });
    await expect(api.project("nope")).rejects.toBeInstanceOf(ApiError);
  });

  it("creates and updates projects", async () => {
    const { api } = setup();
    const p = await api.createProject({ name: "Fresh" });
    expect(p.status).toBe("active");
    expect((await api.updateProject(p.id, { status: "paused" })).status).toBe("paused");
    expect((await api.projects()).length).toBe(5);
    await expect(api.createProject({ name: " " })).rejects.toMatchObject({
      status: 400,
    });
  });

  it("serves actors, teams, activity with filters and records its own writes", async () => {
    const { api } = setup();
    expect((await api.actors()).map((a) => a.name)).toContain("Ada Lovelace");
    expect((await api.teams())[0]?.name).toBe("Platform");
    expect((await api.activity({ actor: "actor-ada" })).length).toBe(1);
    expect((await api.activity({ entity: "proj-wiki" })).length).toBe(2);
    expect((await api.activity({ limit: 2 })).length).toBe(2);
    await api.createTask({ title: "Trigger an event" });
    const feed = await api.activity({ limit: 1 });
    expect(feed[0]?.type).toBe("task.created");
  });

  it("serves a project's and a person's timeline events, and 404s unknown ids", async () => {
    const { api } = setup();
    expect((await api.projectEvents("proj-wiki")).map((e) => e.id)).toEqual(["evt-s2", "evt-s1"]);
    expect((await api.actorEvents("actor-ada")).map((e) => e.id)).toEqual(["evt-s2", "evt-s1"]);
    expect(await api.actorEvents("actor-grace")).toEqual([]);
    await expect(api.actorEvents("nope")).rejects.toMatchObject({
      status: 404,
    });
  });

  it("lets only human principals decide approvals", async () => {
    const machine = setup("agent-bot");
    await expect(machine.api.decide("appr-1", "approve")).rejects.toMatchObject({ status: 403 });
    expect(await machine.api.principal()).toBe("machine");

    const human = setup();
    expect(await human.api.principal()).toBe("human");
    const decided = await human.api.decide("appr-1", "approve");
    expect(decided).toMatchObject({
      status: "approved",
      decided_by: "actor-ui",
    });
    await expect(human.api.decide("appr-1", "deny")).rejects.toMatchObject({
      status: 409,
    });
    await expect(human.api.decide("missing", "deny")).rejects.toMatchObject({
      status: 404,
    });
    expect((await human.api.approvals("approved")).length).toBe(2);
    expect((await human.api.approvals("pending")).length).toBe(0);
  });

  it("sends the verify marker on a token check", async () => {
    const seen: Headers[] = [];
    const base = createMockBackend();
    const inner = mockFetch(base);
    const api = createApi({
      baseUrl: "",
      getToken: () => undefined,
      fetch: async (input, init) => {
        seen.push(new Headers(init?.headers));
        return inner(input, init);
      },
    });
    await api.check("t");
    expect(seen[0]?.get("X-KB-Verify")).toBe("1");
  });

  it("treats a capability 403 as unknown, not machine", async () => {
    const api = createApi({
      baseUrl: "",
      getToken: () => "t",
      fetch: async () => new Response("forbidden: missing admin.agents:manage", { status: 403 }),
    });
    expect(await api.principal()).toBe("unknown");
  });

  it("treats a failing probe as an unknown principal", async () => {
    const api = createApi({
      baseUrl: "",
      getToken: () => "t",
      fetch: async () => new Response("nope", { status: 500 }),
    });
    expect(await api.principal()).toBe("unknown");
  });
});

describe("api client error handling", () => {
  const client = (fetchImpl: typeof fetch) =>
    createApi({ baseUrl: "http://x", getToken: () => "t", fetch: fetchImpl });

  it("maps a network failure to status 0", async () => {
    const api = client(async () => {
      throw new TypeError("offline");
    });
    await expect(api.overview()).rejects.toMatchObject({
      status: 0,
      message: expect.stringContaining("Cannot reach"),
    });
  });

  it("maps a schema mismatch to 502", async () => {
    const api = client(async () => new Response(JSON.stringify({ counts: {} }), { status: 200 }));
    await expect(api.overview()).rejects.toMatchObject({ status: 502 });
  });

  it("uses the status text when the error body is empty and sends bearer + json headers", async () => {
    const seen: RequestInit[] = [];
    const api = client(async (_url, init) => {
      seen.push(init ?? {});
      return new Response("", { status: 500, statusText: "Boom" });
    });
    await expect(api.createTask({ title: "x" })).rejects.toMatchObject({
      status: 500,
      message: "Boom",
    });
    expect(seen[0]?.headers).toMatchObject({
      Authorization: "Bearer t",
      "Content-Type": "application/json",
    });
    expect(seen[0]?.method).toBe("POST");
  });

  it("accepts null arrays from Go (nil slices) as empty lists", async () => {
    const api = client(async () => new Response("null", { status: 200 }));
    expect(await api.tasks()).toEqual([]);
  });

  it("parses Go's untagged PascalCase actors", async () => {
    const api = client(
      async () =>
        new Response(
          JSON.stringify([
            {
              ID: "a1",
              Kind: "person",
              DisplayName: "Ada",
              Metadata: null,
              CreatedAt: "2026-06-01T00:00:00Z",
            },
          ]),
          {
            status: 200,
          },
        ),
    );
    expect((await api.actors())[0]).toMatchObject({ id: "a1", name: "Ada" });
  });

  it("builds query strings without empty values", async () => {
    const urls: string[] = [];
    const api = client(async (url) => {
      urls.push(String(url));
      return new Response("[]", { status: 200 });
    });
    await api.tasks({ status: "next", project_id: "" });
    await api.activity({ entity: "e", limit: 5 });
    await api.approvals("pending");
    await api.actorEvents("a 1", { limit: 3 });
    expect(urls).toEqual([
      "http://x/api/v1/tasks?status=next",
      "http://x/api/v1/activity?entity=e&limit=5",
      "http://x/api/v1/approvals?status=pending",
      "http://x/api/v1/actors/a%201/events?limit=3",
    ]);
  });
});

describe("mockFetch", () => {
  it("ignores an unparsable body and delays by the latency", async () => {
    vi.useFakeTimers();
    const backend = createMockBackend({ now: () => NOW });
    const f = mockFetch(backend, 50);
    const pending = f("http://m/api/v1/tasks", {
      method: "POST",
      body: "{not json",
      headers: { Authorization: "Bearer t" },
    });
    await vi.advanceTimersByTimeAsync(50);
    const res = await pending;
    expect(res.status).toBe(400);
    vi.useRealTimers();
  });

  it("answers unknown routes with 404 and wrong methods with 405", async () => {
    const backend = createMockBackend({ now: () => NOW });
    const headers = { Authorization: "Bearer t" };
    const f = mockFetch(backend);
    expect((await f(new URL("http://m/api/v1/nothing"), { headers })).status).toBe(404);
    expect((await f("http://m/api/v1/overview", { method: "POST", headers })).status).toBe(405);
    expect((await f("http://m/api/v1/tasks", { method: "DELETE", headers })).status).toBe(405);
    expect((await f("http://m/api/v1/tasks/task-1", { method: "DELETE", headers })).status).toBe(
      405,
    );
    expect((await f("http://m/api/v1/projects", { method: "DELETE", headers })).status).toBe(405);
    expect(
      (
        await f("http://m/api/v1/approvals/appr-1/other", {
          method: "POST",
          headers,
        })
      ).status,
    ).toBe(404);
    // A Request object carries its own headers.
    expect((await f(new Request("http://m/api/v1/agents", { headers }))).status).toBe(200);
  });
});

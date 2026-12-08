// An in-memory implementation of the shared REST contract, so every screen works without the Go
// backend. It mirrors the backend's rules where the UI depends on them: bearer auth (401), tasks and
// projects CRUD, move, a computed overview, approvals decided by human principals only (403 for a
// machine token), and an activity feed that records the mock's own writes.
//
// Token convention (mock only): a token starting with "agent-" is a machine principal; any other
// non-empty token is human.
import {
  TASK_STATUSES,
  eventDate,
  newsMeta,
  type ActivityEntry,
  type Approval,
  type Company,
  type Connector,
  type Task,
  type TimelineEvent,
} from "../lib/schemas";
import { dueBucket } from "../lib/tasks";
import { seedFixtures, type Fixtures } from "./fixtures";

export interface MockRequest {
  method: string;
  path: string;
  query: URLSearchParams;
  body: unknown;
  token: string | undefined;
}

export interface MockResponse {
  status: number;
  body: unknown;
}

const json = (body: unknown, status = 200): MockResponse => ({ status, body });
const fail = (status: number, message: string): MockResponse => ({ status, body: message });

const limitOf = (q: URLSearchParams): number => Number(q.get("limit")) || 50;

const newestFirst = (events: readonly TimelineEvent[]): TimelineEvent[] =>
  events.toSorted((a, b) => eventDate(b).localeCompare(eventDate(a)));

const isRecord = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);
const str = (v: unknown): string | undefined => (typeof v === "string" ? v : undefined);

const TASK_PATCH_KEYS = [
  "title",
  "notes",
  "status",
  "project_id",
  "assignee_actor_id",
  "waiting_on_actor_id",
  "context",
  "due_at",
  "scheduled_at",
  "position",
] as const;

export interface MockBackend {
  handle: (request: MockRequest) => MockResponse;
  fixtures: () => Fixtures;
}

export function createMockBackend(
  options: { now?: () => Date; seed?: Fixtures } = {},
): MockBackend {
  const clock = options.now ?? (() => new Date());
  let data: Fixtures = options.seed ?? seedFixtures(clock());
  let nextId = 100;
  const newId = (prefix: string): string => `${prefix}-${String((nextId += 1))}`;

  const record = (type: string, kind: string, subjectId: string, summary: string): void => {
    const entry: ActivityEntry = {
      id: newId("ev"),
      type,
      actor_id: "actor-ui",
      actor_name: "You",
      subject_kind: kind,
      subject_id: subjectId,
      occurred_at: clock().toISOString(),
      request_id: newId("req"),
      summary,
      related: [],
    };
    data = { ...data, activity: [entry, ...data.activity] };
  };

  const replaceTask = (task: Task): void => {
    data = { ...data, tasks: data.tasks.map((t) => (t.id === task.id ? task : t)) };
  };

  function overview(): unknown {
    const now = clock();
    const counts = Object.fromEntries(
      TASK_STATUSES.map((s) => [s, data.tasks.filter((t) => t.status === s).length]),
    );
    const open = data.tasks.filter((t) => t.status !== "done");
    return {
      counts: { ...counts, projects: data.projects.length, people: data.actors.length },
      pending_approvals: data.approvals.filter((a) => a.status === "pending").length,
      overdue_tasks: open.filter((t) => dueBucket(t.due_at, now) === "overdue").length,
      due_today: open.filter((t) => dueBucket(t.due_at, now) === "today").length,
      inbox_count: counts["inbox"] ?? 0,
    };
  }

  function listTasks(q: URLSearchParams): MockResponse {
    const status = q.get("status");
    const project = q.get("project_id");
    const assignee = q.get("assignee");
    const before = q.get("due_before");
    return json(
      data.tasks.filter(
        (t) =>
          (!status || t.status === status) &&
          (!project || t.project_id === project) &&
          (!assignee || t.assignee_actor_id === assignee) &&
          (!before || (t.due_at !== undefined && t.due_at < before)),
      ),
    );
  }

  function createTask(body: unknown): MockResponse {
    if (!isRecord(body) || !str(body["title"])?.trim()) return fail(400, "title is required");
    const now = clock().toISOString();
    const status = TASK_STATUSES.find((s) => s === body["status"]) ?? "inbox";
    const position =
      Math.max(0, ...data.tasks.filter((t) => t.status === status).map((t) => t.position)) + 10;
    const task: Task = {
      id: newId("task"),
      title: str(body["title"]) ?? "",
      notes: str(body["notes"]) ?? "",
      status,
      position,
      created_at: now,
      updated_at: now,
      ...(str(body["project_id"]) ? { project_id: str(body["project_id"]) } : {}),
      ...(str(body["assignee_actor_id"])
        ? { assignee_actor_id: str(body["assignee_actor_id"]) }
        : {}),
      ...(str(body["context"]) ? { context: str(body["context"]) } : {}),
      ...(str(body["due_at"]) ? { due_at: str(body["due_at"]) } : {}),
    };
    data = { ...data, tasks: [...data.tasks, task] };
    record("task.created", "task", task.id, `Created '${task.title}'`);
    return json(task, 201);
  }

  function patchTask(id: string, body: unknown): MockResponse {
    const task = data.tasks.find((t) => t.id === id);
    if (!task) return fail(404, "task not found");
    if (!isRecord(body)) return fail(400, "invalid body");
    const merged: Record<string, unknown> = { ...task };
    for (const key of TASK_PATCH_KEYS) {
      if (key in body) {
        if (body[key] === null) Reflect.deleteProperty(merged, key);
        else merged[key] = body[key];
      }
    }
    const next = { ...merged, updated_at: clock().toISOString() } as unknown as Task;
    replaceTask(next);
    record("task.updated", "task", id, `Updated '${next.title}'`);
    return json(next);
  }

  function moveTask(id: string, body: unknown): MockResponse {
    const task = data.tasks.find((t) => t.id === id);
    if (!task) return fail(404, "task not found");
    const status = isRecord(body) ? TASK_STATUSES.find((s) => s === body["status"]) : undefined;
    const position = isRecord(body) ? body["position"] : undefined;
    if (!status || typeof position !== "number")
      return fail(400, "status and position are required");
    const now = clock().toISOString();
    const { completed_at: _drop, ...rest } = task;
    const next: Task = {
      ...rest,
      status,
      position,
      updated_at: now,
      ...(status === "done" ? { completed_at: now } : {}),
    };
    replaceTask(next);
    record("task.moved", "task", id, `Moved '${next.title}' to ${status}`);
    return json(next);
  }

  function decide(id: string, body: unknown, human: boolean): MockResponse {
    if (!human) return fail(403, "forbidden: human principal required");
    const approval = data.approvals.find((a) => a.id === id);
    if (!approval) return fail(404, "approval not found");
    if (approval.status !== "pending") return fail(409, "approval is not pending");
    const decision = isRecord(body) ? body["decision"] : undefined;
    if (decision !== "approve" && decision !== "deny")
      return fail(400, 'decision must be "approve" or "deny"');
    const decided: Approval = {
      ...approval,
      status: decision === "approve" ? "approved" : "denied",
      decided_by: "actor-ui",
      decided_at: clock().toISOString(),
    };
    data = { ...data, approvals: data.approvals.map((a) => (a.id === id ? decided : a)) };
    record(
      `approval.${decided.status}`,
      "approval",
      id,
      `${decision === "approve" ? "Approved" : "Denied"} ${approval.tool}`,
    );
    return json(decided);
  }

  function listCompanies(q: URLSearchParams): MockResponse {
    const needle = (q.get("q") ?? "").trim().toLowerCase();
    const matches = (c: Company): boolean =>
      needle === "" ||
      [c.name, c.normalized_name, ...c.aliases].some((s) => s.toLowerCase().includes(needle));
    return json(
      data.companies
        .filter(matches)
        .toSorted((a, b) => a.name.localeCompare(b.name))
        .slice(0, limitOf(q)),
    );
  }

  function companyProfile(id: string): MockResponse {
    const company = data.companies.find((c) => c.id === id);
    if (!company) return fail(404, "company not found");
    return json({
      company,
      parent: data.companies.find((c) => c.id === company.parent_id) ?? null,
      subsidiaries: data.companies.filter((c) => c.parent_id === id),
      events: newestFirst(
        data.events.filter((e) => newsMeta(e).companies.some((c) => c.id === id)),
      ),
    });
  }

  const replaceConnector = (next: Connector): void => {
    data = { ...data, connectors: data.connectors.map((c) => (c.kind === next.kind ? next : c)) };
  };

  // Home Assistant sync items deleted on one side (mock state, not part of the fixtures).
  let haMarked = [
    {
      kind: "task",
      kb_id: "task-1",
      ha_entity: "todo.house_tasks",
      ha_uid: "u1",
      state: "ha_deleted",
      title: "Milk",
      note: "removed in Home Assistant; the kbase item was kept",
      last_synced_at: "2026-12-01T09:00:00Z",
    },
  ];

  function connectorExtras(
    c: Connector,
    action: string,
    sub: string | undefined,
    m: string,
    body: unknown,
  ): MockResponse | undefined {
    const configured = c.status !== "not_configured";
    if (c.kind === "whatsapp" && action === "qr" && m === "GET")
      return configured
        ? json({ state: "qr", qr: "2@mock", png: "data:image/png;base64,iVBORw0KGgo=" })
        : fail(409, "whatsapp connector is not configured");
    if (c.kind === "signal" && action === "qr" && m === "GET")
      return configured
        ? { status: 200, body: "PNG" }
        : fail(409, "signal connector is not configured");
    if (c.kind === "homeassistant" && action === "sync") {
      if (sub === undefined && m === "GET") return json({ marked: haMarked });
      if (sub === "resolve" && m === "POST") {
        const b = isRecord(body) ? body : {};
        const found = haMarked.some((x) => x.kind === b["kind"] && x.kb_id === b["kb_id"]);
        if (!found) return fail(404, "sync item not found");
        haMarked = haMarked.filter((x) => !(x.kind === b["kind"] && x.kb_id === b["kb_id"]));
        return { status: 204, body: "" };
      }
    }
    return undefined;
  }

  function connectors(
    kind: string | undefined,
    action: string | undefined,
    sub: string | undefined,
    m: string,
    body: unknown,
  ): MockResponse {
    if (kind === undefined)
      return m === "GET" ? json(data.connectors) : fail(405, "method not allowed");
    const c = data.connectors.find((x) => x.kind === kind);
    if (!c) return fail(404, "connector not found");
    if (action !== undefined && action !== "test")
      return connectorExtras(c, action, sub, m, body) ?? fail(404, "not found");
    if (action === "test") {
      if (m !== "POST") return fail(405, "method not allowed");
      const ok = c.status !== "not_configured" && c.status !== "unavailable";
      if (ok) {
        // As the server: a check on a configured account stores its result.
        replaceConnector({
          ...c,
          status: "ok",
          last_checked_at: new Date().toISOString(),
          last_error: undefined,
        });
      }
      return json({ ok, message: ok ? "Connection works." : "Not configured." });
    }
    if (m !== "PUT" && m !== "DELETE") return fail(405, "method not allowed");
    if (!c.updatable) return fail(403, "connector is read-only");
    if (m === "DELETE") {
      replaceConnector({
        ...c,
        status: "not_configured",
        config: {},
        configured_secrets: [],
        last_checked_at: undefined,
        last_error: undefined,
      });
      record("connector.removed", "connector", kind, `Removed ${c.label}`);
      return { status: 204, body: "" };
    }
    const sent = isRecord(body) && isRecord(body["config"]) ? body["config"] : undefined;
    if (!sent) return fail(400, "config is required");
    const config = { ...c.config };
    const secrets = new Set(c.configured_secrets);
    for (const f of c.fields) {
      const v = str(sent[f.key]);
      if (v === undefined) continue;
      if (f.secret) {
        if (v !== "") secrets.add(f.key);
      } else config[f.key] = v;
    }
    const next: Connector = {
      ...c,
      config,
      configured_secrets: [...secrets],
      status: "configured",
    };
    replaceConnector(next);
    record("connector.updated", "connector", kind, `Updated ${c.label}`);
    return json(next);
  }

  function handle(req: MockRequest): MockResponse {
    if (!req.token) return fail(401, "unauthorized");
    const human = !req.token.startsWith("agent-");
    const parts = req.path
      .replace(/^\/api\/v1\//, "")
      .split("/")
      .filter(Boolean);
    const [resource, id, action, sub] = parts;
    const m = req.method.toUpperCase();

    switch (resource) {
      case "overview":
        return m === "GET" ? json(overview()) : fail(405, "method not allowed");
      case "tasks":
        if (id === undefined) {
          if (m === "GET") return listTasks(req.query);
          return m === "POST" ? createTask(req.body) : fail(405, "method not allowed");
        }
        if (action === "move" && m === "POST") return moveTask(id, req.body);
        if (m === "PATCH") return patchTask(id, req.body);
        {
          const task = data.tasks.find((t) => t.id === id);
          return m === "GET"
            ? task
              ? json(task)
              : fail(404, "task not found")
            : fail(405, "method not allowed");
        }
      case "projects":
        if (id === undefined) {
          if (m === "GET") return json(data.projects);
          if (m === "POST" && isRecord(req.body) && str(req.body["name"])?.trim()) {
            const now = clock().toISOString();
            const project = {
              id: newId("proj"),
              name: str(req.body["name"]) ?? "",
              status: "active" as const,
              description: str(req.body["description"]) ?? "",
              metadata: {},
              created_at: now,
              updated_at: now,
            };
            data = { ...data, projects: [...data.projects, project] };
            record("project.created", "project", project.id, `Created project '${project.name}'`);
            return json(project, 201);
          }
          return fail(
            m === "POST" ? 400 : 405,
            m === "POST" ? "name is required" : "method not allowed",
          );
        }
        {
          const project = data.projects.find((p) => p.id === id);
          if (!project) return fail(404, "project not found");
          if (action === "events")
            return m === "GET"
              ? json(
                  newestFirst(data.events.filter((e) => newsMeta(e).project_id === id)).slice(
                    0,
                    limitOf(req.query),
                  ),
                )
              : fail(405, "method not allowed");
          if (m === "PATCH" && isRecord(req.body)) {
            const next = {
              ...project,
              ...req.body,
              updated_at: clock().toISOString(),
            } as typeof project;
            data = { ...data, projects: data.projects.map((p) => (p.id === id ? next : p)) };
            record("project.updated", "project", id, `Updated project '${next.name}'`);
            return json(next);
          }
          return m === "GET" ? json(project) : fail(405, "method not allowed");
        }
      case "companies":
        if (m !== "GET") return fail(405, "method not allowed");
        return id === undefined ? listCompanies(req.query) : companyProfile(id);
      case "actors":
        if (id !== undefined && action === "events") {
          if (m !== "GET") return fail(405, "method not allowed");
          if (!data.actors.some((a) => a.id === id) && !data.teams.some((x) => x.id === id))
            return fail(404, "not found");
          const linked = data.events.filter((e) => {
            const ids: unknown = e.metadata["actor_ids"];
            return Array.isArray(ids) && ids.includes(id);
          });
          return json(newestFirst(linked).slice(0, limitOf(req.query)));
        }
        // The wire shape of the Go struct, not the UI's normalised one.
        return json(data.actors.map(({ name, ...rest }) => ({ ...rest, display_name: name })));
      case "teams":
        return json(data.teams);
      case "approvals": {
        if (id === undefined) {
          const status = req.query.get("status");
          return json(data.approvals.filter((a) => !status || a.status === status));
        }
        return action === "decision" && m === "POST"
          ? decide(id, req.body, human)
          : fail(404, "not found");
      }
      case "activity": {
        const limit = Number(req.query.get("limit")) || 50;
        const entity = req.query.get("entity");
        const actor = req.query.get("actor");
        return json(
          data.activity
            .filter(
              (e) =>
                (!entity || e.subject_id === entity || e.related.some((r) => r.id === entity)) &&
                (!actor || e.actor_id === actor),
            )
            .slice(0, limit),
        );
      }
      case "connectors":
        return connectors(id, action, sub, m, req.body);
      case "agents":
        return human
          ? json([{ id: "actor-ui", name: "human-ui", kind: "human", status: "active" }])
          : fail(403, "forbidden: human principal required");
      default:
        return fail(404, "not found");
    }
  }

  return { handle, fixtures: () => data };
}

/** A fetch backed by a mock backend: what the client uses under VITE_API_MOCK=1 and in tests. */
export function mockFetch(backend: MockBackend, latencyMs = 0): typeof fetch {
  return async (input, init) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      "http://mock.local",
    );
    const headers = new Headers(
      init?.headers ?? (input instanceof Request ? input.headers : undefined),
    );
    const auth = headers.get("Authorization");
    let body: unknown;
    if (typeof init?.body === "string") {
      try {
        body = JSON.parse(init.body);
      } catch {
        body = undefined;
      }
    }
    if (latencyMs > 0) await new Promise((r) => setTimeout(r, latencyMs));
    const result = backend.handle({
      method: init?.method ?? "GET",
      path: url.pathname,
      query: url.searchParams,
      body,
      token: auth?.startsWith("Bearer ") ? auth.slice(7) : undefined,
    });
    if (result.status === 204) return new Response(null, { status: 204 });
    const isText = typeof result.body === "string";
    return new Response(isText ? String(result.body) : JSON.stringify(result.body), {
      status: result.status,
      headers: { "Content-Type": isText ? "text/plain" : "application/json" },
    });
  };
}

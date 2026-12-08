import { describe, expect, it } from "vitest";
import {
  activitySchema,
  actorSchema,
  approvalSchema,
  overviewSchema,
  projectSchema,
  taskSchema,
  teamSchema,
} from "../../src/lib/schemas";

const TS = "2026-06-01T08:00:00Z";

describe("taskSchema", () => {
  const base = {
    id: "t1",
    title: "Write ADR",
    notes: "",
    status: "next",
    position: 1.5,
    created_at: TS,
    updated_at: TS,
  };

  it("accepts the shared contract with optional fields absent", () => {
    expect(taskSchema.parse(base)).toMatchObject({ id: "t1", status: "next", position: 1.5 });
  });
  it("treats null optionals (Go omits or nulls them) as undefined", () => {
    const t = taskSchema.parse({ ...base, project_id: null, due_at: null, context: null });
    expect(t.project_id).toBeUndefined();
    expect(t.due_at).toBeUndefined();
    expect(t.context).toBeUndefined();
  });
  it("keeps present optionals", () => {
    const t = taskSchema.parse({ ...base, project_id: "p1", assignee_actor_id: "a1", due_at: TS });
    expect(t).toMatchObject({ project_id: "p1", assignee_actor_id: "a1", due_at: TS });
  });
  it("rejects an unknown status", () => {
    expect(taskSchema.safeParse({ ...base, status: "doing" }).success).toBe(false);
  });
  it("rejects a non-RFC3339 time", () => {
    expect(taskSchema.safeParse({ ...base, due_at: "tomorrow" }).success).toBe(false);
  });
  it("defaults missing notes to an empty string", () => {
    const { notes: _notes, ...rest } = base;
    expect(taskSchema.parse(rest).notes).toBe("");
  });
});

describe("projectSchema", () => {
  it("accepts a project and defaults metadata to {}", () => {
    const p = projectSchema.parse({
      id: "p1",
      name: "Homelab",
      status: "active",
      description: "",
      created_at: TS,
      updated_at: TS,
    });
    expect(p.metadata).toEqual({});
  });
  it("rejects an unknown status", () => {
    expect(
      projectSchema.safeParse({
        id: "p",
        name: "n",
        status: "x",
        description: "",
        created_at: TS,
        updated_at: TS,
      }).success,
    ).toBe(false);
  });
});

describe("overviewSchema", () => {
  it("accepts the contract shape", () => {
    const o = overviewSchema.parse({
      counts: {
        inbox: 1,
        next: 2,
        in_progress: 8,
        waiting: 3,
        someday: 4,
        done: 5,
        projects: 6,
        people: 7,
      },
      pending_approvals: 1,
      overdue_tasks: 2,
      due_today: 3,
      inbox_count: 1,
    });
    expect(o.counts.people).toBe(7);
    expect(o.counts.in_progress).toBe(8);
  });
  it("reads an older backend without in_progress as zero", () => {
    const o = overviewSchema.parse({
      counts: { inbox: 1, next: 2, waiting: 3, someday: 4, done: 5, projects: 6, people: 7 },
      pending_approvals: 0,
      overdue_tasks: 0,
      due_today: 0,
      inbox_count: 1,
    });
    expect(o.counts.in_progress).toBe(0);
  });
  it("rejects negative or missing counts", () => {
    expect(overviewSchema.safeParse({ counts: {}, pending_approvals: 0 }).success).toBe(false);
  });
});

describe("actor and team schemas", () => {
  it("accepts snake_case", () => {
    expect(
      actorSchema.parse({ id: "a", kind: "person", display_name: "Ada", created_at: TS }),
    ).toMatchObject({
      id: "a",
      name: "Ada",
    });
  });
  it("normalises the Go struct's untagged PascalCase fields", () => {
    expect(
      actorSchema.parse({
        ID: "a",
        Kind: "person",
        DisplayName: "Ada",
        Metadata: null,
        CreatedAt: TS,
      }),
    ).toMatchObject({ id: "a", kind: "person", name: "Ada", metadata: {} });
    expect(
      teamSchema.parse({ ID: "t", OrgID: "o", Name: "Platform", CreatedAt: TS, UpdatedAt: TS }),
    ).toMatchObject({
      id: "t",
      org_id: "o",
      name: "Platform",
    });
  });
});

describe("approvalSchema", () => {
  it("accepts a pending approval with free-form args", () => {
    const a = approvalSchema.parse({
      id: "ap1",
      agent_id: "ag1",
      tool: "gmail.send",
      capability: "gmail.send",
      args: { to: "x@example.com" },
      status: "pending",
      created_at: TS,
      expires_at: TS,
    });
    expect(a.args).toEqual({ to: "x@example.com" });
  });
  it("rejects an unknown status", () => {
    expect(
      approvalSchema.safeParse({
        id: "1",
        agent_id: "a",
        tool: "t",
        capability: "c",
        status: "weird",
        created_at: TS,
        expires_at: TS,
      }).success,
    ).toBe(false);
  });
});

describe("activitySchema", () => {
  it("defaults related to an empty list", () => {
    const e = activitySchema.parse({
      id: "e1",
      type: "task.moved",
      actor_id: "a",
      actor_name: "Ada",
      subject_kind: "task",
      subject_id: "t1",
      occurred_at: TS,
      request_id: "r",
      summary: "Moved task",
    });
    expect(e.related).toEqual([]);
  });
  it("accepts related entities", () => {
    const e = activitySchema.parse({
      id: "e1",
      type: "x",
      actor_id: "a",
      actor_name: "Ada",
      subject_kind: "project",
      subject_id: "p1",
      occurred_at: TS,
      request_id: "r",
      summary: "s",
      related: [{ kind: "task", id: "t1", name: "Do it" }],
    });
    expect(e.related[0]?.kind).toBe("task");
  });
});

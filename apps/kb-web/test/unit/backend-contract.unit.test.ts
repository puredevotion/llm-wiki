// The fixtures under test/fixtures/backend are verbatim responses of the merged Go backend
// (kbase-server, local run: projects, tasks, overview, actors, teams, approvals and the activity
// feed with task.* and project.* events). Parsing them with the zod schemas pins the web contract
// to what the server really sends. Refresh them by re-running the curl walk-through in the
// integration notes when the backend JSON changes.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import {
  activitySchema,
  actorSchema,
  approvalSchema,
  list,
  overviewSchema,
  projectSchema,
  taskSchema,
  teamSchema,
} from "../../src/lib/schemas";

const load = (name: string): unknown =>
  JSON.parse(readFileSync(`test/fixtures/backend/${name}.json`, "utf8"));

describe("real backend JSON", () => {
  it("parses a created task and the task list", () => {
    const task = taskSchema.parse(load("task_create"));
    expect(task.status).toBe("inbox");
    expect(task.project_id).toMatch(/^proj_/);
    expect(task.due_at).toBeDefined();
    expect(task.completed_at).toBeUndefined();
    expect(list(taskSchema).parse(load("task_list")).length).toBeGreaterThan(1);
  });

  it("parses projects", () => {
    expect(projectSchema.parse(load("proj_create")).name).toBe("Website");
    expect(list(projectSchema).parse(load("proj_list"))).toHaveLength(1);
  });

  it("parses the overview", () => {
    const o = overviewSchema.parse(load("overview"));
    expect(o.counts.inbox).toBe(o.inbox_count);
    expect(o.overdue_tasks).toBe(1);
  });

  it("parses the PascalCase actors, a null team list and an empty approval queue", () => {
    const actors = list(actorSchema).parse(load("actors"));
    expect(actors.map((a) => a.name)).toEqual(["admin", "owner"]);
    expect(actors[1]?.kind).toBe("person");
    expect(list(teamSchema).parse(load("teams"))).toEqual([]);
    expect(list(approvalSchema).parse(load("approvals"))).toEqual([]);
  });

  it("parses the who/what/when activity chain with related project and task", () => {
    const rows = list(activitySchema).parse(load("activity"));
    const types = rows.map((r) => r.type);
    for (const t of [
      "task.created",
      "task.moved",
      "task.completed",
      "project.created",
      "project.updated",
    ]) {
      expect(types).toContain(t);
    }
    const done = rows.find((r) => r.type === "task.completed");
    expect(done?.actor_name).toBe("owner");
    expect(done?.related.map((r) => r.kind).toSorted()).toEqual(["project", "task"]);
  });
});

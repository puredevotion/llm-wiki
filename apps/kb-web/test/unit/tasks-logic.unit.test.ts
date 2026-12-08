import { describe, expect, it } from "vitest";
import {
  applyMove,
  columnAtPoint,
  dueBucket,
  filterTasks,
  groupByStatus,
  indexAtY,
  neighbourStatus,
  planMove,
  taskContexts,
} from "../../src/lib/tasks";
import { makeTask } from "../support/factories";

const NOW = new Date("2026-06-10T10:00:00Z");

describe("groupByStatus", () => {
  it("returns every column, ordered by position", () => {
    const tasks = [
      makeTask({ id: "a", status: "next", position: 2 }),
      makeTask({ id: "b", status: "next", position: 1 }),
      makeTask({ id: "c", status: "done", position: 1 }),
    ];
    const groups = groupByStatus(tasks);
    expect(Object.keys(groups)).toEqual([
      "inbox",
      "next",
      "in_progress",
      "waiting",
      "someday",
      "done",
    ]);
    expect(groups.next.map((t) => t.id)).toEqual(["b", "a"]);
    expect(groups.inbox).toEqual([]);
  });
});

describe("planMove", () => {
  const tasks = [
    makeTask({ id: "a", status: "next", position: 10 }),
    makeTask({ id: "b", status: "next", position: 20 }),
    makeTask({ id: "c", status: "waiting", position: 5 }),
  ];

  it("lands between two neighbours", () => {
    expect(planMove(tasks, "c", "next", 1)).toEqual({ status: "next", position: 15 });
  });
  it("lands at the top", () => {
    expect(planMove(tasks, "c", "next", 0)).toEqual({ status: "next", position: 9 });
  });
  it("lands at the bottom", () => {
    expect(planMove(tasks, "c", "next", 2)).toEqual({ status: "next", position: 21 });
  });
  it("clamps an out-of-range index to the end", () => {
    expect(planMove(tasks, "c", "next", 99)).toEqual({ status: "next", position: 21 });
  });
  it("starts an empty column at 1000", () => {
    expect(planMove(tasks, "a", "someday", 0)).toEqual({ status: "someday", position: 1000 });
  });
  it("ignores the moving task when reordering inside its own column", () => {
    // Moving "a" to index 1 of [a, b] means below b.
    expect(planMove(tasks, "a", "next", 1)).toEqual({ status: "next", position: 21 });
  });
  it("keeps the position when a task is moved to the place it already holds", () => {
    expect(planMove(tasks, "a", "next", 0)).toEqual({ status: "next", position: 10 });
    expect(planMove(tasks, "b", "next", 1)).toEqual({ status: "next", position: 20 });
  });
  it("throws for an unknown task", () => {
    expect(() => planMove(tasks, "zzz", "next", 0)).toThrow(/unknown task/);
  });
});

describe("applyMove", () => {
  it("updates status and position without mutating the input", () => {
    const tasks = [makeTask({ id: "a", status: "inbox", position: 1 })];
    const frozen = Object.freeze([...tasks]);
    const next = applyMove(frozen, "a", { status: "next", position: 3 }, NOW);
    expect(next[0]).toMatchObject({ status: "next", position: 3 });
    expect(tasks[0]?.status).toBe("inbox");
  });
  it("stamps completed_at when moving to done and clears it when leaving", () => {
    const base = [makeTask({ id: "a", status: "next" })];
    const done = applyMove(base, "a", { status: "done", position: 1 }, NOW);
    expect(done[0]?.completed_at).toBe(NOW.toISOString());
    const reopened = applyMove(done, "a", { status: "next", position: 1 }, NOW);
    expect(reopened[0]?.completed_at).toBeUndefined();
  });
  it("leaves other tasks untouched", () => {
    const a = makeTask({ id: "a" });
    const b = makeTask({ id: "b" });
    const next = applyMove([a, b], "a", { status: "next", position: 2 }, NOW);
    expect(next[1]).toBe(b);
  });
});

describe("neighbourStatus (keyboard move)", () => {
  it("steps right and left through the columns", () => {
    expect(neighbourStatus("inbox", 1)).toBe("next");
    expect(neighbourStatus("next", 1)).toBe("in_progress");
    expect(neighbourStatus("in_progress", 1)).toBe("waiting");
    expect(neighbourStatus("done", -1)).toBe("someday");
  });
  it("stops at the ends", () => {
    expect(neighbourStatus("inbox", -1)).toBeUndefined();
    expect(neighbourStatus("done", 1)).toBeUndefined();
  });
});

describe("dueBucket", () => {
  it("classifies due dates relative to now", () => {
    expect(dueBucket(undefined, NOW)).toBe("none");
    expect(dueBucket("2026-06-09T08:00:00Z", NOW)).toBe("overdue");
    expect(dueBucket("2026-06-10T23:00:00Z", NOW)).toBe("today");
    expect(dueBucket("2026-06-14T12:00:00Z", NOW)).toBe("week");
    expect(dueBucket("2026-07-14T12:00:00Z", NOW)).toBe("later");
  });
});

describe("filterTasks", () => {
  const tasks = [
    makeTask({
      id: "1",
      project_id: "p1",
      assignee_actor_id: "u1",
      context: "@home",
      due_at: "2026-06-09T08:00:00Z",
    }),
    makeTask({
      id: "2",
      project_id: "p2",
      waiting_on_actor_id: "u2",
      context: "@work",
      due_at: "2026-06-10T22:00:00Z",
    }),
    makeTask({ id: "3", project_id: "p1", context: "@home" }),
  ];
  const ids = (list: readonly { id: string }[]): string[] => list.map((t) => t.id);

  it("returns everything for empty filters", () => {
    expect(ids(filterTasks(tasks, {}, NOW))).toEqual(["1", "2", "3"]);
  });
  it("filters by project", () => {
    expect(ids(filterTasks(tasks, { project: "p1" }, NOW))).toEqual(["1", "3"]);
  });
  it("filters by person on assignee or waiting-on", () => {
    expect(ids(filterTasks(tasks, { person: "u1" }, NOW))).toEqual(["1"]);
    expect(ids(filterTasks(tasks, { person: "u2" }, NOW))).toEqual(["2"]);
  });
  it("filters by context", () => {
    expect(ids(filterTasks(tasks, { context: "@home" }, NOW))).toEqual(["1", "3"]);
  });
  it("filters by due bucket", () => {
    expect(ids(filterTasks(tasks, { due: "overdue" }, NOW))).toEqual(["1"]);
    expect(ids(filterTasks(tasks, { due: "today" }, NOW))).toEqual(["2"]);
    expect(ids(filterTasks(tasks, { due: "none" }, NOW))).toEqual(["3"]);
  });
  it("combines filters with AND", () => {
    expect(
      ids(filterTasks(tasks, { project: "p1", context: "@home", due: "overdue" }, NOW)),
    ).toEqual(["1"]);
  });
  it("does not treat done tasks as overdue", () => {
    const done = makeTask({ id: "d", status: "done", due_at: "2026-06-01T00:00:00Z" });
    expect(filterTasks([done], { due: "overdue" }, NOW)).toEqual([]);
  });
});

describe("taskContexts", () => {
  it("lists distinct contexts sorted", () => {
    const tasks = [
      makeTask({ context: "@work" }),
      makeTask({ context: "@home" }),
      makeTask({ context: "@work" }),
      makeTask({}),
    ];
    expect(taskContexts(tasks)).toEqual(["@home", "@work"]);
  });
});

describe("pointer geometry", () => {
  const rects = [
    { status: "inbox" as const, left: 0, right: 100, top: 0, bottom: 400 },
    { status: "next" as const, left: 110, right: 210, top: 0, bottom: 400 },
  ];
  it("finds the column under the pointer", () => {
    expect(columnAtPoint(rects, 150, 50)).toBe("next");
    expect(columnAtPoint(rects, 5, 399)).toBe("inbox");
  });
  it("snaps to the nearest column when between or outside", () => {
    expect(columnAtPoint(rects, 105, 50)).toBe("inbox");
    expect(columnAtPoint(rects, 900, 50)).toBe("next");
    expect(columnAtPoint(rects, -50, 50)).toBe("inbox");
  });
  it("returns undefined without columns", () => {
    expect(columnAtPoint([], 1, 1)).toBeUndefined();
  });
  it("finds the insert index from card midpoints", () => {
    const cards = [
      { top: 0, bottom: 40 },
      { top: 50, bottom: 90 },
    ];
    expect(indexAtY(cards, 10)).toBe(0);
    expect(indexAtY(cards, 60)).toBe(1);
    expect(indexAtY(cards, 200)).toBe(2);
    expect(indexAtY([], 5)).toBe(0);
  });
});

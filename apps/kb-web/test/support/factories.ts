import type { Task } from "../../src/lib/schemas";

let counter = 0;

/** A valid task with defaults; every field may be overridden. */
export function makeTask(overrides: Partial<Task> = {}): Task {
  counter += 1;
  return {
    id: `t-${String(counter)}`,
    title: `Task ${String(counter)}`,
    notes: "",
    status: "inbox",
    position: counter,
    created_at: "2026-06-01T08:00:00Z",
    updated_at: "2026-06-01T08:00:00Z",
    ...overrides,
  };
}

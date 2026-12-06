// Tasks: list and GTD board over the same data, with filters (project, person, context, due) kept in
// the URL so a link such as #/tasks?due=overdue opens the right view.
import { useState } from "react";
import { useApp } from "../lib/app";
import { useDirectory } from "../lib/directory";
import { hrefFor, navigate, useRoute } from "../lib/router";
import { filterTasks, taskContexts, type DueFilter } from "../lib/tasks";
import { useTasks } from "../lib/useTasks";
import { ErrorNote, Loading, Page, XStack } from "../ui/kit";
import { TaskBoard } from "./tasks/TaskBoard";
import { TaskList } from "./tasks/TaskList";

const DUE_OPTIONS: ReadonlyArray<[DueFilter, string]> = [
  ["any", "Any due date"],
  ["overdue", "Overdue"],
  ["today", "Due today"],
  ["week", "Next 7 days"],
  ["later", "Later"],
  ["none", "No due date"],
];

export function TasksScreen(): React.JSX.Element {
  const route = useRoute();
  const { now } = useApp();
  const store = useTasks();
  const directory = useDirectory();
  const [title, setTitle] = useState("");
  const view = route.query.get("view") === "list" ? "list" : "board";
  const filters = {
    project: route.query.get("project") ?? undefined,
    person: route.query.get("person") ?? undefined,
    context: route.query.get("context") ?? undefined,
    due: (DUE_OPTIONS.find(([k]) => k === route.query.get("due"))?.[0] ?? undefined) as
      | DueFilter
      | undefined,
  };
  const visible = filterTasks(store.tasks, filters, now());

  function setParam(key: string, value: string | undefined): void {
    const next: Record<string, string | undefined> = {
      view,
      project: filters.project,
      person: filters.person,
      context: filters.context,
      due: filters.due,
      [key]: value || undefined,
    };
    navigate("/tasks", next);
  }

  async function add(event: React.FormEvent): Promise<void> {
    event.preventDefault();
    const t = title.trim();
    if (t === "") return;
    setTitle("");
    await store.create({
      title: t,
      status: "inbox",
      ...(filters.project ? { project_id: filters.project } : {}),
    });
  }

  const filtered = Object.values(filters).some(Boolean);
  return (
    <Page
      title="Tasks"
      subtitle={`${String(visible.length)} of ${String(store.tasks.length)} tasks`}
      actions={
        <div role="group" aria-label="View" className="kb-row">
          <a
            className={`kb-btn small ${view === "board" ? "primary" : ""}`}
            href={hrefFor("/tasks", { ...filters, view: "board" })}
            aria-current={view === "board" ? "true" : undefined}
            style={{ display: "inline-flex", alignItems: "center", textDecoration: "none" }}
          >
            Board
          </a>
          <a
            className={`kb-btn small ${view === "list" ? "primary" : ""}`}
            href={hrefFor("/tasks", { ...filters, view: "list" })}
            aria-current={view === "list" ? "true" : undefined}
            style={{ display: "inline-flex", alignItems: "center", textDecoration: "none" }}
          >
            List
          </a>
        </div>
      }
    >
      <form className="kb-row" onSubmit={(e) => void add(e)} aria-label="Add task">
        <label className="kb-label" style={{ flex: "1 1 240px" }}>
          New task
          <input
            className="kb-input"
            value={title}
            placeholder="Capture to the inbox…"
            onChange={(e) => setTitle(e.target.value)}
          />
        </label>
        <button type="submit" className="kb-btn primary" style={{ alignSelf: "flex-end" }}>
          Add
        </button>
      </form>

      <XStack gap="3" flexWrap="wrap" role="group" aria-label="Filters">
        <label className="kb-label">
          Project
          <select
            className="kb-select"
            value={filters.project ?? ""}
            onChange={(e) => setParam("project", e.target.value)}
          >
            <option value="">All projects</option>
            {directory.projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        </label>
        <label className="kb-label">
          Person
          <select
            className="kb-select"
            value={filters.person ?? ""}
            onChange={(e) => setParam("person", e.target.value)}
          >
            <option value="">Everyone</option>
            {directory.actors.map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}
              </option>
            ))}
          </select>
        </label>
        <label className="kb-label">
          Context
          <select
            className="kb-select"
            value={filters.context ?? ""}
            onChange={(e) => setParam("context", e.target.value)}
          >
            <option value="">Any context</option>
            {taskContexts(store.tasks).map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
        </label>
        <label className="kb-label">
          Due
          <select
            className="kb-select"
            value={filters.due ?? "any"}
            onChange={(e) => setParam("due", e.target.value === "any" ? undefined : e.target.value)}
          >
            {DUE_OPTIONS.map(([key, label]) => (
              <option key={key} value={key}>
                {label}
              </option>
            ))}
          </select>
        </label>
        {filtered ? (
          <a
            className="kb-btn small"
            style={{
              alignSelf: "flex-end",
              display: "inline-flex",
              alignItems: "center",
              textDecoration: "none",
            }}
            href={hrefFor("/tasks", { view })}
          >
            Clear filters
          </a>
        ) : null}
      </XStack>

      {store.error ? <ErrorNote message={store.error} onRetry={store.reload} /> : null}
      {store.loading && store.tasks.length === 0 ? (
        <Loading />
      ) : view === "board" ? (
        <TaskBoard tasks={visible} directory={directory} move={store.move} now={now()} />
      ) : (
        <TaskList tasks={visible} directory={directory} move={store.move} now={now()} />
      )}
    </Page>
  );
}

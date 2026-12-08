// Projects: a list with quick create, and a detail with tasks (by column), people involved,
// a timeline of its events (sessions, meetings, decisions) and notes (the description).
import { useState } from "react";
import { useApi } from "../lib/app";
import { useDirectory } from "../lib/directory";
import { hrefFor } from "../lib/router";
import { projectStatusSchema, type ProjectStatus } from "../lib/schemas";
import { STATUS_LABEL, groupByStatus } from "../lib/tasks";
import { useNewsCounts } from "../lib/useNewsCounts";
import { useQuery } from "../lib/useQuery";
import { EventList } from "./Companies";
import { TimelineList } from "./Timeline";
import {
  Chip,
  Empty,
  ErrorNote,
  H2,
  Loading,
  Muted,
  Page,
  ProjectStatusChip,
  TaskStatusChip,
  Text,
  XStack,
  YStack,
} from "../ui/kit";
import { TASK_STATUSES } from "../lib/schemas";

const eventsLabel = (n: number): string => `${String(n)} ${n === 1 ? "event" : "events"}`;

export function ProjectsScreen(): React.JSX.Element {
  const api = useApi();
  const projects = useQuery(() => api.projects(), [api]);
  const tasks = useQuery(() => api.tasks(), [api]);
  const news = useNewsCounts(
    api,
    (projects.data ?? []).map((p) => p.id),
  );
  const [name, setName] = useState("");
  const [error, setError] = useState<string | undefined>(undefined);

  async function create(event: React.FormEvent): Promise<void> {
    event.preventDefault();
    const n = name.trim();
    if (n === "") return;
    try {
      await api.createProject({ name: n });
      setName("");
      projects.reload();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not create the project");
    }
  }

  const openCount = (id: string): number =>
    (tasks.data ?? []).filter((t) => t.project_id === id && t.status !== "done").length;

  return (
    <Page title="Projects" subtitle={`${String(projects.data?.length ?? 0)} projects`}>
      <form className="kb-row" onSubmit={(e) => void create(e)} aria-label="Add project">
        <label className="kb-label" style={{ flex: "1 1 240px" }}>
          New project
          <input
            className="kb-input"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="Project name"
          />
        </label>
        <button type="submit" className="kb-btn primary" style={{ alignSelf: "flex-end" }}>
          Create
        </button>
      </form>
      {error ? <ErrorNote message={error} /> : null}
      {projects.error ? <ErrorNote message={projects.error} onRetry={projects.reload} /> : null}
      {projects.loading && projects.data === undefined ? <Loading /> : null}
      {projects.data?.length === 0 ? <Empty>No projects yet.</Empty> : null}
      <ul className="kb-list">
        {(projects.data ?? []).map((p) => (
          <li key={p.id}>
            <a className="kb-card" href={hrefFor(`/projects/${encodeURIComponent(p.id)}`)}>
              <YStack gap="2">
                <XStack gap="3" alignItems="center" justifyContent="space-between" flexWrap="wrap">
                  <Text fontFamily="heading" fontSize="6" fontWeight="600" color="text">
                    {p.name}
                  </Text>
                  <ProjectStatusChip status={p.status} />
                </XStack>
                {p.description ? <Muted>{p.description}</Muted> : null}
                <Muted>
                  {openCount(p.id)} open tasks
                  {news.data?.[p.id] ? ` · ${eventsLabel(news.data[p.id] ?? 0)}` : ""}
                </Muted>
              </YStack>
            </a>
          </li>
        ))}
      </ul>
    </Page>
  );
}

export function ProjectDetailScreen({ id }: { id: string }): React.JSX.Element {
  const api = useApi();
  const directory = useDirectory();
  const project = useQuery(() => api.project(id), [api, id]);
  const tasks = useQuery(() => api.tasks({ project_id: id }), [api, id]);
  const news = useQuery(() => api.projectEvents(id, { limit: 50 }), [api, id]);
  const [error, setError] = useState<string | undefined>(undefined);

  if (project.error)
    return (
      <Page title="Project">
        <ErrorNote message={project.error} onRetry={project.reload} />
      </Page>
    );
  const p = project.data;
  if (p === undefined)
    return (
      <Page title="Project">
        <Loading />
      </Page>
    );

  // Feed projects hold news items (newest first, own section); everything else is the
  // project's own timeline of sessions, meetings and decisions.
  const allEvents = news.data ?? [];
  const newsItems = allEvents.filter((e) => e.kind === "news");
  const timeline = allEvents.filter((e) => e.kind !== "news");
  const columns = groupByStatus(tasks.data ?? []);
  const people = [
    ...new Set(
      (tasks.data ?? [])
        .flatMap((t) => [t.assignee_actor_id, t.waiting_on_actor_id])
        .filter((x): x is string => x !== undefined),
    ),
  ];

  async function setStatus(status: ProjectStatus): Promise<void> {
    try {
      await api.updateProject(id, { status });
      project.reload();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not update the project");
    }
  }

  return (
    <Page
      title={p.name}
      subtitle="Project"
      actions={
        <label className="kb-label">
          Status
          <select
            className="kb-select"
            value={p.status}
            onChange={(e) => {
              const parsed = projectStatusSchema.safeParse(e.target.value);
              if (parsed.success) void setStatus(parsed.data);
            }}
          >
            {projectStatusSchema.options.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
        </label>
      }
    >
      <a href={hrefFor("/projects")}>All projects</a>
      {error ? <ErrorNote message={error} /> : null}
      <section aria-label="Notes">
        <YStack gap="2">
          <H2>Notes</H2>
          {p.description ? <Text color="text">{p.description}</Text> : <Muted>No notes yet.</Muted>}
        </YStack>
      </section>
      {newsItems.length > 0 ? (
        <section aria-label="News">
          <YStack gap="3">
            <H2>News</H2>
            <EventList events={newsItems} label="News items" />
          </YStack>
        </section>
      ) : null}
      <section aria-label="Project tasks">
        <YStack gap="3">
          <XStack justifyContent="space-between" alignItems="center">
            <H2>Tasks</H2>
            <a href={hrefFor("/tasks", { project: id, view: "board" })}>Open on board</a>
          </XStack>
          {(tasks.data ?? []).length === 0 ? <Empty>No tasks in this project.</Empty> : null}
          {TASK_STATUSES.filter((s) => columns[s].length > 0).map((s) => (
            <YStack key={s} gap="2">
              <Muted>{STATUS_LABEL[s]}</Muted>
              <ul className="kb-list">
                {columns[s].map((t) => (
                  <li key={t.id} className="kb-card">
                    <XStack gap="3" alignItems="center">
                      <TaskStatusChip status={t.status} />
                      <Text color="text">{t.title}</Text>
                    </XStack>
                  </li>
                ))}
              </ul>
            </YStack>
          ))}
        </YStack>
      </section>
      <section aria-label="People">
        <YStack gap="2">
          <H2>People</H2>
          {people.length === 0 ? <Muted>Nobody is assigned yet.</Muted> : null}
          <XStack gap="2" flexWrap="wrap">
            {people.map((a) => (
              <a key={a} href={hrefFor(`/people/${encodeURIComponent(a)}`)}>
                <Chip tone="primary">{directory.actorName(a)}</Chip>
              </a>
            ))}
          </XStack>
        </YStack>
      </section>
      {newsItems.length > 0 && timeline.length === 0 ? null : (
        <section aria-label="Project timeline">
          <YStack gap="3">
            <H2>Timeline</H2>
            {news.loading && news.data === undefined ? (
              <Loading />
            ) : (
              <TimelineList events={timeline} label="Project timeline events" />
            )}
          </YStack>
        </section>
      )}
    </Page>
  );
}

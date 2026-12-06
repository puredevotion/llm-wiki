// People: actors (people and agents) and teams, with a detail that shows the tasks they carry and
// wait on, and what they did. The REST contract exposes no team membership yet, so a team's detail
// shows its activity only.
import { useApi } from "../lib/app";
import { useDirectory } from "../lib/directory";
import { hrefFor } from "../lib/router";
import { useQuery } from "../lib/useQuery";
import { ActivityList } from "./Activity";
import {
  Chip,
  Empty,
  ErrorNote,
  H2,
  Loading,
  Muted,
  Page,
  TaskStatusChip,
  Text,
  XStack,
  YStack,
} from "../ui/kit";

export function PeopleScreen(): React.JSX.Element {
  const directory = useDirectory();
  const link = (id: string): string => hrefFor(`/people/${encodeURIComponent(id)}`);
  return (
    <Page title="People" subtitle="Actors and teams">
      {directory.loading && directory.actors.length === 0 ? <Loading /> : null}
      <section aria-label="Actors">
        <YStack gap="3">
          <H2>Actors</H2>
          {!directory.loading && directory.actors.length === 0 ? (
            <Empty>No actors yet.</Empty>
          ) : null}
          <ul className="kb-list">
            {directory.actors.map((a) => (
              <li key={a.id}>
                <a className="kb-card" href={link(a.id)}>
                  <XStack gap="3" alignItems="center" justifyContent="space-between">
                    <Text fontWeight="600" color="text">
                      {a.name}
                    </Text>
                    <Chip tone={a.kind === "person" ? "primary" : "secondary"}>{a.kind}</Chip>
                  </XStack>
                </a>
              </li>
            ))}
          </ul>
        </YStack>
      </section>
      <section aria-label="Teams">
        <YStack gap="3">
          <H2>Teams</H2>
          {!directory.loading && directory.teams.length === 0 ? <Empty>No teams yet.</Empty> : null}
          <ul className="kb-list">
            {directory.teams.map((t) => (
              <li key={t.id}>
                <a className="kb-card" href={link(t.id)}>
                  <Text fontWeight="600" color="text">
                    {t.name}
                  </Text>
                </a>
              </li>
            ))}
          </ul>
        </YStack>
      </section>
    </Page>
  );
}

export function PersonDetailScreen({ id }: { id: string }): React.JSX.Element {
  const api = useApi();
  const directory = useDirectory();
  const tasks = useQuery(() => api.tasks(), [api]);
  const activity = useQuery(() => api.activity({ actor: id, limit: 20 }), [api, id]);

  if (directory.loading)
    return (
      <Page title="Person">
        <Loading />
      </Page>
    );
  const actor = directory.actors.find((a) => a.id === id);
  const team = directory.teams.find((t) => t.id === id);
  if (!actor && !team) {
    return (
      <Page title="Not found">
        <Empty>No person or team with that id.</Empty>
        <a href={hrefFor("/people")}>All people</a>
      </Page>
    );
  }
  const carried = (tasks.data ?? []).filter((t) => t.assignee_actor_id === id);
  const waiting = (tasks.data ?? []).filter((t) => t.waiting_on_actor_id === id);

  const taskList = (list: typeof carried, empty: string): React.JSX.Element =>
    list.length === 0 ? (
      <Muted>{empty}</Muted>
    ) : (
      <ul className="kb-list">
        {list.map((t) => (
          <li key={t.id} className="kb-card">
            <XStack gap="3" alignItems="center" flexWrap="wrap">
              <TaskStatusChip status={t.status} />
              <Text color="text">{t.title}</Text>
              {t.project_id ? (
                <Chip tone="muted">{directory.projectName(t.project_id)}</Chip>
              ) : null}
            </XStack>
          </li>
        ))}
      </ul>
    );

  return (
    <Page
      title={actor?.name ?? team?.name ?? ""}
      subtitle={actor ? `Actor · ${actor.kind}` : "Team"}
    >
      <a href={hrefFor("/people")}>All people</a>
      {tasks.error ? <ErrorNote message={tasks.error} onRetry={tasks.reload} /> : null}
      {actor ? (
        <>
          <section aria-label="Assigned tasks">
            <YStack gap="3">
              <H2>Assigned tasks</H2>
              {taskList(carried, "Nothing assigned.")}
            </YStack>
          </section>
          <section aria-label="Waiting on">
            <YStack gap="3">
              <H2>Waiting on this person</H2>
              {taskList(waiting, "Nothing is waiting on them.")}
            </YStack>
          </section>
        </>
      ) : (
        <Muted>Team membership is not exposed by the API yet.</Muted>
      )}
      <section aria-label="Person activity">
        <YStack gap="3">
          <H2>Activity</H2>
          <ActivityList entries={activity.data ?? []} loading={activity.loading} />
        </YStack>
      </section>
    </Page>
  );
}

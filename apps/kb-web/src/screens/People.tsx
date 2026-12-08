// People: circles (teams) with their members, newly discovered contacts without a circle, and
// agents; a detail shows the tasks a person carries and waits on, and their timeline of events.
import { useApi } from "../lib/app";
import { useDirectory } from "../lib/directory";
import { groupCircles } from "../lib/circles";
import { hrefFor } from "../lib/router";
import type { Actor } from "../lib/schemas";
import { useQuery } from "../lib/useQuery";
import { TimelineList } from "./Timeline";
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
  const link = (id: string): string =>
    hrefFor(`/people/${encodeURIComponent(id)}`);
  const { circles, unassigned, others } = groupCircles(
    directory.actors,
    directory.teams,
  );
  const person = (a: Actor): React.JSX.Element => (
    <li key={a.id}>
      <a className="kb-card" href={link(a.id)}>
        <XStack gap="3" alignItems="center" justifyContent="space-between">
          <Text fontWeight="600" color="text">
            {a.name}
          </Text>
          <Chip tone={a.kind === "person" ? "primary" : "secondary"}>
            {a.kind}
          </Chip>
        </XStack>
      </a>
    </li>
  );
  return (
    <Page title="People" subtitle="Circles, new contacts and agents">
      {directory.loading && directory.actors.length === 0 ? <Loading /> : null}
      {unassigned.length > 0 ? (
        <section aria-label="Nieuw, zonder cirkel">
          <YStack gap="3">
            <H2>Nieuw, zonder cirkel</H2>
            <Muted>
              Contacts found in WhatsApp and Signal. Tell Claude which circle
              they are in.
            </Muted>
            <ul className="kb-list">{unassigned.map(person)}</ul>
          </YStack>
        </section>
      ) : null}
      {circles.map(({ team, people }) => (
        <section key={team.id} aria-label={`Circle ${team.name}`}>
          <YStack gap="3">
            <H2>
              <a href={link(team.id)}>{team.name}</a>
            </H2>
            {people.length === 0 ? <Muted>Nobody yet.</Muted> : null}
            <ul className="kb-list">{people.map(person)}</ul>
          </YStack>
        </section>
      ))}
      {!directory.loading && directory.teams.length === 0 ? (
        <Empty>No circles yet.</Empty>
      ) : null}
      {others.length > 0 ? (
        <section aria-label="Agents and services">
          <YStack gap="3">
            <H2>Agents and services</H2>
            <ul className="kb-list">{others.map(person)}</ul>
          </YStack>
        </section>
      ) : null}
    </Page>
  );
}

export function PersonDetailScreen({ id }: { id: string }): React.JSX.Element {
  const api = useApi();
  const directory = useDirectory();
  const tasks = useQuery(() => api.tasks(), [api]);
  const events = useQuery(() => api.actorEvents(id, { limit: 100 }), [api, id]);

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
  const waiting = (tasks.data ?? []).filter(
    (t) => t.waiting_on_actor_id === id,
  );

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
      {tasks.error ? (
        <ErrorNote message={tasks.error} onRetry={tasks.reload} />
      ) : null}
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
        <section aria-label="Members">
          <YStack gap="3">
            <H2>Members</H2>
            {team && team.members.length === 0 ? (
              <Muted>Nobody yet.</Muted>
            ) : null}
            <XStack gap="2" flexWrap="wrap">
              {(team?.members ?? []).map((m) => (
                <a key={m} href={hrefFor(`/people/${encodeURIComponent(m)}`)}>
                  <Chip tone="primary">{directory.actorName(m)}</Chip>
                </a>
              ))}
            </XStack>
          </YStack>
        </section>
      )}
      <section aria-label="Person timeline">
        <YStack gap="3">
          <H2>Timeline</H2>
          {events.error ? (
            <ErrorNote
              message={`Couldn't load the timeline: ${events.error}`}
              onRetry={events.reload}
            />
          ) : events.loading && events.data === undefined ? (
            <Loading />
          ) : (
            <TimelineList
              events={events.data ?? []}
              label="Person timeline events"
            />
          )}
        </YStack>
      </section>
    </Page>
  );
}

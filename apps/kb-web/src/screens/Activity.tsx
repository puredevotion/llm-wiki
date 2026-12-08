// Audit log from /api/v1/activity: the technical record of who changed what, filterable by actor.
// It is not a project or person timeline; those show events (see Timeline.tsx).
import { useState } from "react";
import { useApi } from "../lib/app";
import { useDirectory } from "../lib/directory";
import type { ActivityEntry } from "../lib/schemas";
import { hrefFor } from "../lib/router";
import { useQuery } from "../lib/useQuery";
import {
  Chip,
  Empty,
  ErrorNote,
  Loading,
  Muted,
  Text,
  XStack,
  YStack,
  formatWhen,
} from "../ui/kit";

/** Where an entity's own screen lives, if it has one. */
export function entityHref(kind: string, id: string): string | undefined {
  if (kind === "project") return hrefFor(`/projects/${encodeURIComponent(id)}`);
  if (kind === "actor" || kind === "person" || kind === "team")
    return hrefFor(`/people/${encodeURIComponent(id)}`);
  if (kind === "company") return hrefFor(`/companies/${encodeURIComponent(id)}`);
  if (kind === "approval") return hrefFor("/profile", { tab: "approvals" });
  if (kind === "task") return hrefFor("/tasks", { view: "list" });
  return undefined;
}

export function ActivityList({
  entries,
  loading,
}: {
  entries: readonly ActivityEntry[];
  loading?: boolean;
}): React.JSX.Element {
  if (entries.length === 0) return loading ? <Loading /> : <Empty>No audit entries yet.</Empty>;
  return (
    <ul className="kb-list" aria-label="Audit log">
      {entries.map((e) => (
        <li key={e.id} className="kb-card">
          <YStack gap="1">
            <Text color="text">{e.summary}</Text>
            <XStack gap="2" alignItems="center" flexWrap="wrap">
              <Muted>{e.actor_name}</Muted>
              <Muted>·</Muted>
              <time dateTime={e.occurred_at} className="kb-num" style={{ fontSize: 13 }}>
                {formatWhen(e.occurred_at)}
              </time>
              <Chip tone="muted">{e.type}</Chip>
              {e.related.map((r) => {
                const href = entityHref(r.kind, r.id);
                return href ? (
                  <a key={`${r.kind}:${r.id}`} href={href}>
                    {r.name}
                  </a>
                ) : (
                  <Chip key={`${r.kind}:${r.id}`} tone="muted">
                    {r.name}
                  </Chip>
                );
              })}
            </XStack>
          </YStack>
        </li>
      ))}
    </ul>
  );
}

export function ActivityPanel(): React.JSX.Element {
  const api = useApi();
  const directory = useDirectory();
  const [actor, setActor] = useState("");
  const feed = useQuery(() => api.activity({ actor, limit: 100 }), [api, actor]);
  return (
    <YStack gap="5">
      <label className="kb-label" style={{ maxWidth: 280 }}>
        Actor
        <select className="kb-select" value={actor} onChange={(e) => setActor(e.target.value)}>
          <option value="">Everyone</option>
          {directory.actors.map((a) => (
            <option key={a.id} value={a.id}>
              {a.name}
            </option>
          ))}
        </select>
      </label>
      {feed.error ? (
        <ErrorNote message={`Couldn't load the audit log: ${feed.error}`} onRetry={feed.reload} />
      ) : (
        <ActivityList entries={feed.data ?? []} loading={feed.loading} />
      )}
    </YStack>
  );
}

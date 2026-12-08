// Overview: the counts and what needs attention (pending approvals, overdue, due today, inbox).
import { useApi } from "../lib/app";
import { hrefFor } from "../lib/router";
import { STATUS_LABEL } from "../lib/tasks";
import { TASK_STATUSES } from "../lib/schemas";
import { useNewsCounts } from "../lib/useNewsCounts";
import { useQuery } from "../lib/useQuery";
import { ActivityList } from "./Activity";
import { ErrorNote, H2, Loading, Page, Text, XStack, YStack } from "../ui/kit";

function Tile({
  label,
  value,
  href,
  tone,
}: {
  label: string;
  value: number;
  href: string;
  tone?: "primary" | "secondary" | "warning" | "danger";
}): React.JSX.Element {
  const alert = tone !== undefined && value > 0;
  return (
    <a
      className={`kb-card ${alert ? "glow" : ""}`}
      href={href}
      aria-label={`${label}: ${String(value)}`}
    >
      <YStack gap="1">
        <Text fontSize="3" color="textMuted">
          {label}
        </Text>
        <Text
          className="kb-num"
          fontFamily="heading"
          fontSize="9"
          fontWeight="700"
          color={alert ? tone : "text"}
        >
          {value}
        </Text>
      </YStack>
    </a>
  );
}

export function OverviewScreen(): React.JSX.Element {
  const api = useApi();
  const overview = useQuery(() => api.overview(), [api]);
  const activity = useQuery(() => api.activity({ limit: 6 }), [api]);
  const projects = useQuery(() => api.projects(), [api]);
  const companies = useQuery(() => api.companies({ limit: 1000 }), [api]);
  const news = useNewsCounts(
    api,
    (projects.data ?? []).map((p) => p.id),
  );
  const o = overview.data;
  const events = Object.values(news.data ?? {}).reduce((sum, n) => sum + n, 0);

  return (
    <Page title="Overview" subtitle="What needs attention right now">
      {overview.error ? <ErrorNote message={overview.error} onRetry={overview.reload} /> : null}
      {o === undefined ? (
        overview.loading ? (
          <Loading />
        ) : null
      ) : (
        <>
          <section aria-label="Needs attention">
            <div className="kb-grid">
              <Tile
                label="Pending approvals"
                value={o.pending_approvals}
                href={hrefFor("/profile", { tab: "approvals" })}
                tone="warning"
              />
              <Tile
                label="Overdue tasks"
                value={o.overdue_tasks}
                href={hrefFor("/tasks", { view: "list", due: "overdue" })}
                tone="danger"
              />
              <Tile
                label="Due today"
                value={o.due_today}
                href={hrefFor("/tasks", { view: "list", due: "today" })}
                tone="primary"
              />
              <Tile
                label="Inbox to process"
                value={o.inbox_count}
                href={hrefFor("/tasks", { view: "list" })}
                tone="secondary"
              />
            </div>
          </section>
          <section aria-label="Counts">
            <YStack gap="3">
              <H2>Everything</H2>
              <div className="kb-grid">
                {TASK_STATUSES.map((s) => (
                  <Tile
                    key={s}
                    label={STATUS_LABEL[s]}
                    value={o.counts[s]}
                    href={hrefFor("/tasks", { view: "board" })}
                  />
                ))}
                <Tile label="Projects" value={o.counts.projects} href={hrefFor("/projects")} />
                <Tile label="People" value={o.counts.people} href={hrefFor("/people")} />
                <Tile
                  label="Companies"
                  value={companies.data?.length ?? 0}
                  href={hrefFor("/companies")}
                />
                <Tile label="News events" value={events} href={hrefFor("/projects")} />
              </div>
            </YStack>
          </section>
        </>
      )}
      <section aria-label="Recent audit log">
        <YStack gap="3">
          <XStack justifyContent="space-between" alignItems="center">
            <H2>Recent audit log</H2>
            <a href={hrefFor("/activity")}>Full audit log</a>
          </XStack>
          {activity.error ? (
            <ErrorNote
              message={`Couldn't load the audit log: ${activity.error}`}
              onRetry={activity.reload}
            />
          ) : (
            <ActivityList entries={activity.data ?? []} loading={activity.loading} />
          )}
        </YStack>
      </section>
    </Page>
  );
}

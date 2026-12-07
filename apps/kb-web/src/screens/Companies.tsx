// Companies from the news feed import: a searchable list (GET /companies?q=) and a profile with
// parent, subsidiaries and the company's event timeline. EventList is shared with the project
// detail, which shows a feed project's news.
import { useState } from "react";
import { useApi } from "../lib/app";
import { hrefFor } from "../lib/router";
import { eventDate, newsMeta, safeHref, type Company, type TimelineEvent } from "../lib/schemas";
import { useQuery } from "../lib/useQuery";
import {
  Chip,
  Empty,
  ErrorNote,
  H2,
  Loading,
  Muted,
  Page,
  Text,
  XStack,
  YStack,
  formatDay,
} from "../ui/kit";

const companyHref = (id: string): string => hrefFor(`/companies/${encodeURIComponent(id)}`);

const plural = (n: number, one: string, many: string): string =>
  `${String(n)} ${n === 1 ? one : many}`;

/** A readable label for a link: the host without "www.". */
function hostLabel(href: string): string {
  return new URL(href).hostname.replace(/^www\./, "");
}

export function EventList({
  events,
  exclude,
  label,
}: {
  events: readonly TimelineEvent[];
  /** A company whose own chip is left out (on its own profile). */
  exclude?: string;
  label: string;
}): React.JSX.Element {
  return (
    <ul className="kb-list" aria-label={label}>
      {events.map((e) => {
        const meta = newsMeta(e);
        const source = safeHref(meta.source_url);
        const others = meta.companies.filter((c) => c.id !== exclude);
        const when = eventDate(e);
        return (
          <li key={e.id} className="kb-card">
            <YStack gap="2">
              <XStack gap="2" alignItems="center" flexWrap="wrap">
                <time dateTime={when} className="kb-num" style={{ fontSize: 13 }}>
                  {formatDay(when)}
                </time>
                {meta.category ? <Chip tone="primary">{meta.category}</Chip> : null}
                {meta.area ? <Chip tone="muted">{meta.area}</Chip> : null}
                {e.kind === "news" ? null : <Chip tone="muted">{e.kind}</Chip>}
              </XStack>
              <Text color="text" fontWeight="600">
                {e.title}
              </Text>
              {e.body ? <Muted>{e.body}</Muted> : null}
              {source || others.length > 0 ? (
                <XStack gap="2" alignItems="center" flexWrap="wrap">
                  {source ? (
                    <a href={source} target="_blank" rel="noopener noreferrer">
                      {meta.source_name || hostLabel(source)}
                    </a>
                  ) : null}
                  {others.map((c) => (
                    <a key={c.id} href={companyHref(c.id)}>
                      <Chip tone="secondary">{c.role ? `${c.name} (${c.role})` : c.name}</Chip>
                    </a>
                  ))}
                </XStack>
              ) : null}
            </YStack>
          </li>
        );
      })}
    </ul>
  );
}

function CompanyCard({ company: c }: { company: Company }): React.JSX.Element {
  const facts = [c.country, c.sector].filter((s) => s !== "");
  return (
    <a className="kb-card" href={companyHref(c.id)}>
      <YStack gap="1">
        <Text fontFamily="heading" fontSize="6" fontWeight="600" color="text">
          {c.name}
        </Text>
        <XStack gap="2" alignItems="center" flexWrap="wrap">
          {facts.map((f) => (
            <Chip key={f} tone="muted">
              {f}
            </Chip>
          ))}
          {c.aliases.length > 0 ? (
            <Muted>{plural(c.aliases.length, "alias", "aliases")}</Muted>
          ) : null}
        </XStack>
      </YStack>
    </a>
  );
}

/** Rows rendered at first and added per "Show more": the full list is hundreds of cards. */
export const COMPANY_PAGE = 50;

export function CompaniesScreen(): React.JSX.Element {
  const api = useApi();
  const [q, setQ] = useState("");
  const [shown, setShown] = useState(COMPANY_PAGE);
  const companies = useQuery(() => api.companies({ q: q.trim(), limit: 1000 }), [api, q]);
  const all = companies.data ?? [];
  const rows = all.slice(0, shown);
  return (
    <Page title="Companies" subtitle="Profiles from imported news feeds">
      <label className="kb-label" style={{ maxWidth: 360 }}>
        Search companies
        <input
          className="kb-input"
          type="search"
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
            setShown(COMPANY_PAGE);
          }}
          placeholder="Name or alias"
        />
      </label>
      {companies.error ? <ErrorNote message={companies.error} onRetry={companies.reload} /> : null}
      {companies.loading && companies.data === undefined ? <Loading /> : null}
      {companies.data?.length === 0 ? (
        <Empty>{q.trim() ? "No companies match." : "No companies yet."}</Empty>
      ) : null}
      <ul className="kb-list">
        {rows.map((c) => (
          <li key={c.id} style={{ minWidth: 0 }}>
            <CompanyCard company={c} />
          </li>
        ))}
      </ul>
      {all.length > 0 ? (
        <XStack gap="3" alignItems="center" flexWrap="wrap">
          <Muted>{`Showing ${String(rows.length)} of ${String(all.length)}`}</Muted>
          {rows.length < all.length ? (
            <button
              type="button"
              className="kb-btn small"
              onClick={() => setShown((n) => n + COMPANY_PAGE)}
            >
              Show more
            </button>
          ) : null}
        </XStack>
      ) : null}
    </Page>
  );
}

export function CompanyDetailScreen({ id }: { id: string }): React.JSX.Element {
  const api = useApi();
  const profile = useQuery(() => api.company(id), [api, id]);

  if (profile.error)
    return (
      <Page title="Company">
        <ErrorNote message={profile.error} onRetry={profile.reload} />
      </Page>
    );
  const data = profile.data;
  if (data === undefined)
    return (
      <Page title="Company">
        <Loading />
      </Page>
    );

  const { company: c, parent, subsidiaries, events } = data;
  const website = safeHref(c.website);
  const facts = [c.country, c.sector].filter((s) => s !== "");

  return (
    <Page title={c.name} subtitle="Company">
      <a href={hrefFor("/companies")}>All companies</a>
      <section aria-label="Profile">
        <YStack gap="2">
          {facts.length > 0 ? (
            <XStack gap="2" flexWrap="wrap">
              {facts.map((f) => (
                <Chip key={f} tone="muted">
                  {f}
                </Chip>
              ))}
            </XStack>
          ) : null}
          {c.description ? <Text color="text">{c.description}</Text> : null}
          {website ? (
            <a href={website} target="_blank" rel="noopener noreferrer">
              {hostLabel(website)}
            </a>
          ) : c.website ? (
            <Muted>{c.website}</Muted>
          ) : null}
          {parent ? (
            <XStack gap="2" alignItems="center">
              <Muted>Part of</Muted>
              <a href={companyHref(parent.id)}>{parent.name}</a>
            </XStack>
          ) : null}
          {c.aliases.length > 0 ? (
            <XStack gap="2" alignItems="center" flexWrap="wrap">
              <Muted>Also known as</Muted>
              {c.aliases.map((a) => (
                <Chip key={a} tone="muted">
                  {a}
                </Chip>
              ))}
            </XStack>
          ) : null}
        </YStack>
      </section>
      <section aria-label="Subsidiaries">
        <YStack gap="2">
          <H2>Subsidiaries</H2>
          {subsidiaries.length === 0 ? <Muted>No subsidiaries.</Muted> : null}
          <XStack gap="2" flexWrap="wrap">
            {subsidiaries.map((s) => (
              <a key={s.id} href={companyHref(s.id)}>
                {s.name}
              </a>
            ))}
          </XStack>
        </YStack>
      </section>
      <section aria-label="Company events">
        <YStack gap="3">
          <H2>Timeline</H2>
          {events.length === 0 ? (
            <Empty>No events yet.</Empty>
          ) : (
            <EventList events={events} exclude={c.id} label="Events" />
          )}
        </YStack>
      </section>
    </Page>
  );
}

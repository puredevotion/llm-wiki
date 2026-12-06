// Seed data for the news feed import in the mock backend: a feed project ("CRE Weekly"), company
// profiles with a parent/subsidiary relation, and news events linked to both. Shapes follow the Go
// backend's JSON (metadata.companies, metadata.project_id), not a UI-friendly variant.
import type { ActivityEntry, Company, Project, TimelineEvent } from "../lib/schemas";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

export const FEED_PROJECT_ID = "proj-cre";

export interface NewsFixtures {
  project: Project;
  companies: Company[];
  events: TimelineEvent[];
  activity: ActivityEntry[];
}

export function seedNews(now: Date): NewsFixtures {
  const at = (offsetMs: number): string => new Date(now.getTime() + offsetMs).toISOString();
  const created = at(-20 * DAY);

  const project: Project = {
    id: FEED_PROJECT_ID,
    name: "CRE Weekly",
    status: "active",
    description: "Commercial real estate news, imported from the CRE Weekly feed.",
    metadata: { feed: "CRE Weekly" },
    created_at: created,
    updated_at: at(-2 * DAY),
  };

  const company = (
    id: string,
    name: string,
    fields: Partial<Omit<Company, "id" | "name">> = {},
  ): Company => ({
    id,
    name,
    normalized_name: name.toLowerCase(),
    country: "",
    sector: "",
    website: "",
    description: "",
    aliases: [],
    metadata: {},
    created_at: created,
    updated_at: created,
    ...fields,
  });

  const companies: Company[] = [
    company("co-rabobank", "Rabobank", {
      country: "NL",
      sector: "Banking",
      website: "https://www.rabobank.com",
      description: "Dutch cooperative bank and a large lender to real estate.",
      aliases: ["Rabobank N.V."],
    }),
    company("co-vonovia", "Vonovia SE", {
      normalized_name: "vonovia",
      country: "DE",
      sector: "Residential real estate",
      website: "https://www.vonovia.com",
      description: "Germany's largest residential landlord.",
      aliases: ["Vonovia AG", "Deutsche Annington"],
    }),
    company("co-deutsche-wohnen", "Deutsche Wohnen SE", {
      normalized_name: "deutsche wohnen",
      country: "DE",
      sector: "Residential real estate",
      parent_id: "co-vonovia",
    }),
  ];

  const news = (
    id: string,
    title: string,
    body: string,
    ago: number,
    meta: {
      category: string;
      area: string;
      source_url: string;
      source_name: string;
      companies: { id: string; name: string; role: string }[];
    },
  ): TimelineEvent => ({
    id,
    kind: "news",
    title,
    body,
    occurred_at: at(-ago),
    recorded_at: at(-2 * DAY + HOUR),
    created_by: "",
    metadata: { ...meta, feed: "CRE Weekly", project_id: FEED_PROJECT_ID },
  });

  const events: TimelineEvent[] = [
    news(
      "evt-cre-1",
      "Vonovia sells Berlin portfolio to Rabobank fund",
      "Around 1,200 flats change hands in a deal valued at roughly EUR 400 million.",
      2 * DAY,
      {
        category: "Deal",
        area: "Germany",
        source_url: "https://example.com/news/vonovia-berlin",
        source_name: "Handelsblatt",
        companies: [
          { id: "co-vonovia", name: "Vonovia SE", role: "seller" },
          { id: "co-rabobank", name: "Rabobank", role: "buyer" },
        ],
      },
    ),
    news(
      "evt-cre-2",
      "Rabobank finances Rotterdam logistics hub",
      "A green loan for a 60,000 m2 distribution centre near the port.",
      5 * DAY,
      {
        category: "Financing",
        area: "Netherlands",
        source_url: "https://example.com/news/rabobank-rotterdam",
        source_name: "FD",
        companies: [{ id: "co-rabobank", name: "Rabobank", role: "lender" }],
      },
    ),
    news(
      "evt-cre-3",
      "Vonovia reports record lettings in the first half",
      "Vacancy fell below two percent across the portfolio.",
      9 * DAY,
      {
        category: "Results",
        area: "Germany",
        source_url: "https://example.com/news/vonovia-h1",
        source_name: "FD",
        companies: [{ id: "co-vonovia", name: "Vonovia SE", role: "" }],
      },
    ),
  ];

  const activity: ActivityEntry[] = [
    {
      id: "ev-feed-1",
      type: "feed.imported",
      actor_id: "actor-claude",
      actor_name: "Claude Code",
      subject_kind: "project",
      subject_id: FEED_PROJECT_ID,
      occurred_at: at(-2 * DAY + HOUR),
      request_id: "req-ev-feed-1",
      summary: "Imported 3 items from CRE Weekly",
      related: [
        { kind: "project", id: FEED_PROJECT_ID, name: "CRE Weekly" },
        { kind: "company", id: "co-rabobank", name: "Rabobank" },
        { kind: "company", id: "co-vonovia", name: "Vonovia SE" },
      ],
    },
  ];

  return { project, companies, events, activity };
}

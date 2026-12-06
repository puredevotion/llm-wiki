import { describe, expect, it } from "vitest";
import {
  EVENT_KINDS,
  companyProfileSchema,
  companySchema,
  eventDate,
  eventSchema,
  list,
  newsMeta,
  safeHref,
} from "../../src/lib/schemas";

const TS = "2026-06-01T08:00:00Z";

const company = {
  id: "co_0123456789abcdef",
  name: "Rabobank",
  normalized_name: "rabobank",
  country: "NL",
  sector: "Banking",
  website: "https://rabobank.com",
  description: "Cooperative bank",
  aliases: ["Rabobank N.V."],
  metadata: {},
  created_at: TS,
  updated_at: TS,
};

const news = {
  id: "evt_0123456789abcdef",
  kind: "news",
  title: "Rabobank buys office",
  body: "A deal in Utrecht.",
  occurred_at: "2026-06-02T00:00:00Z",
  recorded_at: TS,
  created_by: "",
  metadata: {
    category: "Deal",
    area: "Netherlands",
    source_url: "https://fd.nl/x",
    source_name: "FD",
    feed: "CRE Weekly",
    project_id: "proj_1",
    companies: [
      { id: "co_0123456789abcdef", name: "Rabobank", role: "buyer" },
      { id: "co_1", name: "Vonovia SE", role: "" },
    ],
  },
};

describe("companySchema", () => {
  it("parses the contract and leaves parent_id absent when omitted", () => {
    const c = companySchema.parse(company);
    expect(c.name).toBe("Rabobank");
    expect(c.parent_id).toBeUndefined();
  });

  it("defaults empty strings, null aliases and null metadata", () => {
    const c = companySchema.parse({
      id: "co_x",
      name: "Bare",
      aliases: null,
      metadata: null,
      parent_id: null,
      created_at: TS,
      updated_at: TS,
    });
    expect(c).toMatchObject({
      normalized_name: "",
      country: "",
      sector: "",
      website: "",
      description: "",
      aliases: [],
      metadata: {},
    });
  });
});

describe("companyProfileSchema", () => {
  it("parses a profile with a null parent and nil slices", () => {
    const p = companyProfileSchema.parse({
      company,
      parent: null,
      subsidiaries: null,
      events: null,
    });
    expect(p.parent).toBeUndefined();
    expect(p.subsidiaries).toEqual([]);
    expect(p.events).toEqual([]);
  });

  it("parses a parent, subsidiaries and events", () => {
    const p = companyProfileSchema.parse({
      company,
      parent: { ...company, id: "co_parent", name: "Parent" },
      subsidiaries: [{ ...company, id: "co_sub", name: "Sub", parent_id: company.id }],
      events: [news],
    });
    expect(p.parent?.name).toBe("Parent");
    expect(p.subsidiaries[0]?.parent_id).toBe(company.id);
    expect(p.events[0]?.kind).toBe("news");
  });
});

describe("eventSchema", () => {
  it("knows the news kind", () => {
    expect(EVENT_KINDS).toContain("news");
  });

  it("parses a news event", () => {
    const e = eventSchema.parse(news);
    expect(e.title).toBe("Rabobank buys office");
    expect(e.starts_at).toBeUndefined();
  });

  it("accepts other kinds with arbitrary metadata and missing body", () => {
    const e = eventSchema.parse({
      id: "evt_2",
      kind: "meeting",
      title: "Standup",
      starts_at: TS,
      recorded_at: TS,
      metadata: { attendees: 3 },
    });
    expect(e.body).toBe("");
    expect(e.created_by).toBe("");
    expect(e.metadata).toEqual({ attendees: 3 });
    expect(list(eventSchema).parse(null)).toEqual([]);
  });

  it("rejects an event without a recorded time", () => {
    expect(eventSchema.safeParse({ id: "e", kind: "log", title: "x" }).success).toBe(false);
  });
});

describe("newsMeta", () => {
  it("reads news metadata", () => {
    const m = newsMeta(eventSchema.parse(news));
    expect(m).toMatchObject({ category: "Deal", area: "Netherlands", source_name: "FD" });
    expect(m.companies.map((c) => c.name)).toEqual(["Rabobank", "Vonovia SE"]);
    expect(m.companies[1]?.role).toBe("");
  });

  it("is lenient with missing or malformed metadata", () => {
    const m = newsMeta(
      eventSchema.parse({
        ...news,
        metadata: { category: 5, companies: [{ id: "co_1" }, "junk", { name: "no id" }] },
      }),
    );
    expect(m.category).toBe("");
    expect(m.source_url).toBe("");
    expect(m.companies).toEqual([{ id: "co_1", name: "co_1", role: "" }]);
    expect(newsMeta(eventSchema.parse({ ...news, metadata: null })).companies).toEqual([]);
  });
});

describe("eventDate", () => {
  it("prefers occurred_at, then starts_at, then recorded_at", () => {
    const e = eventSchema.parse(news);
    expect(eventDate(e)).toBe("2026-06-02T00:00:00Z");
    const { occurred_at: _o, ...rest } = e;
    expect(eventDate({ ...rest, starts_at: "2026-06-03T00:00:00Z" })).toBe("2026-06-03T00:00:00Z");
    expect(eventDate(rest)).toBe(TS);
  });
});

describe("safeHref", () => {
  it("allows only http and https URLs", () => {
    expect(safeHref("https://fd.nl/a")).toBe("https://fd.nl/a");
    expect(safeHref("http://x.test")).toBe("http://x.test/");
    expect(safeHref("javascript:alert(1)")).toBeUndefined();
    expect(safeHref("not a url")).toBeUndefined();
    expect(safeHref("")).toBeUndefined();
    expect(safeHref(undefined)).toBeUndefined();
  });
});

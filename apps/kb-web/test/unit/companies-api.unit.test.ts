import { describe, expect, it } from "vitest";
import { createApi } from "../../src/lib/api";
import { createMockBackend, mockFetch } from "../../src/mock/server";
import { NOW } from "../support/harness";

function setup() {
  const backend = createMockBackend({ now: () => NOW });
  const api = createApi({ baseUrl: "", getToken: () => "human-token", fetch: mockFetch(backend) });
  return { backend, api };
}

describe("companies api against the mock backend", () => {
  it("lists companies sorted by name and filters by name, alias and normalized name", async () => {
    const { api } = setup();
    const all = await api.companies();
    const names = all.map((c) => c.name);
    expect(names).toEqual(names.toSorted((a, b) => a.localeCompare(b)));
    expect(names).toEqual(expect.arrayContaining(["Rabobank", "Vonovia SE", "Deutsche Wohnen SE"]));
    expect((await api.companies({ q: "vono" })).map((c) => c.name)).toEqual(["Vonovia SE"]);
    expect((await api.companies({ q: "Rabobank N.V." })).map((c) => c.name)).toEqual(["Rabobank"]);
    expect((await api.companies({ q: "deutsche wohnen" })).map((c) => c.name)).toEqual([
      "Deutsche Wohnen SE",
    ]);
    expect(await api.companies({ q: "zzz-none" })).toEqual([]);
    expect(await api.companies({ limit: 1 })).toHaveLength(1);
  });

  it("returns a company profile with parent, subsidiaries and events newest first", async () => {
    const { api } = setup();
    const vonovia = await api.company("co-vonovia");
    expect(vonovia.company.name).toBe("Vonovia SE");
    expect(vonovia.parent).toBeUndefined();
    expect(vonovia.subsidiaries.map((c) => c.name)).toEqual(["Deutsche Wohnen SE"]);
    expect(vonovia.events.length).toBeGreaterThan(1);
    const times = vonovia.events.map((e) => e.occurred_at ?? e.recorded_at);
    expect(times).toEqual(times.toSorted().toReversed());

    const sub = await api.company("co-deutsche-wohnen");
    expect(sub.parent?.id).toBe("co-vonovia");
    await expect(api.company("nope")).rejects.toMatchObject({ status: 404 });
  });

  it("lists a project's events newest first and [] for a project without any", async () => {
    const { api } = setup();
    const events = await api.projectEvents("proj-cre");
    expect(events.length).toBeGreaterThanOrEqual(2);
    expect(events.every((e) => e.kind === "news")).toBe(true);
    const times = events.map((e) => e.occurred_at ?? e.recorded_at);
    expect(times).toEqual(times.toSorted().toReversed());
    expect(await api.projectEvents("proj-cre", { limit: 1 })).toHaveLength(1);
    expect(await api.projectEvents("proj-homelab")).toEqual([]);
    await expect(api.projectEvents("missing")).rejects.toMatchObject({ status: 404 });
  });

  it("builds the company and project event URLs", async () => {
    const urls: string[] = [];
    const api = createApi({
      baseUrl: "http://x",
      getToken: () => "t",
      fetch: async (url) => {
        urls.push(String(url));
        return new Response("[]", { status: 200 });
      },
    });
    await api.companies({ q: "rabo bank", limit: 20 });
    await api.companies();
    await api.projectEvents("proj/1", { limit: 5 });
    expect(urls).toEqual([
      "http://x/api/v1/companies?q=rabo+bank&limit=20",
      "http://x/api/v1/companies",
      "http://x/api/v1/projects/proj%2F1/events?limit=5",
    ]);
  });
});

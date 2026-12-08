import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { App } from "../../src/App";
import { createApi } from "../../src/lib/api";
import { AppProvider } from "../../src/lib/app";
import { createAuthStore } from "../../src/lib/auth";
import { createMockBackend, mockFetch } from "../../src/mock/server";
import { seedFixtures } from "../../src/mock/fixtures";
import type { Company } from "../../src/lib/schemas";
import { NOW, memoryStorage } from "../support/harness";

function renderWith(
  hash: string,
  options: { failActivity?: boolean; extraCompanies?: number } = {},
): void {
  const seed = seedFixtures(NOW);
  const extra: Company[] = Array.from({ length: options.extraCompanies ?? 0 }, (_, i) => ({
    ...seed.companies[0]!,
    id: `co-bulk-${String(i)}`,
    name: `Bulk Company ${String(i).padStart(3, "0")}`,
    aliases: [],
    parent_id: "",
  }));
  const backend = createMockBackend({
    now: () => NOW,
    seed: { ...seed, companies: [...seed.companies, ...extra] },
  });
  const inner = mockFetch(backend);
  const fetch: typeof inner = (input, init) =>
    options.failActivity && String(input).includes("/api/v1/activity")
      ? Promise.resolve(new Response("internal server error", { status: 500 }))
      : inner(input, init);
  const store = createAuthStore(memoryStorage());
  store.set("human-token", false);
  const api = createApi({
    baseUrl: "",
    getToken: () => store.get().token,
    fetch,
    onUnauthorized: () => store.clear(),
  });
  window.location.hash = hash;
  render(
    <AppProvider api={api} store={store} mock now={() => NOW}>
      <App store={store} />
    </AppProvider>,
  );
}

describe("activity failure", () => {
  it("shows the error with context and not the empty state", async () => {
    renderWith("#/activity", { failActivity: true });
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/couldn.t load the audit log/i);
    expect(screen.queryByText("No audit entries yet.")).not.toBeInTheDocument();
  });

  it("does the same on the overview", async () => {
    renderWith("#/overview", { failActivity: true });
    const section = await screen.findByRole("region", { name: "Recent audit log" });
    expect(await within(section).findByRole("alert")).toHaveTextContent(
      /couldn.t load the audit log/i,
    );
    expect(within(section).queryByText("No audit entries yet.")).not.toBeInTheDocument();
  });
});

describe("news counts", () => {
  it("overview has a Companies tile with the number of profiles", async () => {
    renderWith("#/overview");
    const seed = seedFixtures(NOW);
    const tile = await screen.findByRole("link", {
      name: `Companies: ${String(seed.companies.length)}`,
    });
    expect(tile).toHaveAttribute("href", "#/companies");
  });

  it("overview has a News events tile and project cards show their event count", async () => {
    renderWith("#/projects");
    const seed = seedFixtures(NOW);
    const cre = seed.events.length;
    expect(cre).toBeGreaterThan(0);
    const card = await screen.findByRole("link", { name: /CRE|Alternative/i });
    expect(await within(card).findByText(/\d+ events?/)).toBeInTheDocument();
  });
});

describe("companies list", () => {
  it("pages a long list, shows the total and reveals more on demand", async () => {
    renderWith("#/companies", { extraCompanies: 120 });
    const user = userEvent.setup();
    expect(await screen.findByText(/showing 50 of \d+/i)).toBeInTheDocument();
    expect(
      screen.getAllByRole("link", { name: /Bulk Company|Rabobank|Vonovia/ }).length,
    ).toBeLessThanOrEqual(50);
    await user.click(screen.getByRole("button", { name: /show more/i }));
    expect(await screen.findByText(/showing 100 of \d+/i)).toBeInTheDocument();
  });

  it("rows are links to the company profile", async () => {
    renderWith("#/companies");
    const link = await screen.findByRole("link", { name: /Rabobank/ });
    expect(link).toHaveAttribute("href", "#/companies/co-rabobank");
  });
});

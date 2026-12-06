import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { entityHref } from "../../src/screens/Activity";
import { EventList } from "../../src/screens/Companies";
import { renderApp } from "../support/harness";

const user = () => userEvent.setup();

describe("EventList", () => {
  it("shows a non-news kind, falls back to the source host and skips unsafe sources", () => {
    render(
      <EventList
        label="Events"
        events={[
          {
            id: "e1",
            kind: "meeting",
            title: "Kick-off",
            body: "",
            recorded_at: "2026-06-01T08:00:00Z",
            created_by: "",
            metadata: { source_url: "https://www.example.org/a" },
          },
          {
            id: "e2",
            kind: "news",
            title: "Odd source",
            body: "",
            recorded_at: "2026-06-01T08:00:00Z",
            created_by: "",
            metadata: { source_url: "javascript:alert(1)" },
          },
        ]}
      />,
    );
    expect(screen.getByText("meeting")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "example.org" })).toHaveAttribute(
      "href",
      "https://www.example.org/a",
    );
    expect(screen.getAllByRole("link")).toHaveLength(1);
  });
});

describe("companies list", () => {
  it("is in the main nav and lists companies with country, sector and alias count", async () => {
    renderApp({ hash: "#/companies" });
    const nav = await screen.findByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: /Companies/ })).toHaveAttribute(
      "aria-current",
      "page",
    );
    const rabo = await screen.findByRole("link", { name: /Rabobank/ });
    expect(rabo).toHaveAttribute("href", "#/companies/co-rabobank");
    expect(rabo).toHaveTextContent("NL");
    expect(rabo).toHaveTextContent("Banking");
    expect(rabo).toHaveTextContent("1 alias");
    expect(screen.getByRole("link", { name: /Vonovia SE/ })).toHaveTextContent("2 aliases");
  });

  it("searches through the q parameter", async () => {
    renderApp({ hash: "#/companies" });
    await screen.findByRole("link", { name: /Rabobank/ });
    await user().type(screen.getByLabelText("Search companies"), "vono");
    await waitFor(() =>
      expect(screen.queryByRole("link", { name: /Rabobank/ })).not.toBeInTheDocument(),
    );
    expect(screen.getByRole("link", { name: /Vonovia SE/ })).toBeInTheDocument();
    await user().clear(screen.getByLabelText("Search companies"));
    await user().type(screen.getByLabelText("Search companies"), "nothing-like-this");
    expect(await screen.findByText("No companies match.")).toBeInTheDocument();
  });

  it("reports a failed load", async () => {
    const view = renderApp({ hash: "#/companies" });
    await screen.findByRole("link", { name: /Rabobank/ });
    const original = view.backend.handle;
    view.backend.handle = (req) =>
      req.path.endsWith("/companies") ? { status: 500, body: "boom" } : original(req);
    await user().type(screen.getByLabelText("Search companies"), "r");
    expect(await screen.findByRole("alert")).toHaveTextContent("boom");
  });
});

describe("company detail", () => {
  it("shows the profile, website, aliases, subsidiaries and the news timeline", async () => {
    renderApp({ hash: "#/companies/co-vonovia" });
    expect(await screen.findByRole("heading", { name: "Vonovia SE" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "vonovia.com" })).toHaveAttribute(
      "href",
      "https://www.vonovia.com/",
    );
    expect(screen.getByText("Vonovia AG")).toBeInTheDocument();
    const subs = screen.getByRole("region", { name: "Subsidiaries" });
    expect(within(subs).getByRole("link", { name: "Deutsche Wohnen SE" })).toHaveAttribute(
      "href",
      "#/companies/co-deutsche-wohnen",
    );
    const timeline = screen.getByRole("region", { name: "Company events" });
    const items = within(timeline).getAllByRole("listitem");
    expect(items[0]).toHaveTextContent("Vonovia sells Berlin portfolio to Rabobank fund");
    expect(items[0]).toHaveTextContent("Deal");
    expect(items[0]).toHaveTextContent("Germany");
    expect(
      within(items[0] as HTMLElement).getByRole("link", { name: /Handelsblatt/ }),
    ).toHaveAttribute("href", "https://example.com/news/vonovia-berlin");
    // The other companies involved are chips; the company itself is not repeated.
    expect(within(items[0] as HTMLElement).getByRole("link", { name: /Rabobank/ })).toHaveAttribute(
      "href",
      "#/companies/co-rabobank",
    );
    expect(within(items[0] as HTMLElement).queryByRole("link", { name: /^Vonovia SE/ })).toBeNull();
  });

  it("links a subsidiary to its parent and says when there are no events", async () => {
    const view = renderApp({ hash: "#/companies/co-deutsche-wohnen" });
    expect(await screen.findByRole("heading", { name: "Deutsche Wohnen SE" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Vonovia SE" })).toHaveAttribute(
      "href",
      "#/companies/co-vonovia",
    );
    expect(view.container).toHaveTextContent("No subsidiaries.");
    expect(screen.getByText("No events yet.")).toBeInTheDocument();
  });

  it("does not link an unsafe website", async () => {
    const view = renderApp({ hash: "#/companies" });
    const original = view.backend.handle;
    view.backend.handle = (req) => {
      const res = original(req);
      if (!req.path.endsWith("/companies/co-rabobank")) return res;
      const body = res.body as { company: Record<string, unknown> };
      return { ...res, body: { ...body, company: { ...body.company, website: "javascript:x" } } };
    };
    window.location.hash = "#/companies/co-rabobank";
    await screen.findByRole("heading", { name: "Rabobank" });
    expect(screen.getByText("javascript:x")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /javascript/ })).toBeNull();
  });

  it("handles an unknown company", async () => {
    renderApp({ hash: "#/companies/missing" });
    expect(await screen.findByRole("alert")).toHaveTextContent("company not found");
  });
});

describe("project news", () => {
  it("lists a feed project's news with source links and company chips", async () => {
    renderApp({ hash: "#/projects/proj-cre" });
    expect(await screen.findByRole("heading", { name: "CRE Weekly" })).toBeInTheDocument();
    const region = await screen.findByRole("region", { name: "News" });
    const items = within(region).getAllByRole("listitem");
    expect(items.length).toBeGreaterThanOrEqual(2);
    expect(items[0]).toHaveTextContent("Vonovia sells Berlin portfolio to Rabobank fund");
    expect(within(region).getAllByRole("link", { name: /Vonovia SE/ })[0]).toHaveAttribute(
      "href",
      "#/companies/co-vonovia",
    );
    expect(within(region).getAllByRole("link", { name: /FD|Handelsblatt/ }).length).toBeGreaterThan(
      0,
    );
  });

  it("hides the news section for a project without events", async () => {
    renderApp({ hash: "#/projects/proj-wiki" });
    await screen.findByText("Review the task REST contract");
    expect(screen.queryByRole("region", { name: "News" })).toBeNull();
  });
});

describe("activity company links", () => {
  it("routes the company kind to its detail", () => {
    expect(entityHref("company", "co_1")).toBe("#/companies/co_1");
  });

  it("links a feed import's related company in the feed", async () => {
    renderApp({ hash: "#/activity" });
    expect(await screen.findByText(/Imported 3 items from CRE Weekly/)).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: "Rabobank" })[0]).toHaveAttribute(
      "href",
      "#/companies/co-rabobank",
    );
  });
});

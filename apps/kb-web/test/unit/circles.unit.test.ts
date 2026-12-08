import { describe, expect, it } from "vitest";
import { groupCircles } from "../../src/lib/circles";
import type { Actor, Team } from "../../src/lib/schemas";

const actor = (
  id: string,
  name: string,
  kind = "person",
  first_seen?: string,
): Actor => ({
  id,
  name,
  kind,
  metadata: first_seen ? { first_seen } : {},
});
const team = (id: string, name: string, members: string[]): Team => ({
  id,
  name,
  members,
  metadata: {},
});

describe("groupCircles", () => {
  const actors = [
    actor("a", "Ada"),
    actor("b", "Bob"),
    actor("c", "Cleo", "person", "2026-12-08T10:00:00Z"),
    actor("d", "Dirk", "person", "2026-12-08T12:00:00Z"),
    actor("e", "Eve", "person"),
    actor("bot", "Claude", "agent"),
  ];
  const teams = [
    team("t-x", "Zeta", ["b"]),
    team("t-j", "Jachtmeesters (JM)", []),
    team("t-w", "Werk", ["a", "b"]),
    team("t-v", "Vrienden", []),
  ];
  const g = groupCircles(actors, teams);

  it("orders the known circles first, others alphabetically after", () => {
    expect(g.circles.map((c) => c.team.name)).toEqual([
      "Werk",
      "Vrienden",
      "Jachtmeesters (JM)",
      "Zeta",
    ]);
  });
  it("puts every member in each of its circles, by name", () => {
    expect(g.circles[0]?.people.map((p) => p.name)).toEqual(["Ada", "Bob"]);
    expect(g.circles[3]?.people.map((p) => p.name)).toEqual(["Bob"]);
  });
  it("collects people without a circle, newest first, unknown dates last", () => {
    expect(g.unassigned.map((p) => p.name)).toEqual(["Dirk", "Cleo", "Eve"]);
  });
  it("keeps agents and services apart", () => {
    expect(g.others.map((p) => p.name)).toEqual(["Claude"]);
    expect(g.unassigned.some((p) => p.kind !== "person")).toBe(false);
  });
});

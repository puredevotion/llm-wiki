// Circles: the people grouped by the teams they belong to (Werk, Vrienden, Studiegenoten,
// Jachtmeesters (JM), ...). Newly discovered contacts belong to no team yet and wait in
// "unassigned" until the owner says which circle they are in.
import type { Actor, Team } from "./schemas";

/** The circles the owner uses, in display order; any other team follows alphabetically. */
export const CIRCLE_ORDER = [
  "Werk",
  "Vrienden",
  "Studiegenoten",
  "Jachtmeesters (JM)",
] as const;

export interface Circle {
  team: Team;
  people: Actor[];
}

export interface Circles {
  circles: Circle[];
  /** People (kind person) in no team, newest first by metadata.first_seen. */
  unassigned: Actor[];
  /** Agents and services. */
  others: Actor[];
}

const byName = (a: Actor, b: Actor): number => a.name.localeCompare(b.name);

function firstSeen(a: Actor): number {
  const v = a.metadata["first_seen"];
  const t = typeof v === "string" ? Date.parse(v) : NaN;
  return Number.isNaN(t) ? 0 : t;
}

export function groupCircles(
  actors: readonly Actor[],
  teams: readonly Team[],
): Circles {
  const rank = (t: Team): number => {
    const i = (CIRCLE_ORDER as readonly string[]).indexOf(t.name);
    return i < 0 ? CIRCLE_ORDER.length : i;
  };
  const ordered = [...teams].sort(
    (a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name),
  );
  const people = actors.filter((a) => a.kind === "person");
  const member = new Set(teams.flatMap((t) => t.members));
  return {
    circles: ordered.map((team) => ({
      team,
      people: people.filter((a) => team.members.includes(a.id)).sort(byName),
    })),
    unassigned: people
      .filter((a) => !member.has(a.id))
      .sort((a, b) => firstSeen(b) - firstSeen(a) || byName(a, b)),
    others: actors.filter((a) => a.kind !== "person").sort(byName),
  };
}

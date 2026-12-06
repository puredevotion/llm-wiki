// Names for the ids that tasks and events carry: projects, actors (people, agents) and teams.
import { useMemo } from "react";
import { useApi } from "./app";
import type { Actor, Project, Team } from "./schemas";
import { useQuery } from "./useQuery";

export interface Directory {
  loading: boolean;
  projects: Project[];
  actors: Actor[];
  teams: Team[];
  actorName: (id: string | undefined) => string;
  projectName: (id: string | undefined) => string;
}

export function useDirectory(): Directory {
  const api = useApi();
  const projects = useQuery(() => api.projects(), [api]);
  const actors = useQuery(() => api.actors(), [api]);
  const teams = useQuery(() => api.teams(), [api]);
  return useMemo(() => {
    const p = projects.data ?? [];
    const a = actors.data ?? [];
    const t = teams.data ?? [];
    const actorById = new Map(a.map((x) => [x.id, x.name]));
    const projectById = new Map(p.map((x) => [x.id, x.name]));
    return {
      loading: projects.loading || actors.loading || teams.loading,
      projects: p,
      actors: a,
      teams: t,
      actorName: (id) => (id === undefined ? "" : (actorById.get(id) ?? id)),
      projectName: (id) => (id === undefined ? "" : (projectById.get(id) ?? id)),
    };
  }, [projects.data, projects.loading, actors.data, actors.loading, teams.data, teams.loading]);
}

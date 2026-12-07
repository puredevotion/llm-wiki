// How many imported news events each project holds. There is no count endpoint, so this asks for
// each project's events (capped) and counts them; a project whose request fails is left out.
import type { Api } from "./api";
import { useQuery, type QueryState } from "./useQuery";

/** Upper bound of one project's events we ask for; counts above it show as the cap. */
export const NEWS_COUNT_CAP = 500;

export function useNewsCounts(
  api: Api,
  projectIds: readonly string[],
): QueryState<Readonly<Record<string, number>>> {
  return useQuery(async () => {
    const entries = await Promise.all(
      projectIds.map(async (id): Promise<[string, number] | undefined> => {
        try {
          return [id, (await api.projectEvents(id, { limit: NEWS_COUNT_CAP })).length];
        } catch {
          return undefined;
        }
      }),
    );
    return Object.fromEntries(entries.filter((e) => e !== undefined));
  }, [api, projectIds.join(",")]);
}

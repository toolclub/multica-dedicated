// Fork-owned dashboard query: unknown-cost-attribution usage. Kept in its own
// file so the blueprint can declare this seam without also declaring every
// unrelated governance query in `queries.ts`.
import { queryOptions } from "@tanstack/react-query";
import { sharingApi } from "./api";

// The usage notice lives under the dashboard key namespace (not
// `sharingKeys`): the dashboard refresh button invalidates
// `["dashboard", wsId]`, which must also refetch this query. Window/project/tz
// participate in the key so a range or scope change never shows a stale count.
const seeyonDashboardUsageKey = {
  unattributed: (
    wsId: string,
    days: number,
    projectId: string | null,
    tz: string,
    historyLimit: number | null | undefined,
    squadId: string | null,
  ) =>
    [
      "dashboard",
      wsId,
      "usage-unattributed",
      days,
      projectId,
      tz,
      historyLimit ?? null,
      squadId,
    ] as const,
};

/**
 * COST-9 notice beside the cost card: runs in the window whose runtime row is
 * gone, so no workspace can be charged for them. Same window (`days` / `tz`)
 * and project filter as the cost card, so the count describes the same slice.
 */
export const dashboardUsageUnattributedOptions = (
  wsId: string,
  days: number,
  projectId: string | null,
  tz: string,
  historyLimit: number | null | undefined,
  squadId: string | null = null,
) =>
  queryOptions({
    queryKey: seeyonDashboardUsageKey.unattributed(wsId, days, projectId, tz, historyLimit, squadId),
    queryFn: () =>
      sharingApi.fetchDashboardUsageUnattributed({
        days,
        project_id: projectId ?? undefined,
        tz,
        squad_id: squadId ?? undefined,
      }),
    enabled: !!wsId && historyLimit !== undefined,
    // The rollup this notice accompanies is materialised every 5 minutes;
    // polling on the same cadence keeps the notice from drifting from the
    // cost card without adding a second refresh cycle.
    staleTime: 60_000,
    refetchInterval: 5 * 60_000,
  });

"use client";

// Fork-only query + derived flag for the workspace dashboard's
// unknown-attribution notice (COST-9). The community page imports this hook
// and never reads the fork response shape itself.
import { useQuery } from "@tanstack/react-query";
import { dashboardUsageUnattributedOptions } from "@multica/core/seeyon/sharing";

export function useSeeyonDashboardUsageNotices(
  wsId: string,
  days: number,
  projectId: string | null,
  tz: string,
  historyLimit: number | null | undefined,
  squadId: string | null,
) {
  const query = useQuery(
    dashboardUsageUnattributedOptions(wsId, days, projectId, tz, historyLimit, squadId),
  );
  // Deliberately not exposing isLoading/isFetching: the notice is additive and
  // must never gate the Usage tab's skeleton. The card keeps its own data
  // while this probe is in flight.
  return {
    usage: query.data,
    /** True when the cost card has an unknown-attribution notice to show. */
    hasUnknownAttribution: (query.data?.task_count ?? 0) > 0,
    /**
     * Whether the probe has answered at least once. Only the empty-state gate
     * reads this: while it is false the page must not conclude "no usage" (a
     * workspace whose only usage is unattributed would otherwise flash the
     * empty state before the notice arrives). It is deliberately not a
     * skeleton/loading gate.
     */
    noticesSettled: query.isFetched,
  };
}

// Workspace-dashboard usage aggregation owned by cross-workspace sharing
// (sub-requirement ③). Fork-only: `packages/views/dashboard/utils.ts` stays a
// community file, so the shared segment and the unpriced-token notice are
// computed here and handed to the dashboard through the seeyon components.
import type { DashboardUsageDaily } from "@multica/core/types";

export interface SharedUsageTotals {
  taskCount: number;
  tokens: number;
}

// Shared usage: this workspace's agents invoked from ANOTHER workspace's issue
// or chat. The hourly rollup keys a run by the agent's workspace (= the
// publisher), so the publisher is the side that sees shared usage; the receiver
// sees none of it. Usage only — no amount is derived here, because those runs
// already sit in the cost total beside it and the server never sends money in
// the `shared_*` segment (COST-2). A run with no context belongs to no
// workspace, so it is not counted here either (COST-8).
export function computeSharedUsageTotals(
  usage: DashboardUsageDaily[],
): SharedUsageTotals {
  return usage.reduce<SharedUsageTotals>(
    (acc, u) => ({
      taskCount: acc.taskCount + (u.shared_task_count ?? 0),
      tokens:
        acc.tokens +
        (u.shared_input_tokens ?? 0) +
        (u.shared_output_tokens ?? 0) +
        (u.shared_cache_read_tokens ?? 0) +
        (u.shared_cache_write_tokens ?? 0),
    }),
    { taskCount: 0, tokens: 0 },
  );
}

// Tokens in the window that the provider did not price, i.e. the part of the
// cost total the client had to estimate from its rate table. `uncosted_*` is
// already narrowed server-side to runs this workspace carried (attribution
// unknown runs are excluded from it), so a plain sum matches the cost total
// beside it. Used only to decide whether to show "partly estimated" (COST-6);
// the amount itself stays `estimateCost`'s job.
export function computeUncostedTokenTotal(usage: DashboardUsageDaily[]): number {
  return usage.reduce(
    (total, u) =>
      total +
      (u.uncosted_input_tokens ?? 0) +
      (u.uncosted_output_tokens ?? 0) +
      (u.uncosted_cache_read_tokens ?? 0) +
      (u.uncosted_cache_write_tokens ?? 0),
    0,
  );
}

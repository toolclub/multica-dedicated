import { z } from "zod";

// ---------------------------------------------------------------------------
// Workspace dashboard cost attribution (sub-requirement ③)
//
// The workspace usage endpoints are community endpoints, but two pieces of
// their wire shape are fork-only: the `shared_*` segment (usage of this
// workspace's agents invoked from another workspace's context) and the
// unknown-cost-attribution response. They live here so the community schema
// files only spread one fragment with a `seeyon:` marker.
// ---------------------------------------------------------------------------

/**
 * The fork-only `shared_*` fields on a workspace usage row. Optional because a
 * backend that predates cost attribution sends none; the UI then reads 0.
 *
 * Usage only — no amount: these runs already sit in the row's `cost_usd_ticks`
 * (they ran on this workspace's runtime).
 */
export interface DashboardSharedUsageFields {
  shared_task_count?: number;
  shared_input_tokens?: number;
  shared_output_tokens?: number;
  shared_cache_read_tokens?: number;
  shared_cache_write_tokens?: number;
}

/**
 * Zod fragment spread into the community daily / by-agent row schemas.
 * `.default(0)` rather than `.optional()`: a pre-attribution backend has no
 * shared segment at all, which is exactly 0, and the UI keys "hide the badge"
 * off a plain `> 0`.
 */
export const seeyonDashboardSharedUsageShape = {
  shared_task_count: z.number().default(0),
  shared_input_tokens: z.number().default(0),
  shared_output_tokens: z.number().default(0),
  shared_cache_read_tokens: z.number().default(0),
  shared_cache_write_tokens: z.number().default(0),
} as const;

/**
 * Unknown-cost-attribution usage (`GET /api/dashboard/usage/unattributed`,
 * COST-9): runs whose runtime row is gone. Every field defaults to 0 so a
 * backend that predates the endpoint means "nothing to report". Unknown keys
 * are stripped (not `.loose()`): no amount field exists by contract, and a
 * newer backend must not be able to smuggle money onto the typed response.
 */
export const dashboardUsageUnattributedSchema = z.object({
  task_count: z.number().default(0),
  input_tokens: z.number().default(0),
  output_tokens: z.number().default(0),
  cache_read_tokens: z.number().default(0),
  cache_write_tokens: z.number().default(0),
});
export type DashboardUsageUnattributed = z.infer<
  typeof dashboardUsageUnattributedSchema
>;

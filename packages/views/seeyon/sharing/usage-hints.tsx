"use client";

// Fork-only notices beside the workspace dashboard's cost card
// (sub-requirement ③): the cross-workspace shared-usage badge, the
// "partly estimated" marker, and the unknown-cost-attribution count. The page
// stays a community file and renders this one component, so the aggregation
// and the fork copy never live in `packages/views/dashboard/`.
import { useMemo } from "react";
import type { DashboardUsageDaily } from "@multica/core/types";
import type { DashboardUsageUnattributed } from "@multica/core/seeyon/sharing";
import { formatTokens } from "../../runtimes/utils";
import { useT } from "../../i18n";
import {
  computeSharedUsageTotals,
  computeUncostedTokenTotal,
} from "./usage-totals";

export function UsageCostHints({
  usage,
  unattributed,
}: {
  /** Daily rows already trimmed to the dashboard window. */
  usage: DashboardUsageDaily[];
  /** COST-9 response; `undefined` while loading means "nothing to show yet". */
  unattributed: DashboardUsageUnattributed | undefined;
}) {
  const { t } = useT("dashboard");
  const shared = useMemo(() => computeSharedUsageTotals(usage), [usage]);
  const uncostedTokens = useMemo(
    () => computeUncostedTokenTotal(usage),
    [usage],
  );
  const unattributedCount = unattributed?.task_count ?? 0;

  return (
    <>
      {shared.taskCount > 0 ? (
        <span data-testid="usage-shared-badge">
          {t(($) => $.kpi.shared_hint, {
            runs: shared.taskCount,
            tokens: formatTokens(shared.tokens),
          })}
        </span>
      ) : null}
      {uncostedTokens > 0 ? (
        <span data-testid="usage-estimate-hint">
          {t(($) => $.kpi.estimated_hint)}
        </span>
      ) : null}
      {unattributedCount > 0 ? (
        <span data-testid="usage-unattributed-hint">
          {t(($) => $.kpi.unattributed_hint, { count: unattributedCount })}
        </span>
      ) : null}
    </>
  );
}

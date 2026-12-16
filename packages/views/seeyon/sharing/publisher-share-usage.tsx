"use client";

// Publisher-side usage summary (spec FR14 / AC10, contract 6). The agent owner
// and the publishing workspace's owner/admin see, per target workspace, the
// share status plus how much it was used; nobody else does, and no receiving
// side content appears here. The server enforces the same rule — this gate
// only keeps the request from being made at all.
//
// Cost attribution (sub-requirement ③): each row also carries the tokens that
// target workspace consumed and what those runs cost the publisher. The amount
// is owner/admin-only (spec COST-4) and filtered server-side (design A4), so
// this component never receives it for a plain member who merely owns the
// agent — it shows the usage and leaves the money out.
//
// A target row outlives its share row: when the share record is gone — revoked
// by either side, or removed by lifecycle cleanup (a built-in share whose
// sharer left) — the row keeps its history with status "revoked" (COST-10).
// The label says the relationship ended, not who ended it. The summary has no
// model dimension, so unpriced tokens are shown as tokens, never estimated into
// an amount (COST-6 Delta).
import { useQuery } from "@tanstack/react-query";
import { Loader2 } from "@multica/ui/icons";
import type { Agent } from "@multica/core/types";
import { publisherShareUsageOptions } from "@multica/core/seeyon/sharing";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { Badge } from "@multica/ui/components/ui/badge";
import { formatTokens, formatUsd } from "../../runtimes/utils";
import { costTicksToUsd } from "./amount";
import { useT, useTimeAgo } from "../../i18n";
import { failureReasonLabel } from "../../agents/components/tabs/task-failure";

// Per-target amounts can be a fraction of a cent, which the shared
// two-decimal `formatUsd` would render as "$0.00" and thereby erase. Keep the
// fix local to this summary (COST-6/money display) instead of changing the
// meaning of `formatUsd` for every other caller.
function formatShareAmount(usd: number): string {
  if (usd > 0 && usd < 0.01) return "<$0.01";
  return formatUsd(usd);
}

export function PublisherShareUsage({
  agent,
  hasLiveShares,
  className,
}: {
  agent: Agent;
  /**
   * Whether the share table still has a live row. The row set is driven by
   * usage as well, so a publisher whose last share record is gone must still
   * see the history block (COST-10); `false` only means "nothing live to show".
   */
  hasLiveShares: boolean;
  className?: string;
}) {
  const { t } = useT("agents");
  const timeAgo = useTimeAgo();
  const wsId = useWorkspaceId();
  const user = useAuthStore((s) => s.user);
  const { role } = useCurrentMember(wsId);

  // Only the agent owner and this workspace's owner/admin may ask. Anyone else
  // gets no request and no block.
  const canSee = role === "owner" || role === "admin" || (!!user?.id && agent.owner_id === user.id);
  // The amount keeps the narrower owner/admin threshold (spec COST-4).
  const canSeeAmount = role === "owner" || role === "admin";
  const usage = useQuery(publisherShareUsageOptions(wsId, agent.id, canSee));
  if (!canSee) return null;

  const rows = usage.data ?? [];
  // No live share and no history: there is nothing to show, and an empty
  // block would be noise. While the history probe is in flight the block
  // stays hidden; an ended row makes it appear once the response lands.
  if (!hasLiveShares && rows.length === 0) return null;

  return (
    <section data-testid="publisher-share-usage" className={className}>
      <h4 className="text-body font-medium">
        {t(($) => $.sharing_governance.publisher_usage.title)}
      </h4>
      {usage.isLoading ? (
        <p className="flex items-center gap-2 text-caption text-muted-foreground">
          <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" aria-hidden="true" />
          {t(($) => $.sharing_governance.list.loading)}
        </p>
      ) : usage.isError ? (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.sharing_governance.publisher_usage.load_failed)}
        </p>
      ) : rows.length === 0 ? (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.sharing_governance.publisher_usage.empty)}
        </p>
      ) : (
        <ul className="mt-2 space-y-1">
          {rows.map((row) => {
            const failure = failureReasonLabel(row.lastFailureReason, t);
            const tokens =
              row.inputTokens +
              row.outputTokens +
              row.cacheReadTokens +
              row.cacheWriteTokens;
            const statusLabel =
              row.status === "rejected"
                ? t(($) => $.sharing_governance.status.rejected)
                : row.status === "revoked"
                  ? t(($) => $.sharing_governance.status.revoked)
                  : t(($) => $.sharing_governance.status.active);
            // Absent means "this caller may not see the amount" — the server
            // omits the money fields for a plain member (design A4), so this
            // is the contract signal, not a zero.
            const costTicks = canSeeAmount ? row.costUsdTicks : undefined;
            const uncostedTokens =
              (row.uncostedInputTokens ?? 0) +
              (row.uncostedOutputTokens ?? 0) +
              (row.uncostedCacheReadTokens ?? 0) +
              (row.uncostedCacheWriteTokens ?? 0);
            // No model dimension reaches this summary, so unpriced tokens
            // cannot be priced here (COST-6 Delta). When that is the whole
            // amount, show the tokens instead of a misleading $0.00; when a
            // real amount exists beside them, keep it and append the hint.
            const amount =
              costTicks !== undefined && !(costTicks === 0 && uncostedTokens > 0)
                ? formatShareAmount(costTicksToUsd(costTicks))
                : null;
            const showUncostedOnly =
              costTicks !== undefined && costTicks === 0 && uncostedTokens > 0;
            return (
              <li
                key={row.workspaceId}
                data-testid="publisher-share-usage-row"
                className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 rounded-md border px-3 py-2"
              >
                <div className="flex min-w-0 items-center gap-2">
                  <span className="truncate text-body">
                    {row.workspaceName || row.workspaceId}
                  </span>
                  <Badge variant={row.status === "rejected" ? "destructive" : "outline"}>
                    {statusLabel}
                  </Badge>
                </div>
                <div className="flex flex-wrap items-center gap-x-3 text-caption text-muted-foreground">
                  <span>
                    {row.calls > 0
                      ? t(($) => $.sharing_governance.publisher_usage.calls, { count: row.calls })
                      : t(($) => $.sharing_governance.publisher_usage.no_calls)}
                  </span>
                  {tokens > 0 ? (
                    <span data-testid="publisher-share-usage-tokens">
                      {t(($) => $.sharing_governance.publisher_usage.tokens, {
                        tokens: formatTokens(tokens),
                      })}
                    </span>
                  ) : null}
                  {showUncostedOnly ? (
                    <span data-testid="publisher-share-usage-cost">
                      {t(($) => $.sharing_governance.publisher_usage.uncosted_tokens, {
                        tokens: formatTokens(uncostedTokens),
                      })}
                    </span>
                  ) : amount !== null ? (
                    <span data-testid="publisher-share-usage-cost">
                      {t(($) => $.sharing_governance.publisher_usage.cost, {
                        cost: amount,
                      })}
                      {uncostedTokens > 0
                        ? ` · ${t(($) => $.sharing_governance.publisher_usage.uncosted_hint)}`
                        : null}
                    </span>
                  ) : null}
                  <span>
                    {row.lastUsedAt
                      ? t(($) => $.sharing_governance.publisher_usage.last_used, {
                          when: timeAgo(row.lastUsedAt),
                        })
                      : t(($) => $.sharing_governance.publisher_usage.never_used)}
                  </span>
                  {failure ? (
                    <span>
                      {t(($) => $.sharing_governance.publisher_usage.last_failure, {
                        reason: failure,
                      })}
                      {row.lastFailureAt
                        ? ` · ${timeAgo(row.lastFailureAt)}`
                        : null}
                    </span>
                  ) : null}
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

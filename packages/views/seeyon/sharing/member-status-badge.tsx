"use client";

// Member-side visibility of a shared agent (spec FR7/FR15, contract 7).
// Three states, and "unavailable" always carries what the member can do next:
// the missing variable names plus the My-variables entry, or the one contact
// the member cannot make themselves. Members never see call counts or the
// credential surface — those live in the owner/admin governance list.
import { KeyRound } from "@multica/ui/icons";
import type { Agent } from "@multica/core/types";
import { readMemberShareState } from "@multica/core/seeyon/sharing";
import { useWorkspacePaths } from "@multica/core/paths";
import { Badge } from "@multica/ui/components/ui/badge";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../../navigation";
import { useT, useTimeAgo } from "../../i18n";

export function MemberStatusBadge({
  agent,
  showStatus = true,
  showReason = true,
  className,
}: {
  agent: Agent;
  /** Status chip. The list renders it on the name line. */
  showStatus?: boolean;
  /** Reason and next step. The list renders it on the second line. */
  showReason?: boolean;
  className?: string;
}) {
  const { t } = useT("agents");
  const paths = useWorkspacePaths();
  const timeAgo = useTimeAgo();
  const state = readMemberShareState(agent);
  if (state.status === "available") return null;

  const reason =
    state.reason === "missing_variables"
      ? t(($) => $.sharing_governance.member_status.missing_variables_lead)
      : state.reason === "runtime_unavailable"
        ? t(($) => $.sharing_governance.member_status.runtime_unavailable)
        : state.reason === "policy_deny"
          ? t(($) => $.sharing_governance.member_status.policy_deny)
          : state.reason === "share_rejected"
            ? t(($) => $.sharing_governance.member_status.rejected)
            : t(($) => $.sharing_governance.member_status.unknown);

  // Only resolved on the path that needs a link: an older caller may not have
  // registered a settings route, and no other state navigates anywhere. The
  // entry is keyed off the reason, not `seeyon_share_actionable`: the reason is
  // the contract signal that survives a backend that omits the flag.
  const variablesHref =
    state.reason === "missing_variables"
      ? `${paths.settings()}?tab=variables`
      : null;

  return (
    <>
      {showStatus && (
        <Badge
          data-testid="member-status-badge"
          variant={state.status === "rejected" ? "destructive" : "outline"}
          className={cn("font-normal", className)}
        >
          {state.status === "rejected"
            ? t(($) => $.sharing_governance.member_status.rejected)
            : t(($) => $.sharing_governance.member_status.unavailable)}
        </Badge>
      )}
      {showReason && (
        <span
          data-testid="member-status-reason"
          className={cn(
            "flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-caption text-muted-foreground",
            className,
          )}
        >
          <span className="truncate">{reason}</span>
          {state.reasonAt ? (
            <span
              data-testid="member-status-reason-at"
              className="shrink-0 text-faint-foreground"
            >
              {t(($) => $.sharing_governance.member_status.reason_at, {
                when: timeAgo(state.reasonAt),
              })}
            </span>
          ) : null}
          {state.reasonNames.map((name) => (
            <span
              key={name}
              className="shrink-0 rounded-xs border border-surface-border bg-surface-hover px-1 font-mono text-micro"
            >
              {name}
            </span>
          ))}
          {variablesHref && (
            <AppLink
              href={variablesHref}
              className="inline-flex shrink-0 items-center gap-1 text-primary underline-offset-4 hover:underline focus-visible:outline-2 focus-visible:outline-ring"
            >
              <KeyRound className="size-3" aria-hidden="true" />
              {t(($) => $.sharing_governance.member_status.configure_variables)}
            </AppLink>
          )}
        </span>
      )}
    </>
  );
}

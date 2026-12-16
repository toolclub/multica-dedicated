"use client";

import { useQuery } from "@tanstack/react-query";
import { ExternalLink, Link2, AlertCircle } from "@multica/ui/icons";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { StatusIcon } from "../../issues/components/status-icon";
import { useStatusLabel } from "../../issues/utils/status-label";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import type { WorkflowNode, WorkflowIssueFact } from "@multica/core/seeyon/workflows";
import type { Issue } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { useWorkflowCopy } from "./copy";

export type WorkflowIssueBatch = {
  facts: WorkflowIssueFact[];
  factsById?: Map<string,WorkflowIssueFact>;
  pending: boolean;
  failed: boolean;
  retry: () => void;
};
export function WorkflowChildIssueLink({ issue }: { issue: WorkflowIssueFact }) {
  const paths = useWorkspacePaths();
  const { t } = useT("workflowOrchestration");
  const label = t($ => $.progress.viewSubtask);
  const name = [issue.identifier, issue.title].filter(Boolean).join(" · ");
  return <AppLink href={paths.issueDetail(issueRouteRef(issue))} target="_blank" newTabTitle={name}
    aria-label={name ? `${label} · ${name}` : label}
    className="nodrag nopan inline-flex shrink-0 items-center gap-1 rounded-sm text-caption font-medium text-brand hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    onPointerDown={event => event.stopPropagation()} onClick={event => event.stopPropagation()}
    onAuxClick={event => event.stopPropagation()}>
    {label}<ExternalLink aria-hidden="true" className="size-3" />
  </AppLink>;
}

function statusesCategory(value: string | null | undefined): Issue["status_category"] {
  return value === "unstarted" || value === "started" || value === "done" || value === "closed" ? value : undefined;
}
type IssueSummary = Pick<Issue, "id" | "identifier" | "title" | "status" | "status_category">;
function IssueDestination({
  issue,
  wsId,
  showAction,
}: {
  issue: IssueSummary;
  wsId: string;
  showAction: boolean;
}) {
  const paths = useWorkspacePaths();
  const statuses = useIssueStatuses(wsId);
  const statusLabel = useStatusLabel(wsId);
  const c = useWorkflowCopy();
  const statusBadge = (
    <span
      title={c.liveIssueStatus}
      className="inline-flex max-w-full items-center gap-1.5 rounded-full bg-muted px-2 py-0.5 text-caption text-foreground"
    >
      <StatusIcon
        status={issue.status}
        category={issue.status_category ?? statuses.categoryOf(issue.status)}
        color={statuses.colorOf(issue.status)}
        icon={statuses.iconOf(issue.status)}
        className="size-3.5 shrink-0"
      />
      <span className="truncate">{statusLabel(issue.status)}</span>
    </span>
  );
  const details = (
    <>
      <span className="font-semibold">{issue.identifier}</span>
      <span className="line-clamp-2 break-words text-muted-foreground">
        {issue.title}
      </span>
      {statusBadge}
    </>
  );
  return (
    <div className="space-y-2">
      {showAction && <div className="space-y-1 text-caption">{details}</div>}
      <AppLink
        href={paths.issueDetail(issueRouteRef(issue))}
        target="_blank"
        aria-label={
          showAction
            ? `${c.openIssue}: ${issue.identifier}`
            : `${issue.identifier}: ${issue.title}`
        }
        newTabTitle={`${issue.identifier}: ${issue.title}`}
        className={
          showAction
            ? "nodrag nopan inline-flex items-center gap-1.5 rounded-md border border-input bg-background px-3 py-1.5 text-caption font-medium hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            : "nodrag nopan block space-y-1 rounded-md border border-surface-border bg-background p-2 text-caption text-brand hover:border-brand focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        }
        onPointerDown={(event) => event.stopPropagation()}
        onClick={(event) => event.stopPropagation()}
        onAuxClick={(event) => event.stopPropagation()}
      >
        {showAction ? (
          <>
            <ExternalLink className="size-3.5" />
            {c.openIssue}
          </>
        ) : (
          <>
            <span className="flex items-center justify-between gap-2">
              <span className="font-semibold">{issue.identifier}</span>
              <ExternalLink className="size-3 shrink-0" />
            </span>
            <span className="line-clamp-2 break-words text-muted-foreground">
              {issue.title}
            </span>
            {statusBadge}
          </>
        )}
      </AppLink>
    </div>
  );
}

/** A live issue lookup annotates the reference without turning the graph into an executor. */
export function LinkedIssueSummary({
  wsId,
  issueId,
  showAction = false,
  plannedAssignee,
  batch,
  linkUnavailable = false,
}: {
  wsId: string;
  issueId?: string;
  linkUnavailable?:boolean;
  showAction?: boolean;
  plannedAssignee?: WorkflowNode["assignee"];
  batch?: WorkflowIssueBatch;
}) {
  const c = useWorkflowCopy();
  const {
    data: detail,
    isPending: detailPending,
    isError: detailError,
    refetch: refetchDetail,
  } = useQuery({
    ...issueDetailOptions(wsId, issueId ?? ""),
    enabled: !!issueId && !batch,
    refetchInterval: false,
    refetchOnWindowFocus: true,
  });
  const fact = issueId ? batch?.factsById?.get(issueId) ?? batch?.facts.find((item) => item.id === issueId) : undefined;
  const issue = batch ? fact && {
    id: fact.id, title: fact.title, status: fact.status, status_category:statusesCategory(fact.statusCategory),
    identifier: fact.identifier || `#${fact.number}`,
    assignee_type: fact.assigneeType, assignee_id: fact.assigneeId,
  } : detail;
  const isPending = batch ? batch.pending : detailPending;
  const isError = batch ? batch.failed : detailError;
  const refetch = batch ? batch.retry : refetchDetail;
  if (!issueId)
    return (
      <p className="flex items-center gap-1.5 text-caption text-muted-foreground">
        <Link2 className="size-3.5" />
        {linkUnavailable ? c.unavailableIssue : c.unlinkedIssue}
      </p>
    );
  if (isPending)
    return (
      <p
        role="status"
        aria-busy="true"
        className="text-caption text-muted-foreground"
      >
        {c.loadingIssue}
      </p>
    );
  if (isError || !issue)
    return (
      <div className="space-y-1 text-caption text-muted-foreground">
        <p className="flex items-center gap-1.5">
          <AlertCircle className="size-3.5" />
          {c.unavailableIssue}
        </p>
        <Button
          className="nodrag nopan"
          size="xs"
          variant="ghost"
          onPointerDown={(event) => event.stopPropagation()}
          onClick={(event) => {
            event.stopPropagation();
            void refetch();
          }}
        >
          {c.retry}
        </Button>
      </div>
    );
  const mismatch = plannedAssignee && (plannedAssignee.type !== issue.assignee_type || plannedAssignee.id !== issue.assignee_id);
  return <>
    <IssueDestination wsId={wsId} issue={issue} showAction={showAction} />
    {showAction && mismatch && <p role="status" className="mt-2 rounded-lg bg-warning/10 p-2 text-caption">{c.assigneeMismatch}</p>}
  </>;
}

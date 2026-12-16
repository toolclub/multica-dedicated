"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowUpRight, ExternalLink, GitBranch } from "@multica/ui/icons";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { workflowExecutionOptions, workflowReferencesOptions } from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { AppLink } from "../../navigation";
import { WorkflowRefreshNotice } from "./refresh-notice";
import { ReviewPlanRefresh } from "./review-selection";
import { WorkflowDialog } from "./workflow-dialog";
import { useWorkflowCopy } from "./copy";
import { useDecisionCards } from "./use-decision-cards";
import { WorkflowNodeProgress } from "./node-progress";

/** Child issues inspect the applied plan and review only their own linked node. */
export function ChildIssueWorkflowReference({
  wsId,
  issueId,
  parentIssueId,
}: {
  wsId: string;
  issueId: string;
  parentIssueId: string;
}) {
  const c = useWorkflowCopy();
  const paths = useWorkspacePaths();
  const [open, setOpen] = useState(false);
  const { data: references = [], isError, refetch } = useQuery(
    workflowReferencesOptions(wsId, { issueId: parentIssueId }, true),
  );
  const reference = references.find(
    (document) => document.activeRevision && document.activeGraph,
  );
  const execution = useQuery({
    ...workflowExecutionOptions(wsId, reference?.id ?? ""),
    enabled: !!reference?.activeRevision,
  });
  const { draftProps } = useDecisionCards(wsId, reference?.id, execution.data);
  const linkedNode = execution.data?.nodes.find(node => node.issueId === issueId);
  const definition = reference?.activeGraph?.nodes.find(node => node.id === linkedNode?.nodeId);
  const retry = () => {
    void refetch({ cancelRefetch: false });
    if (reference?.activeRevision) void execution.refetch({ cancelRefetch: false });
  };
  if (!reference?.activeRevision || !reference.activeGraph) {
    return isError ? <div className="px-3 py-2"><WorkflowRefreshNotice failed onRetry={retry}/></div> : null;
  }
  const graphHash = reference.activePlanHash;
  const planHash = execution.data?.planHash;
  const mismatch = graphHash && planHash && graphHash !== planHash;
  const failed = isError || execution.isError;
  const refreshNotice = mismatch
    ? <ReviewPlanRefresh referenceId={reference.id} graphHash={graphHash} planHash={planHash} failed={failed} onRetry={retry}/>
    : <WorkflowRefreshNotice failed={isError || (!open && execution.isError)} onRetry={retry}/>;
  const applied = {
    ...reference,
    name: reference.activeName ?? reference.name,
    graph: reference.activeGraph,
  };
  const viewParent = (
    <Button type="button" variant="ghost" size="sm" aria-haspopup="dialog"
      className="h-auto min-h-7 max-w-full gap-1 whitespace-normal px-1 text-caption text-muted-foreground hover:text-foreground"
      onClick={() => setOpen(true)}>
      {c.viewParentWorkflow}
      <ArrowUpRight aria-hidden="true" className="size-3.5" />
    </Button>
  );
  return (
    <div className="min-w-0 py-2" data-testid="child-parent-workflow">
      {definition && execution.data && !open ? (
        <div data-testid="workflow-child-progress" className="@container/step min-w-0 rounded-xl border border-surface-border bg-surface px-4 py-3 shadow-surface">
          <WorkflowNodeProgress key={definition.id} {...draftProps(definition.id)} wsId={wsId} referenceId={reference.id}
            graph={reference.activeGraph} node={definition} execution={execution.data} nodeScoped
            headerAction={viewParent} disabled={failed || !!mismatch} assigneeName={definition.assignee?.name}/>
        </div>
      ) : (
        <div className="flex items-center gap-1 text-brand">
          <GitBranch className="size-4" aria-hidden="true"/>{viewParent}
        </div>
      )}
      {!open && refreshNotice}
      {open && (
        <WorkflowDialog
          wsId={wsId}
          document={applied}
          readOnly
          highlightIssueId={issueId}
          nodeActionIssueId={issueId}
          onClose={() => setOpen(false)}
          onSaved={() => {}}
          contextAddon={
            <div className="flex flex-wrap items-center justify-between gap-2 px-4 pb-2 text-caption">
              {refreshNotice}
              <span className="text-muted-foreground">
                {c.parentWorkflowHint}
              </span>
              <AppLink
                href={paths.issueDetail(issueRouteRef({ id: reference.issueId ?? parentIssueId, identifier: null }))}
                target="_blank"
                className="inline-flex items-center gap-1.5 text-brand hover:underline"
              >
                <ExternalLink className="size-3.5" />
                {c.openParentIssue}
              </AppLink>
            </div>
          }
        />
      )}
    </div>
  );
}

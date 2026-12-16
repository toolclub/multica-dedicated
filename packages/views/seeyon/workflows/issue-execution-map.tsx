"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { workflowConfigOptions, workflowExecutionOptions, type WorkflowGraph } from "@multica/core/seeyon/workflows";
import { useT } from "../../i18n";
import { ReviewPlanRefresh } from "./review-selection";
import { WorkflowMapDialog } from "./workflow-map-dialog";
import { WorkflowCanvas, type WorkflowFocus } from "./workflow-canvas";
import { WorkflowExecutionControls } from "./execution-controls";
import { SaveWorkflowTemplate } from "./save-workflow-template";
import { WorkflowParticipation } from "./workflow-participation";

export function IssueExecutionMap({ wsId, referenceId, graph, stale, allowConfirm, onEdit, graphHash, onRefreshGraph }: {
  wsId: string;
  referenceId: string;
  graph: WorkflowGraph;
  stale: boolean;
  allowConfirm: boolean;
  graphHash?: string;
  onRefreshGraph?: () => void;
  onEdit?: (focus: WorkflowFocus) => void;
}) {
  const { t } = useT("workflowOrchestration");
  const query = useQuery(workflowExecutionOptions(wsId, referenceId));
  const execution = query.data;
  const config = useQuery({ ...workflowConfigOptions(wsId), enabled: execution?.state === "completed" });
  const facts = execution?.issueFacts;
  const mismatch = graphHash && execution?.planHash && graphHash !== execution.planHash;
  const { isPending, isError, refetch } = query;
  const graphIds = useMemo(() => new Set(graph.nodes.map(node => node.id)), [graph.nodes]);
  const batch = useMemo(() => ({
    facts: facts ?? [], factsById: new Map(facts?.map(fact => [fact.id, fact])),
    pending: isPending, failed: isError, retry: () => { void refetch(); },
  }), [facts, isPending, isError, refetch]);
  return <section aria-label={t($ => $.progress.title)} data-testid="workflow-execution-map"
    className="mt-2 overflow-hidden rounded-lg border border-surface-border bg-surface">
    <div className="flex items-center justify-between gap-2 px-3 py-2">
      <h3 className="text-body-sm font-semibold">{t($ => $.progress.title)}</h3>
      {execution && execution.nodes.length > 0 && <span className="text-caption text-muted-foreground">
        {t($ => $.execution.accepted)} · {execution.nodes.filter(item => graphIds.has(item.nodeId) && (item.dependencyAccepted ?? item.state === "accepted")).length}/{graph.nodes.length}
      </span>}
      {execution?.state === "completed" && config.data?.enabled && <SaveWorkflowTemplate wsId={wsId} referenceId={referenceId}/>}
    </div>
    {(!execution || execution.state !== "active" || execution.blocker || execution.planChanged || execution.planUpdatePending || execution.authorizationRequired || isError) && <WorkflowExecutionControls
      wsId={wsId} referenceId={referenceId} execution={execution} isPending={isPending} isError={isError}
      onRetry={batch.retry} readOnly={false} dirty={stale || isError} allowConfirm={allowConfirm} />}
    <WorkflowMapDialog title={t($ => $.progress.graph)} closeLabel={t($ => $.editor.close)}>
      {(expanded,toggle) => <>
        {mismatch && <ReviewPlanRefresh referenceId={referenceId} graphHash={graphHash} planHash={execution.planHash}
          failed={stale || isError} onRetry={() => { onRefreshGraph?.(); void refetch({ cancelRefetch: false }); }}/>}
        <WorkflowCanvas wsId={wsId} graph={graph} readOnly progressView onChange={() => {}}
          onEdit={onEdit && !stale && execution && ["active","paused"].includes(execution.state)
            ? (focus) => { if (expanded) toggle(); onEdit(focus); } : undefined}
          expanded={expanded} onToggleExpanded={toggle} referenceId={referenceId}
          execution={execution} issueBatch={batch} coordinationDisabled={stale || isError || !!mismatch}/>
      </>}
    </WorkflowMapDialog>
    {execution && <WorkflowParticipation graph={graph} execution={execution}/>}
  </section>;
}

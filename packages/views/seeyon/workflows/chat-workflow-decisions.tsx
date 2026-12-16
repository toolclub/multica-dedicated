"use client";

import { ReviewPlanRefresh, useReviewSelection } from "./review-selection";
import type { WorkflowDocument, WorkflowExecution } from "@multica/core/seeyon/workflows";
import { useT } from "../../i18n";
import { JoinSummary, WorkflowNodeProgress } from "./node-progress";
import { useDecisionCards } from "./use-decision-cards";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { AppLink } from "../../navigation";
import { WorkflowRefreshNotice } from "./refresh-notice";
import { ExecutionBadge } from "./execution-controls";
import { isCurrentStep, needsWorkflowDecision } from "./node-progress-state";

export function ChatWorkflowDecisions({ wsId, sessionId, document, execution, stale, onRetry }: {
  wsId: string;
  sessionId: string;
  document: WorkflowDocument;
  execution: WorkflowExecution;
  stale: boolean;
  onRetry: () => void;
}) {
  const { t } = useT("workflowOrchestration");
  const paths = useWorkspacePaths();
  const { decisionsFor, draftProps } = useDecisionCards(wsId, document.id, execution);
  const graph = document.activeGraph;
  const nodes = new Map(execution.nodes.map(item => [item.nodeId, item]));
  const decisions = graph ? decisionsFor(graph) : [];
  const {current, select} = useReviewSelection(JSON.stringify([wsId, sessionId, document.id]), decisions,
    item => JSON.stringify([item.id, nodes.get(item.id)?.issueId]));
  if (!graph || document.chatSessionId !== sessionId || !document.issueId) return null;
  if (document.activePlanHash && document.activePlanHash !== execution.planHash) {
    return <ReviewPlanRefresh referenceId={document.id} graphHash={document.activePlanHash}
      planHash={execution.planHash} failed={stale} onRetry={onRetry}/>;
  }
  const count = execution.nodes.filter(needsWorkflowDecision).length;
  const batch = {facts:execution.issueFacts, pending:false, failed:stale, retry:onRetry};
  if (!["active", "paused", "completed"].includes(execution.state) && !current) return null;

  return <section aria-label={t($ => $.progress.pendingDecisions)} data-testid="chat-workflow-decisions"
    className="min-w-0 rounded-xl border border-surface-border bg-surface">
    <header className="flex flex-wrap items-center gap-2 rounded-t-xl bg-muted/40 px-3 py-2">
      <AppLink href={paths.issueDetail(issueRouteRef({ id: document.issueId, identifier: null }))}
        className="min-w-0 flex-1 truncate text-body-sm font-medium hover:underline">
        {document.activeName ?? document.name}
      </AppLink>
      {count > 0 && <span className="text-caption font-medium text-brand">{t($ => $.progress.pendingDecisions)} · {count}</span>}
      {(!count || execution.state === "paused") && <ExecutionBadge state={execution.state}/>}
    </header>
    <WorkflowRefreshNotice failed={stale} onRetry={onRetry}/>
    {!current && decisions.length > 0 && <p role="status" className="px-3 pt-2 text-body-sm text-muted-foreground">
      {t($ => $.inbox.selectNext)}
    </p>}
    {(decisions.length > 1 || (!current && decisions.length > 0)) && <div role="group" aria-label={t($ => $.progress.currentSteps)}
        className="flex flex-wrap gap-1 px-3 pt-2">
        {decisions.map(item => <Button key={item.id} type="button" size="xs"
          className="max-w-full" variant={item === current ? "brandSubtle" : "outline"}
          aria-pressed={item === current} onClick={() => select(item)}>
          <span className="truncate">{item.title}</span>
          {needsWorkflowDecision(nodes.get(item.id)) && <span className="size-1.5 shrink-0 rounded-full bg-brand"/>}
        </Button>)}
      </div>}
    {current ? <>
      <JoinSummary execution={execution} graph={graph} nodeId={current.id}/>
      <div className="p-3"><WorkflowNodeProgress {...draftProps(current.id)} wsId={wsId}
        referenceId={document.id} graph={graph} execution={execution} node={current}
        disabled={stale} issueBatch={batch}/></div>
    </> : !decisions.length && execution.state !== "completed" && <div className="max-h-36 space-y-1 overflow-auto px-3 py-2">
      {graph.nodes.map(item => {
        const node = nodes.get(item.id);
        if (!node || !isCurrentStep(node)) return null;
        return <AppLink key={item.id} href={paths.issueDetail(issueRouteRef({ id: node.issueId || document.issueId!, identifier: null }))}
          className="flex items-center justify-between gap-2 rounded-sm px-1 py-1 text-body-sm hover:bg-accent">
          <span className="truncate">{item.title}</span>
          <ExecutionBadge state={node.state} round={node.round} node={node}/>
        </AppLink>;
      })}
    </div>}
  </section>;
}

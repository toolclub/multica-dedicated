"use client";

import { useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Bot, GitBranch as GitFork, ListChecks, UserRound, Users as UsersRound, X } from "@multica/ui/icons";
import { WorkflowMark } from "./workflow-mark";
import { WorkflowDetails } from "./workflow-details";
import { workflowConfigOptions, workflowExecutionOptions, workflowKeys, type WorkflowAcceptanceEvidence, type WorkflowExecution, type WorkflowGraph, type WorkflowNode } from "@multica/core/seeyon/workflows";
import { agentListOptions, memberListOptions, squadListOptions } from "@multica/core/workspace/queries";
import { childIssuesOptions } from "@multica/core/issues/queries";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { ExecutionLogSection } from "../../issues/components/execution-log-section";
import { useStatusLabel } from "../../issues/utils/status-label";
import { AppLink } from "../../navigation";
import { WorkflowRefreshNotice } from "./refresh-notice";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { IssueOutputEvidence } from "./issue-output-evidence";
import { NodeDiscussion } from "./node-discussion";
import { useWorkflowCopy } from "./copy";
import { ExecutionBadge, WorkflowNodeExecutionControls } from "./execution-controls";
import { LinkedIssueSummary, WorkflowChildIssueLink, type WorkflowIssueBatch } from "./linked-issue-summary";
import { ReviewWait } from "./review-wait";
import { Textarea } from "@multica/ui/components/ui/textarea";
import type { DecisionEdit } from "./use-decision-cards";
import { needsWorkflowDecision } from "./node-progress-state";

function NodeOwner({wsId, type, id, name}: {wsId: string; type: string; id: string; name?: string}) {
  const { t } = useT("workflowOrchestration");
  const members = useQuery({...memberListOptions(wsId), enabled: !name && type === "member"});
  const agents = useQuery({...agentListOptions(wsId), enabled: !name && type === "agent"});
  const squads = useQuery({...squadListOptions(wsId), enabled: !name && type === "squad"});
  const resolved = name ?? (type === "member" ? members.data?.find(m => m.user_id === id)?.name
    : type === "agent" ? agents.data?.find(a => a.id === id)?.name : squads.data?.find(s => s.id === id)?.name);
  const Icon = type === "agent" ? Bot : type === "squad" ? UsersRound : UserRound;
  return resolved ? <span className="inline-flex min-w-0 max-w-full items-center gap-1.5 text-caption text-muted-foreground">
    <Icon aria-hidden="true" className="size-3.5 shrink-0"/>
    <span className="sr-only">{t($ => $.progress.assignee)}</span>
    <span className="truncate" title={resolved}>{resolved}</span>
  </span> : null;
}

function SquadContributions({ wsId, issueId, identifier, title }: { wsId: string; issueId: string; identifier: string; title: string }) {
  const { t } = useT("workflowOrchestration");
  const [open, setOpen] = useState(false);
  const children = useQuery({...childIssuesOptions(wsId, issueId), enabled:open});
  const paths = useWorkspacePaths();
  const statusLabel = useStatusLabel(wsId);
  return <details onToggle={e=>setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer text-body-sm font-medium">{t($ => $.progress.contributions)}</summary>
    {open && <div className="mt-2 space-y-2 text-caption">
      <WorkflowRefreshNotice failed={children.isError} onRetry={()=>{void children.refetch();}}/>
      {children.data?.map(child=><div className="space-y-1" key={child.id}>
        <AppLink className="text-brand hover:underline" href={paths.issueDetail(issueRouteRef(child))}>{child.identifier} · {child.title}</AppLink>
        <span className="ml-2">{statusLabel(child.status)}</span>
        {child.assignee_type && child.assignee_id && <NodeOwner wsId={wsId} type={child.assignee_type} id={child.assignee_id}/>}
      </div>)}
      <ExecutionLogSection issueId={issueId} identifier={identifier} issueTitle={title}/>
    </div>}
  </details>;
}
// A join is a fact about the successor, not a promise to dispatch it.
// Paused workflows and other blockers can still hold accepted work.
export function JoinSummary({ graph, execution, nodeId }: {
  graph: WorkflowGraph;
  execution: WorkflowExecution;
  nodeId: string;
}) {
  const { t } = useT("workflowOrchestration");
  const nodes = new Map(execution.nodes.map(item => [item.nodeId, item]));
  if (!needsWorkflowDecision(nodes.get(nodeId))) return null;
  const nextIds = new Set(graph.edges.filter(edge => edge.kind === "dependency" && edge.source === nodeId).map(edge => edge.target));
  const joins = graph.nodes.flatMap(next => {
    if (!nextIds.has(next.id) || nodes.get(next.id)?.reason !== "workflow_waiting_for_predecessor") return [];
    const parents = new Set(graph.edges.filter(edge => edge.kind === "dependency" && edge.target === next.id).map(edge => edge.source));
    if (parents.size < 2) return [];
    const remaining = graph.nodes.filter(def => {
      const node = nodes.get(def.id);
      return parents.has(def.id) && !(node?.dependencyAccepted ?? node?.state === "accepted");
    });
    if (!remaining.length) return [];
    return [<p key={next.id} className="line-clamp-2 break-words text-body-sm font-medium">
      {t($ => $.progress.joinOutcome, {
        next: next.title, accepted: parents.size - remaining.length, total: parents.size,
        remaining: remaining.map(def => def.title).join(" / "),
      })}
    </p>];
  });
  return joins.length ? <div role="status" className="space-y-1 px-3 pt-2" data-testid="workflow-join-summary">{joins}</div> : null;
}

type NodeProgressProps = DecisionEdit & {
  wsId: string;
  referenceId: string;
  graph: WorkflowGraph;
  node: WorkflowNode;
  execution: WorkflowExecution;
  disabled: boolean;
  issueBatch?: WorkflowIssueBatch;
  nodeScoped?: boolean;
  headerAction?: ReactNode;
  onClose?: () => void;
  assigneeName?: string;
  previewEvidence?: boolean;
};

export function WorkflowNodeProgress(props: NodeProgressProps) {
  const current = props.execution.nodes.find(item => item.nodeId === props.node.id);
  if (!current) return null;
  return <NodeProgress key={props.delivery} {...props} current={current}/>;
}

function NodeProgress({ wsId, referenceId, graph, node, execution, disabled, issueBatch, nodeScoped = false, headerAction, onClose, assigneeName, current, draft, updateDraft, previous, discard, previewEvidence }: NodeProgressProps & { current: WorkflowExecution["nodes"][number] }) {
  const { t } = useT("workflowOrchestration");
  const c = useWorkflowCopy();
  const { data: config } = useQuery(workflowConfigOptions(wsId));
  const evidence: WorkflowAcceptanceEvidence = draft?.evidence ?? {};
  const setEvidence = (value: WorkflowAcceptanceEvidence) => {
    const populated = value.note || value.attachments?.length || value.merge_requests?.length;
    updateDraft({
      evidence: populated ? value : undefined,
      evidenceRevision: populated ? draft?.evidenceRevision ?? fact?.revision : undefined,
    });
  };
  const [discussion, setDiscussion] = useState(false);
  const client = useQueryClient();
  const [sendingNote, setSendingNote] = useState(false);
  const [refreshFailed, setRefreshFailed] = useState(false);
  const [observedRevision, setObservedRevision] = useState<number>();
  const hasEvidence = !!(evidence.note?.trim() || evidence.attachments?.length || evidence.merge_requests?.length);
  const canAccept = needsWorkflowDecision(current);
  const fact = execution.issueFacts.find(item => item.id === current.issueId);
  const beforeComment = useRef<number | undefined>(undefined);
  const changedDelivery = hasEvidence && draft?.evidenceRevision !== undefined && fact?.revision !== undefined &&
    draft.evidenceRevision !== fact.revision;
  // Native comments increment the issue revision in the comment transaction.
  // Fence its next decision until the post-commit observer result is rendered.
  const awaitingCommentFacts = sendingNote || (observedRevision !== undefined && (fact?.revision ?? -1) < observedRevision);
  const refreshAfterComment = async () => {
    setSendingNote(true);
    try {
      const queryKey = workflowKeys.execution(wsId, referenceId);
      await client.cancelQueries({queryKey, exact:true});
      const next = await client.fetchQuery({...workflowExecutionOptions(wsId, referenceId), staleTime:0});
      const revision = next.issueFacts.find(item=>item.id === current.issueId)?.revision;
      setObservedRevision(revision);
      // Only this member's single comment is accounted for. A further
      // revision may contain a replacement delivery and needs a fresh look.
      if (beforeComment.current !== undefined && beforeComment.current === draft?.evidenceRevision &&
          revision === beforeComment.current + 1) {
        updateDraft({evidenceRevision: revision});
      }
      beforeComment.current = undefined;
      setRefreshFailed(false);
    } catch {
      setRefreshFailed(true);
    } finally {
      setSendingNote(false);
    }
  };
  const owner = fact?.assigneeType && fact.assigneeId ? {type:fact.assigneeType, id:fact.assigneeId} : node.assignee;
  const dependencies = graph.edges.filter(edge => edge.kind === "dependency");
  const nextIds = new Set(dependencies.filter(edge => edge.source === node.id).map(edge => edge.target));
  const unmet = new Set<string>(), unresolved = new Set<string>();
  for (const item of execution.nodes) {
    if (item.dependencyAccepted ?? item.state === "accepted") continue;
    if (item.dependencyAccepted === false || item.state !== "released") {
      unmet.add(item.nodeId);
      continue;
    }
    const linked = execution.issueFacts.find(source => source.id === item.issueId);
    if (linked && linked.statusCategory !== "done" && linked.status !== "done") unmet.add(item.nodeId);
    else unresolved.add(item.nodeId);
  }
  const waitingOn = (id: string, except?: string, idsToCheck = unmet) => {
    const ids = new Set(dependencies.filter(edge => edge.target === id && edge.source !== except && idsToCheck.has(edge.source)).map(edge => edge.source));
    return graph.nodes.filter(item => ids.has(item.id)).map(item => item.title);
  };
  const waiting = current.reason === "workflow_waiting_for_predecessor" ? waitingOn(node.id) : [];
  const manual = current.reason === "workflow_waiting_for_predecessor" ? waitingOn(node.id, undefined, unresolved) : [];
  function keepsInput(consumer: typeof current, predecessor: typeof current) {
    const consumed = consumer.inputRounds[predecessor.nodeId];
    return consumer.state !== "waiting" && consumer.state !== "ready" &&
      predecessor.retainedFromRound !== undefined && consumed !== undefined &&
      consumed >= predecessor.retainedFromRound && consumed < predecessor.round;
  }
  const successors = graph.nodes.filter(item => nextIds.has(item.id) &&
    !execution.nodes.some(n => n.nodeId === item.id && keepsInput(n, current)));
  const parents = new Set(dependencies.filter(edge => edge.target === node.id).map(edge => edge.source));
  const acceptedParents = execution.nodes.filter(parent => {
    if (!parents.has(parent.nodeId)) return false;
    if (parent.dependencyAccepted ?? parent.state === "accepted") return true;
    // A node-only rework preserves the specific input already used by this join.
    return keepsInput(current, parent);
  }).length;
  const next = successors.length === 1 ? successors[0] : undefined;
  const nextState = execution.nodes.find(item => item.nodeId === next?.id);
  const readyAfterReview = canAccept && next && nextState?.reason === "workflow_waiting_for_predecessor" &&
    execution.state === "active" && !execution.blocker && !execution.planUpdatePending && !execution.planChanged &&
    dependencies.filter(edge => edge.target === next.id && edge.source !== node.id).every(edge => {
      const upstream = execution.nodes.find(item => item.nodeId === edge.source);
      return upstream?.dependencyAccepted ?? upstream?.state === "accepted";
    });
  const basis = <>
    {canAccept && node.requiresConfirmation && <p className="text-caption">{t($ => $.impact.humanGate)}</p>}
    {parents.size > 1 && <p className="text-caption" data-testid="workflow-join">
      {t($ => $.impact.join, { accepted: acceptedParents, total: parents.size })}
    </p>}
    {waiting.length > 0 && <p className="text-caption"><strong>{t($ => $.progress.prerequisites)}</strong> · {waiting.join(" / ")}</p>}
    {manual.length > 0 && <p className="text-caption">{t($ => $.progress.checkManual)} · {manual.join(" / ")}</p>}
    {readyAfterReview && next && <p className="text-body-sm font-medium text-brand">{t($ => $.progress.continueTo, { name: next.title })}</p>}
    {!readyAfterReview && successors.length > 0 && <div className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-1 text-label leading-5">
      <span className="inline-flex items-center gap-2 self-start text-muted-foreground">
        <GitFork className="size-3.5 shrink-0 rotate-90" aria-hidden="true"/>
        {canAccept ? t($ => $.progress.afterAcceptance) : t($ => $.progress.successors)}
      </span>
      {successors.map((item,index) => {
        const target = execution.nodes.find(executed => executed.nodeId === item.id);
        const others = target?.reason === "workflow_waiting_for_predecessor" ? waitingOn(item.id, node.id) : [];
        return <span key={item.id} className="min-w-0 [overflow-wrap:anywhere]">
          {index > 0 && <span aria-hidden="true" className="me-2 text-muted-foreground">/</span>}
          {item.title}{others.length > 0 && <span className="text-muted-foreground"> · {t($ => $.progress.prerequisites)} {others.join(" / ")}</span>}
        </span>;
      })}
    </div>}
    {canAccept && successors.length === 0 && execution.state === "active" && <p className="text-caption">
      {graph.nodes.every(def => def.id === node.id || execution.nodes.some(n=>n.nodeId === def.id && (n.dependencyAccepted ?? n.state === "accepted"))) ?
        t($=>$.progress.finishLast) : t($=>$.progress.finishBranch)}
    </p>}
    {(node.deliverable || node.acceptance || (current.issueId && !nodeScoped)) && <WorkflowDetails icon={ListChecks} label={c.moreDetails}
      preview={canAccept && node.acceptance && <span aria-hidden="true" className="min-w-0 flex-1 truncate text-caption group-open/step-detail:hidden">{node.acceptance.split("\n", 1)[0]}</span>}>
      <div className="mt-1 space-y-2">
        {node.deliverable && <p className="whitespace-pre-wrap"><strong>{c.deliverable}</strong> · {node.deliverable}</p>}
        {node.acceptance && <p className="whitespace-pre-wrap"><strong>{c.acceptance}</strong> · {node.acceptance}</p>}
        {current.issueId && !nodeScoped && <LinkedIssueSummary wsId={wsId} issueId={current.issueId} batch={issueBatch} showAction />}
      </div>
    </WorkflowDetails>}
    <IssueOutputEvidence preview={previewEvidence} issueId={current.issueId ?? undefined} canChoose={!!config?.supports_status_intent && canAccept && !disabled} value={evidence} onChange={setEvidence} accepted={current.acceptanceEvidence}/>
  </>;
  const ownerLabel = owner && <NodeOwner wsId={wsId} type={owner.type} id={owner.id}
    name={owner.id === node.assignee?.id && owner.type === node.assignee.type ? assigneeName ?? node.assignee.name : undefined}/>;
  const badge = <ExecutionBadge state={current.state} round={current.round} node={current} fact={fact}/>;
  return <section aria-label={node.title} className={cn("min-w-0 [overflow-wrap:anywhere] text-label", headerAction ? "space-y-2" : "flex flex-col gap-1.5")}>
    {headerAction ? (
      <header className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-2.5 gap-y-0.5 border-b border-surface-border pb-2.5 @min-[30rem]/step:flex @min-[30rem]/step:flex-wrap">
        <div className="row-span-2"><WorkflowMark/></div>
        <div className="col-span-2 flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
          <h3 className="min-w-0 text-body font-semibold">{fact?.title === node.title ? t($ => $.progress.title) : node.title}</h3>
          {badge}
        </div>
        <div className="col-start-2 flex min-w-0 flex-wrap items-center gap-x-2">
          {ownerLabel}
          {canAccept && <ReviewWait since={fact?.inReviewAt}/>}
        </div>
        <div className="ms-auto max-w-40">{headerAction}</div>
      </header>
    ) : (
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <h3 className="min-w-0 font-semibold">{node.title}</h3>
        {badge}
        {!nodeScoped && fact && <WorkflowChildIssueLink issue={fact}/>}
        {canAccept && <ReviewWait since={fact?.inReviewAt}/>}
        {ownerLabel}
        {onClose && <Button type="button" variant="ghost" size="icon-xs" className="ml-auto" aria-label={t($ => $.progress.close)} onClick={onClose}><X /></Button>}
      </div>
    )}
    {nodeScoped && <JoinSummary graph={graph} execution={execution} nodeId={node.id}/> }
    {previous.map(([key,priorDraft]) => <div key={key} className="space-y-2 rounded-md bg-muted p-2 text-caption">
      <p role="status">{t($ => $.progress.previousDraft, {round: priorDraft.round})}</p>
      {[priorDraft.rework?.reason, priorDraft.evidence?.note].map((value, index) => value &&
        <Textarea key={index} aria-label={t($ => $.progress.previousDraft, {round: priorDraft.round})}
          value={value} readOnly rows={2} />)}
      {priorDraft.evidence?.attachments?.map(file => <p key={file.id}>{file.label || file.id}</p>)}
      {priorDraft.evidence?.merge_requests?.map(mr => <p key={mr.url}>{mr.url} {mr.head_sha}</p>)}
      <Button type="button" variant="outline" size="xs" onClick={() => discard(key)}>{t($ => $.progress.dismissDraft)}</Button>
    </div>)}
    <fieldset className="flex min-w-0 flex-1 flex-col" disabled={awaitingCommentFacts || refreshFailed} aria-busy={awaitingCommentFacts}>
    <WorkflowNodeExecutionControls wsId={wsId} referenceId={referenceId} execution={execution} nodeId={node.id} disabled={disabled} nodeScoped={nodeScoped} evidence={config?.supports_status_intent && hasEvidence ? evidence : undefined} graph={graph}
      reworkDraft={draft?.rework}
      onReworkDraftChange={rework => updateDraft({ rework })} onAccepted={() => updateDraft({evidence:undefined, evidenceRevision:undefined})}
      nextTitle={readyAfterReview ? next?.title : undefined}
      reviewUpdate={changedDelivery && canAccept && !awaitingCommentFacts && !refreshFailed ? <div className="flex w-full flex-wrap items-center justify-between gap-2 rounded-md bg-muted p-2">
        <p className="text-caption" role="status">{t($ => $.progress.newDelivery, {before:draft.evidenceRevision, after:fact.revision})}</p>
        <Button type="button" size="sm" variant="outline" onClick={() => updateDraft({evidenceRevision:fact.revision})}>
          {t($ => $.progress.reviewedUpdate, {revision:fact.revision})}
        </Button>
      </div> : undefined}
      compact decisionBasis={basis} onSupplement={current.issueId ? () => setDiscussion(value => !value) : undefined} supplementOpen={discussion}/>
    </fieldset>
    <WorkflowRefreshNotice failed={refreshFailed} onRetry={()=>{void refreshAfterComment();}}/>
    {discussion && current.issueId && <p className="text-caption text-muted-foreground">{t($ => $.progress.justComment)}</p>}
    {discussion && current.issueId && <NodeDiscussion issueId={current.issueId} nodeId={node.id} round={current.round}
      onSend={()=>{beforeComment.current=fact?.revision;setSendingNote(true);}} onSettled={async saved=>{
        if (saved) await refreshAfterComment();
        else setSendingNote(false);
      }}/>}
    {owner?.type === "squad" && fact && <SquadContributions wsId={wsId} issueId={fact.id} identifier={fact.identifier} title={fact.title}/>}
  </section>;
}

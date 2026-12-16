"use client";

import { useId, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  AlertCircle, Check, CheckCircle2, CircleDot, Clock3, CornerUpLeft, LocateFixed as Focus, GitBranch as GitFork, History,
  Loader2, MessageSquarePlus, Pause, Play, RefreshCw, Undo2, type IconComponent as LucideIcon,
} from "@multica/ui/icons";
import {
  workflowApi, workflowConfigOptions, workflowKeys, workflowFailure,
  type WorkflowGraph, type WorkflowAcceptanceEvidence, type WorkflowExecution, type WorkflowExecutionAction, type WorkflowExecutionInput, type WorkflowIssueFact, type WorkflowWaitingRun,
} from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useUpdateIssue } from "@multica/core/issues/mutations";
import { useT } from "../../i18n";
import { WorkflowIssueCitations } from "./issue-output-evidence";
import { cn } from "@multica/ui/lib/utils";
import { WorkflowDetails } from "./workflow-details";
import { ReworkScope, previewRework } from "./rework-scope";
import { WorkflowRefreshNotice } from "./refresh-notice";
import { followsRework } from "./node-progress-state";

export { useExecutionCopy } from "./execution-copy";
import { useExecutionCopy } from "./execution-copy";
import { executionMessage, useWorkflowErrorMessage } from "./error-message";
import { TakeoverConfirmation } from "./takeover-confirmation";
import { WorkflowWaitingRuns } from "./waiting-runs";
import { StopConfirmation } from "./stop-confirmation";

function deliveryProgress(node?: WorkflowExecution["nodes"][number], fact?: WorkflowIssueFact) {
  if (node?.state !== "running" || node.reason !== "workflow_waiting_for_issue_update" || node.runStatus !== "completed") return;
  if (fact?.unsettledRuns === undefined || fact.supplementalRuns === undefined) return "primary_completed";
  return fact.unsettledRuns > fact.supplementalRuns ? "contributors" : "awaiting_delivery";
}

export function ExecutionBadge({ state, round, node, fact }: { state: string; round?: number; node?: WorkflowExecution["nodes"][number]; fact?: WorkflowIssueFact }) {
  const c = useExecutionCopy();
  const { t } = useT("workflowOrchestration");
  const labels: Record<string, string> = { unconfirmed:c.unconfirmed, active:c.active, paused:c.paused, completed:c.completed, waiting:c.waiting, ready:c.ready, running:c.running, review:c.review, accepted:c.accepted, blocked:c.blocked, retired:c.retired, released:c.released };
  let label = labels[state] ?? c.unknown;
  if (state === "running" && !node?.runId && node?.allowedActions?.includes("accept")) label = t($=>$.progress.acceptAvailable);
  if (state === "running" && node?.runStatus === "queued") label = t($ => $.progress.queued);
  if (state === "running" && node?.runStatus === "dispatched") label = t($ => $.progress.dispatched);
  if (state === "running" && node?.runStatus === "waiting_local_directory") label = t($ => $.progress.directory);
  const progress = deliveryProgress(node, fact);
  if (progress === "awaiting_delivery") label = t($ => $.progress.deliveryRequired);
  if (progress === "primary_completed") label = t($ => $.progress.primaryCompleted);
  if (progress === "contributors") label = t($ => $.progress.contributorsActive);
  if (state === "released" && node?.allowedActions?.includes("accept")) label = t($ => $.progress.manualReview);
  if (state === "released" && node?.dependencyAccepted) label = t($ => $.progress.manualDone);
  if (node?.statusDisposition === "deferred") label = t($ => $.progress.deferred);
  if (node?.statusDisposition === "accepted_preserved") label = t($ => $.progress.preserved);
  const Icon = node?.statusDisposition === "deferred" || state === "review" || state === "blocked" ? AlertCircle
    : state === "accepted" || state === "completed" ? CheckCircle2 : state === "running" || state === "active" ? CircleDot : Clock3;
  return <span className={cn("inline-flex max-w-full flex-wrap items-center gap-1 rounded-md bg-muted px-2 py-0.5 text-caption font-medium tabular-nums text-muted-foreground",
    (state === "review" || state === "running") && "bg-brand/10 text-brand",
    (state === "accepted" || state === "completed") && "bg-success/10 text-success",
    (state === "blocked" || node?.statusDisposition === "deferred") && "bg-warning/10 text-warning")}>
    <Icon aria-hidden="true" className="size-3"/><span>{label}</span>{round ? ` · ${c.round} ${round}` : ""}
  </span>;
}

function ContinueAcceptance({ wsId, referenceId, issueId, status, node, issueRevision, evidence, onAccepted }: { onAccepted?: () => void; wsId: string; referenceId: string; issueId: string; status: string; node: WorkflowExecution["nodes"][number]; issueRevision?: number; evidence?: WorkflowAcceptanceEvidence }) {
  const { t } = useT("workflowOrchestration");
  const qc = useQueryClient();
  const update = useUpdateIssue();
  const errorMessage = useWorkflowErrorMessage();
  const submit = () => update.mutate({
    id: issueId, status, workflow_status_intent: "advance", workflow_document_id: referenceId, workflow_node_id:node.nodeId, workflow_node_round: node.round, workflow_dispatch_epoch: node.dispatchEpoch, workflow_issue_revision: issueRevision,
    ...(evidence ? { acceptance_evidence: evidence } : {}),
  }, { onSuccess: onAccepted, onSettled: () => { void qc.invalidateQueries({ queryKey: workflowKeys.all(wsId) }); } });
  return <>
    <Button type="button" size="sm" disabled={update.isPending} onClick={submit}>{t($ => $.progress.advance)}</Button>
    {update.isError && <span role="alert">{errorMessage(update.error) ?? t($ => $.execution.failed)}</span>}
  </>;
}
function useExecutionAction(wsId: string, referenceId: string, onAccepted?: () => void) {
  const qc = useQueryClient();
  const c = useExecutionCopy();
  const mutation = useMutation({
    mutationFn: ({ action, input }: { action: WorkflowExecutionAction; input: WorkflowExecutionInput }) => workflowApi.executionAction(referenceId, action, input),
    onSuccess: (data, {action}) => {
      if (action === "accept") onAccepted?.();
      qc.setQueryData(workflowKeys.execution(wsId, referenceId), data);
    },
    onSettled: () => { void qc.invalidateQueries({ queryKey: workflowKeys.all(wsId) }); },
  });
  const code = workflowFailure(mutation.error).error ?? "";
  const message = mutation.isError ? executionMessage(code, c) ?? (/conflict|revision|stale|changed/.test(code) ? c.conflict : c.failed) : "";
  return { ...mutation, message, waiting: code === "workflow_plan_update_pending" };
}
export function WorkflowExecutionControls({ wsId, referenceId, execution, isPending, isError, onRetry, readOnly, dirty, allowConfirm = false, allowRecovery = !readOnly, nodeActionIssueId }: {
  wsId: string; referenceId: string; execution?: WorkflowExecution; isPending: boolean; isError: boolean;
  onRetry: () => void; readOnly: boolean; dirty: boolean; allowConfirm?: boolean; allowRecovery?: boolean; nodeActionIssueId?: string;
}) {
  const c = useExecutionCopy();
  const action = useExecutionAction(wsId, referenceId);
  const [stopRun, setStopRun] = useState<WorkflowWaitingRun>();
  if (isPending) return <p role="status" className="px-4 py-1 text-caption text-muted-foreground">{c.loading}</p>;
  if (isError || !execution) return <div className="flex flex-wrap items-center gap-2 px-4 py-1 text-caption text-destructive" role="alert">{c.unavailable}<Button size="xs" variant="ghost" onClick={onRetry}><RefreshCw className="size-3.5" />{c.refresh}</Button></div>;
  const run = (name: WorkflowExecutionAction) => action.mutate({ action:name, input:name === "confirm" ? {planHash:execution.planHash} : {version:execution.version} });
  const planChanged = execution.planChanged;
  const initialConfirmation = execution.state === "unconfirmed";
  const waitingForRuns = execution.planUpdatePending || execution.blocker === "workflow_plan_update_pending";
  const canAuthorize = allowRecovery && execution.allowedActions?.includes("authorize");
  const canRetryCoordination = allowRecovery && (!execution.allowedActions || execution.allowedActions.includes("reconcile"));
  const ownNodeId = execution.nodes.find((node)=>node.issueId === nodeActionIssueId)?.nodeId;
  const canConfirmStop = (run:WorkflowWaitingRun) => canRetryCoordination && (!readOnly || (!!ownNodeId && run.nodeId === ownNodeId));
  const stopStillWaiting = !!stopRun && execution.waitingRuns.some((run)=>run.taskId === stopRun.taskId && run.dispatchedAt === stopRun.dispatchedAt && run.canConfirmStopped && canConfirmStop(run));
  const pendingBlocker = waitingForRuns && ["workflow_plan_update_pending", "workflow_plan_changed"].includes(execution.blocker);
  return <div className="space-y-1 border-b border-surface-border px-4 py-2">
    <div className="flex flex-wrap items-center gap-2">
      <ExecutionBadge state={execution.state} />
      {!readOnly && <>
        {initialConfirmation && (!execution.allowedActions || execution.allowedActions.includes("confirm")) && allowConfirm && <Button type="button" variant="default" size="sm" disabled={dirty || action.isPending} onClick={() => run("confirm")}>{c.confirm}</Button>}
        {(execution.allowedActions ? execution.allowedActions.includes("pause") : execution.state === "active") && <Button type="button" variant="ghost" size="xs" disabled={dirty || action.isPending} onClick={() => run("pause")}><Pause className="size-3.5" />{c.pause}</Button>}
        {(execution.allowedActions ? execution.allowedActions.includes("resume") : execution.state === "paused") && <Button type="button" variant="secondary" size="xs" disabled={dirty || action.isPending} onClick={() => run("resume")}><Play className="size-3.5" />{c.resume}</Button>}
      </>}
      {canAuthorize && <Button type="button" variant="secondary" size="sm" disabled={action.isPending} onClick={() => action.mutate({action:"confirm",input:{planHash:execution.planHash,authorizeExecution:true}})}>{c.authorize}</Button>}
      <Button type="button" variant="ghost" size="icon-xs" aria-label={c.refresh} disabled={action.isPending} onClick={onRetry}><RefreshCw className="size-3.5" /></Button>
      {action.isPending && <span role="status" className="flex items-center gap-1 text-caption"><Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />{c.pending}</span>}
    </div>
    {!readOnly && execution.state === "active" && <p className="text-caption text-muted-foreground">{c.pauseHint}</p>}
    {canAuthorize && <p className="text-caption text-muted-foreground">{c.authorizeHint}</p>}
    {dirty && !readOnly && <p className="text-caption text-muted-foreground">{c.draftHint}</p>}
    {planChanged && !waitingForRuns && <p className="text-caption text-warning">{c.planChanged}</p>}
    {waitingForRuns && <div className="flex flex-wrap items-center gap-2"><p role="status" className="text-caption text-muted-foreground">{c.planUpdatePending}</p>{canRetryCoordination && <Button type="button" size="xs" variant="ghost" disabled={action.isPending} onClick={() => run("reconcile")}>{c.retryCoordination}</Button>}</div>}
    {waitingForRuns && execution.waitingRuns.length > 0 && <WorkflowWaitingRuns runs={execution.waitingRuns} pending={action.isPending} canConfirm={canConfirmStop} onConfirm={run=>{action.reset();setStopRun(run);}} />}
    {execution.blocker && !pendingBlocker && (!planChanged || execution.blocker !== "workflow_plan_changed") && <div role="alert" className="flex flex-wrap items-center gap-2 text-caption text-destructive">
      <span>{executionMessage(execution.blocker, c) ?? c.genericBlocker}</span>
      {!waitingForRuns && canRetryCoordination && <><Button type="button" size="xs" variant="ghost" disabled={dirty || action.isPending} onClick={() => run("reconcile")}>{c.retryCoordination}</Button><span className="basis-full text-muted-foreground">{c.retryCoordinationHint}</span></>}
    </div>}
    <StopConfirmation run={stopRun} pending={action.isPending} allowed={stopStillWaiting} error={action.message} onClose={()=>setStopRun(undefined)} onConfirm={()=>{if(stopRun?.dispatchedAt)action.mutate({action:"reconcile",input:{version:execution.version,confirmedStops:[{taskId:stopRun.taskId,dispatchedAt:stopRun.dispatchedAt}]}},{onSuccess:()=>setStopRun(undefined)});}} />
    {action.message && !(action.waiting && waitingForRuns) && <p role={action.waiting ? "status" : "alert"} className={`text-caption ${action.waiting ? "text-muted-foreground" : "text-destructive"}`}>{action.message}</p>}
  </div>;
}
export type WorkflowReworkDraft = { targetId?: string; targetIssueId?: string | null; amendment?: boolean; nodeOnly?: boolean; reason: string; round: number; dispatchEpoch?: number; issueRevision?: number };

function ReworkFeedback({ node, execution }: { node: WorkflowExecution["nodes"][number]; execution: WorkflowExecution }) {
  const { t } = useT("workflowOrchestration");
  const queued = node.pendingReworkRequests?.length;
  if (!queued && !node.reworkPendingDelivery && !(node.state === "review" && node.reworkRequests.length)) return null;
  let message = t($=>$.progress.reworkAwaitDelivery);
  if (queued) {
    message = execution.waitingRuns.some(run => run.nodeId === node.nodeId)
      ? t($=>$.progress.reworkAwaitStop) : t($=>$.progress.reworkQueued);
  } else if (node.state === "review" && !node.reworkPendingDelivery) {
    message = t($=>$.progress.reworkReviewReady);
  } else if (node.runStatus === "running") {
    message = t($=>$.progress.reworkRunStarted);
  } else if (node.runStatus === "waiting_local_directory") {
    message = t($=>$.progress.directory);
  } else if (node.runStatus === "queued" || node.runStatus === "dispatched") {
    message = node.runStatus === "queued" ? t($=>$.progress.queued) : t($=>$.progress.dispatched);
  } else if (node.state === "blocked") {
    message = t($=>$.progress.reworkCheckRun);
  }
  return <p role="status" data-testid="workflow-rework-feedback" className="text-caption font-medium text-foreground">{message}</p>;
}

const reworkReasonLimit = 2000;

function ReworkOption({ icon: Icon, name, selected, onSelect, children }: {
  icon: LucideIcon;
  name: string;
  selected: boolean;
  onSelect: () => void;
  children: ReactNode;
}) {
  return (
    <label className={cn(
      "flex min-h-11 min-w-0 cursor-pointer items-center gap-2.5 rounded-lg border px-3 py-2 text-label font-medium transition-colors",
      "has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-brand/40 has-[:disabled]:cursor-default",
      selected ? "border-brand/60 bg-brand/5 text-brand hover:bg-brand/10" :
        "border-surface-border bg-surface hover:border-foreground/25 hover:bg-muted/40",
    )}>
      <Icon aria-hidden="true" className={cn("size-4 shrink-0", !selected && "text-muted-foreground")}/>
      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{children}</span>
      <input type="radio" className="size-3.5 shrink-0 cursor-pointer accent-brand disabled:cursor-default"
        name={name} checked={selected} onChange={onSelect}/>
    </label>
  );
}

export function WorkflowNodeExecutionControls({ wsId, referenceId, execution, nodeId, disabled, nodeScoped = false, reworkDraft, onReworkDraftChange, onAccepted, nextTitle, reviewUpdate, evidence, graph, onSupplement, supplementOpen, compact = false, decisionBasis }: {
  wsId: string; referenceId: string; execution: WorkflowExecution; nodeId: string; disabled: boolean; nodeScoped?: boolean;
  reworkDraft?: WorkflowReworkDraft; onReworkDraftChange?: (draft?: WorkflowReworkDraft) => void;
  onAccepted?: () => void;
  nextTitle?: string;
  reviewUpdate?: ReactNode;
  evidence?: WorkflowAcceptanceEvidence;
  graph?: WorkflowGraph;
  onSupplement?: () => void;
  supplementOpen?: boolean;
  compact?: boolean;
  decisionBasis?: ReactNode;
}) {
  const c = useExecutionCopy();
  const { t } = useT("workflowOrchestration");
  const action = useExecutionAction(wsId, referenceId, onAccepted);
  const [takeoverRequested, setTakeoverRequested] = useState(false);
  const [editing, setEditing] = useState(reworkDraft);
  const scopeConfig = useQuery({
    ...workflowConfigOptions(wsId),
    enabled: !!graph && !!editing && !editing.amendment,
  });
  const radioName = useId();
  const sendingRework = useRef(false);
  const node = execution.nodes.find((item) => item.nodeId === nodeId);
  if (!node) return null;
  const fact = execution.issueFacts.find(item => item.id === node.issueId);
  const progress = deliveryProgress(node, fact);
  const canReworkNode = (item: typeof node) =>
    item.allowedActions?.includes("rework") ?? ["review", "accepted", "blocked"].includes(item.state);
  const canRework = canReworkNode(node);
  const reason = editing?.reason ?? "";
  const targetId = editing?.targetId ?? nodeId;
  const target = execution.nodes.find(item => item.nodeId === targetId);
  const targetTitle = graph?.nodes.find(item => item.id === targetId)?.title;
  const addingRework = !!editing?.amendment || (targetId === nodeId && followsRework(node));
  const nodeOnly = !addingRework && targetId === nodeId && editing?.nodeOnly === true;
  const scopeRelevant = nodeOnly || graph?.edges.some(edge => edge.kind === "dependency" && edge.source === nodeId);
  const scopeLoading = !addingRework && scopeRelevant && scopeConfig.isPending;
  const canChooseScope = scopeRelevant && scopeConfig.data?.supports_node_only_rework === true;
  const upstream = new Set(graph?.edges.flatMap(edge => {
    if (edge.kind === "feedback" && edge.source === nodeId) return [edge.target];
    if (edge.kind === "dependency" && edge.target === nodeId) return [edge.source];
    return [];
  }));
  const alternatives = graph?.nodes.flatMap(def => {
    if (!upstream.has(def.id)) return [];
    const item = execution.nodes.find(n => n.nodeId === def.id);
    if (!item?.issueId || !canReworkNode(item) || followsRework(item)) return [];
    const identifier = execution.issueFacts.find(f => f.id === item.issueId)?.identifier;
    return [{ node: item, title: def.title, identifier }];
  }) ?? [];
  const hasTarget = target && (targetId === nodeId || alternatives.some(item => item.node.nodeId === targetId));
  const reworkContextChanged = editing && (!target || editing.round !== target.round || (nodeOnly && !scopeLoading && !canChooseScope) ||
    (editing.targetIssueId && target.issueId !== editing.targetIssueId) || !hasTarget || !canReworkNode(target));
  const setDraft = (draft?: WorkflowReworkDraft) => {
    setEditing(draft);
    onReworkDraftChange?.(draft);
  };
  const chooseTarget = (item: typeof node, only = false) => {
    setDraft({ reason, targetId: item.nodeId, targetIssueId: item.issueId, nodeOnly: only,
      round: item.round, dispatchEpoch: item.dispatchEpoch, amendment: followsRework(item),
      issueRevision: execution.issueFacts.find(f => f.id === item.issueId)?.revision });
  };
  const updateReason = (text: string) => {
    if (editing) setDraft({ ...editing, reason: text });
  };
  const deliveries = new Map(node.reworkDeliveries?.map(({ reason, status }) => [reason, status]));
  const currentRequests = [...new Set([...(node.pendingReworkRequests ?? []), ...node.reworkRequests, ...deliveries.keys()])];
  const requestList = <ul aria-live="polite" className="list-disc space-y-1 ps-4 text-label leading-5 marker:text-muted-foreground">
    {currentRequests.map(request => {
      const status = deliveries.get(request);
      return <li key={request} className="whitespace-pre-wrap break-words">
        {request}
        {status && <span className={cn("ms-2 inline-block", (status === "failed" || status === "not_delivered") && "text-warning")}>
          {" "}{t($ => $.reworkDelivery[status])}
        </span>}
      </li>;
    })}
  </ul>;
  const alreadyRequested = addingRework && currentRequests.some(item => item.trim() === reason.trim());
  const submitRework = async () => {
    if (sendingRework.current || !editing || scopeLoading || reworkContextChanged || !reason.trim() || alreadyRequested) return;
    sendingRework.current = true;
    try {
      const observedDownstreamIds = graph && !addingRework && !nodeOnly
        ? previewRework(graph, targetId).downstream.map(item => item.id)
        : undefined;
      const result = await action.mutateAsync({action:"rework",input:{
        observedDownstreamIds,
        amendment: addingRework || undefined,
        nodeOnly: nodeOnly || undefined,
        version:execution.version,nodeId:targetId,round:editing.round,dispatchEpoch:editing.dispatchEpoch,issueRevision:editing.issueRevision,reason:reason.trim(),
      }});
      if (result.reworkScopeReduced) toast.info(t($ => $.impact.scopeReduced));
      setDraft();
    } catch {
      // The mutation exposes failures in this card; keep the reason for retry.
    } finally {
      sendingRework.current = false;
    }
  };
  const reasons: Record<string, string> = {
    workflow_waiting_for_predecessor:c.waiting, workflow_inputs_stale:c.staleInputs, workflow_plan_changed:c.planChanged,
    workflow_issue_missing:c.missingIssue, workflow_run_failed:c.failedRun, workflow_issue_cancelled:c.cancelledIssue,
    workflow_human_confirmation_required:c.review, workflow_acceptance_required:c.review, workflow_accepted_result_changed:c.changedResult,
    workflow_takeover_pending:c.takeoverPending, workflow_waiting_for_issue_update:progress === "awaiting_delivery" ? t($ => $.progress.awaitingDelivery) : "",
    workflow_run_missing:t($ => $.progress.noRun),
    workflow_manually_released:"", workflow_node_retired:c.retired, workflow_rework_pending:c.reworkPending, workflow_execution_unsettled:c.unsettled,
    workflow_acceptance_pending:execution.state === "paused" ? c.acceptancePaused : t($=>$.progress.acceptProcessing),
    workflow_plan_update_pending:c.planUpdatePending,
  };
  return <div className={cn("flex min-w-0 flex-col gap-2", compact ? "flex-1" : "rounded-xl border border-surface-border p-3")}>
    {!compact && <ExecutionBadge state={node.state} round={node.round} node={node} fact={fact} />}
    {(decisionBasis || node.reason || currentRequests.length > 0 || addingRework) && <div
      data-testid={compact ? "workflow-decision-brief" : undefined}
      className={cn("min-w-0 space-y-1.5 [overflow-wrap:anywhere]", compact && "max-h-[320px] overflow-y-auto overscroll-contain",
        compact && !nodeScoped && "mb-auto space-y-0.5 [&_summary]:min-h-6", nodeScoped && "py-0.5")}>
      {decisionBasis}
      <ReworkFeedback node={node} execution={execution}/>
    {node.reason && reasons[node.reason] !== "" && !["workflow_acceptance_required", "workflow_human_confirmation_required", "workflow_waiting_for_predecessor"].includes(node.reason) && <p className="text-caption text-muted-foreground">{reasons[node.reason] ?? c.genericBlocker}</p>}
    {!disabled && execution.allowedActions?.includes("reconcile") && (node.reason === "workflow_run_missing" || progress === "awaiting_delivery") && <div className="space-y-1">
      <Button type="button" size="xs" variant="outline" disabled={action.isPending} onClick={() => action.mutate({action:"reconcile",input:{version:execution.version}})}>{c.retryCoordination}</Button>
      <p className="text-caption text-muted-foreground">{c.retryCoordinationHint}</p>
    </div>}
    {currentRequests.length > 0 && (compact
      ? <WorkflowDetails icon={History} open={deliveries.size > 0 || undefined}
          label={`${c.reworkRequests} (${currentRequests.length})`}>{requestList}</WorkflowDetails>
      : <section aria-label={c.reworkRequests} className="space-y-1"><h4 className="text-caption font-medium">{c.reworkRequests}</h4>{requestList}</section>)}
    </div>}
    {!disabled && ["active", "paused", "completed"].includes(execution.state) && <>
      {(!editing || reworkContextChanged) && <div data-testid={compact ? "workflow-decision-actions" : undefined} className={cn("flex min-w-0 flex-wrap items-center gap-1.5 empty:hidden", compact && "justify-end",
        nodeScoped && "border-t border-surface-border pt-2.5")}>
        {!nodeScoped && (["takeover", "retry"] as const).filter((name) => node.allowedActions?.includes(name)).map((name) => <Button key={name} title={name === "takeover" ? c.takeoverHint : c.retryHint} type="button" variant="outline" size="sm" disabled={action.isPending} onClick={() => name === "takeover" ? setTakeoverRequested(true) : action.mutate({ action:name, input:{version:execution.version,nodeId,round:node.round,dispatchEpoch:node.dispatchEpoch} })}>{c[name]}</Button>)}
        {onSupplement && <Button type="button" variant="ghost" size="sm" className="max-w-full text-muted-foreground"
          aria-expanded={!!supplementOpen} onClick={onSupplement}>
          <MessageSquarePlus aria-hidden="true"/>{t($=>$.progress.addNote)}
        </Button>}
        {canRework && <Button type="button" variant="outline" size="sm" className="max-w-full"
          disabled={action.isPending} onClick={()=>chooseTarget(node)}>
          <Undo2 aria-hidden="true"/>{addingRework ? t($=>$.progress.addRework) : c.rework}
        </Button>}
        {reviewUpdate ?? (node.statusDisposition === "deferred" ? node.allowedActions?.includes("advance") && fact && <ContinueAcceptance wsId={wsId} referenceId={referenceId} issueId={fact.id} status={fact.status} node={node} issueRevision={fact.revision} evidence={evidence} onAccepted={onAccepted}/> :
          (node.allowedActions ? node.allowedActions.includes("accept") : node.state === "review") && <Button type="button" variant={compact ? "default" : "secondary"} size="sm" className="max-w-full" aria-description={nextTitle ? t($ => $.progress.continueTo, {name: nextTitle}) : undefined} disabled={action.isPending || fact?.revision === undefined} onClick={() => action.mutate({action:"accept", input:{version:execution.version,nodeId,round:node.round,dispatchEpoch:node.dispatchEpoch,issueRevision:fact?.revision,...(evidence ? {acceptanceEvidence:evidence} : {})}})}>{compact && <Check aria-hidden="true"/>}{c.accept}{nextTitle && <span aria-hidden="true" className="max-w-32 truncate">→ {nextTitle}</span>}</Button>)}
      </div>}
      {editing && <div className="@container/rework min-w-0 space-y-3 border-t border-surface-border pt-3">
        {scopeLoading && <p className="text-caption text-muted-foreground" role="status">{c.loading}</p>}
        {!addingRework && scopeRelevant && scopeConfig.isError && <WorkflowRefreshNotice failed onRetry={() => {void scopeConfig.refetch();}}/>}
        {!addingRework && (canChooseScope || alternatives.length > 0) && <fieldset className="min-w-0" disabled={action.isPending}>
          <legend className="mb-2 text-label font-medium">{canChooseScope ? t($ => $.impact.scope) : t($ => $.impact.chooseTarget)}</legend>
          <div className="grid grid-cols-1 gap-2 @min-[32rem]/rework:grid-cols-2">
            <ReworkOption name={radioName} icon={GitFork} selected={targetId === nodeId && !nodeOnly} onSelect={() => chooseTarget(node)}>
              {canChooseScope ? t($ => $.impact.withDownstream) : t($ => $.impact.redoHere, {name: graph?.nodes.find(n => n.id === nodeId)?.title ?? nodeId})}
            </ReworkOption>
            {canChooseScope && <ReworkOption name={radioName} icon={Focus} selected={nodeOnly} onSelect={() => chooseTarget(node, true)}>
              {t($ => $.impact.nodeOnly)}
            </ReworkOption>}
            {alternatives.map(item => <ReworkOption key={item.node.nodeId} name={radioName} icon={CornerUpLeft}
              selected={targetId === item.node.nodeId} onSelect={() => chooseTarget(item.node)}>
              {t($ => $.impact.returnForChanges, {name: item.title})}
              {item.identifier && <span className="font-normal text-muted-foreground"> · {item.identifier}</span>}
            </ReworkOption>)}
          </div>
        </fieldset>}
        {addingRework && !followsRework(node) ? <p role="status" className="text-caption text-warning">{t($=>$.progress.lateAmendment)}</p> :
        graph && hasTarget && <ReworkScope graph={graph} execution={execution} nodeId={targetId} amendment={addingRework} nodeOnly={nodeOnly} interactive/>}
        {reworkContextChanged && <p role="status" className="text-caption text-muted-foreground">{c.reworkContextChanged}</p>}
        <label className="block min-w-0 space-y-1.5 text-label">
          <span className="flex items-baseline justify-between gap-2 font-medium">
            {c.reason}
            <span aria-hidden="true" className="shrink-0 text-caption font-normal tabular-nums text-muted-foreground">{reason.length} / {reworkReasonLimit}</span>
          </span>
          <Textarea value={reason} onChange={(event) => updateReason(event.target.value)} rows={3} maxLength={reworkReasonLimit}
            className="min-h-20 max-h-56 resize-y overflow-y-auto bg-background leading-relaxed focus-visible:border-brand/70 focus-visible:ring-2 focus-visible:ring-brand/15"
            disabled={action.isPending}/>
        </label>
        {!addingRework && !graph && <p className="text-caption text-muted-foreground">{c.reworkHint}</p>}
        {alreadyRequested && <p role="status" className="text-caption text-muted-foreground">{t($=>$.progress.reworkAlreadyRecorded)}</p>}
        <div className="flex min-w-0 flex-wrap items-center justify-end gap-x-3 gap-y-2">
          {node.issueId && <WorkflowIssueCitations issueId={node.issueId} remaining={reworkReasonLimit - reason.length - (reason ? 2 : 0)}
            onCite={citation=>updateReason(reason ? reason + "\n\n" + citation : citation)}/>}
          <div className="ms-auto flex min-w-0 max-w-full items-center gap-2">
            <Button type="button" variant="ghost" size="sm" disabled={action.isPending} onClick={() => setDraft()}>{c.cancel}</Button>
            <Button type="button" size="sm" className="min-w-0" disabled={scopeLoading || !!reworkContextChanged || !reason.trim() || alreadyRequested || action.isPending}
              onClick={()=>{void submitRework();}}>
              <span className="truncate">{addingRework ? t($=>$.progress.saveRework) : targetId !== nodeId && targetTitle ? t($ => $.impact.returnForChanges, {name:targetTitle}) : c.submit}</span>
            </Button>
          </div>
        </div>
      </div>}
    </>}
    {!nodeScoped && <TakeoverConfirmation open={takeoverRequested} pending={action.isPending} allowed={!disabled && !!node.allowedActions?.includes("takeover")} onOpenChange={setTakeoverRequested} onConfirm={() => {setTakeoverRequested(false); action.mutate({action:"takeover", input:{version:execution.version,nodeId,round:node.round,dispatchEpoch:node.dispatchEpoch}});}} />}
    {action.isPending && <p role="status" className="text-caption">{c.pending}</p>}
    {action.message && <p role={action.waiting ? "status" : "alert"} className={`text-caption ${action.waiting ? "text-muted-foreground" : "text-destructive"}`}>{action.message}</p>}
  </div>;
}

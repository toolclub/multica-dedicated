"use client";
import { prefersReducedMotion } from "@multica/core/appearance";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { lazy, Suspense, memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  ReactFlow,
  Background,
  Controls,
  Handle,
  Position,
  MarkerType,
  type Node,
  type NodeProps,
  type ReactFlowInstance,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import {
  MessageSquare,
  Pencil,
  Plus,
  Undo2,
  Redo2,
  LayoutGrid,
  Scan,
  Trash2,
  Copy,
  AlertCircle,
  UserRound,
  GitBranch,
  Maximize2,
  Minimize2,
} from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import { canAssignAgentToIssue } from "@multica/core/permissions";
import { LinkedIssueSummary, WorkflowChildIssueLink, type WorkflowIssueBatch } from "./linked-issue-summary";
import { ExecutionBadge, WorkflowNodeExecutionControls, useExecutionCopy, type WorkflowReworkDraft } from "./execution-controls";
import { LinkedIssuePicker } from "./linked-issue-picker";
import { ActorAvatar } from "../../common/actor-avatar";
import { AssigneePicker } from "../../issues/components/pickers/assignee-picker";
import { useQuery } from "@tanstack/react-query";
import {
  agentListOptions,
  memberListOptions,
  squadListOptions,
} from "@multica/core/workspace/queries";
import {
  findWorkflowMika,
  layoutGraph,
  validateGraph,
  type TemplatePanelOptions,
  type WorkflowDocument,
  type WorkflowProblem,
  type WorkflowGraph,
  type WorkflowNode,
  type WorkflowExecution,
} from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useTheme } from "@multica/ui/components/common/theme-provider";
import { AlertDialog, AlertDialogContent, AlertDialogHeader, AlertDialogTitle, AlertDialogDescription, AlertDialogFooter, AlertDialogCancel, AlertDialogAction } from "@multica/ui/components/ui/alert-dialog";
import { cn } from "@multica/ui/lib/utils";
import type { CanvasHistoryControls } from "./use-workflow-edit-history";
import { useWorkflowCopy, problemText } from "./copy";
import { JoinSummary, WorkflowNodeProgress } from "./node-progress";
import { useDecisionCards } from "./use-decision-cards";
import { isCurrentStep } from "./node-progress-state";
import { useT } from "../../i18n";

const WorkflowPanelChat = lazy(() => import("./workflow-panel-chat"));

type CanvasNode = Node<
  {
    currentIssue: boolean;
    currentIssueLabel: string;
    wsId: string;
    node: WorkflowNode;
    invalid: boolean;
    label: string;
    missing: string;
    assigneeLabel: string;
    issueBatch?: WorkflowIssueBatch;
    executionNode?: WorkflowExecution["nodes"][number];
    issueId?:string;
    progressView: boolean;
  },
  "workflow"
>;
function executionIssueLinkUnavailable(node?:WorkflowExecution["nodes"][number]) {
  return !!node && !node.issueId && ["accepted", "retired", "released"].includes(node.state);
}
function ReferenceNode({ data, selected }: NodeProps<CanvasNode>) {
  const issue = data.issueId ? data.issueBatch?.factsById?.get(data.issueId) : undefined;
  return (
    <div
      className={cn(
        "w-56 rounded-xl border bg-surface shadow-surface",
        selected ? "border-brand ring-2 ring-ring/20" : "border-surface-border",
        data.progressView && ["running", "review"].includes(data.executionNode?.state ?? "") && "border-brand bg-brand/5",
        data.progressView && data.executionNode?.state === "blocked" && "border-warning",
        data.invalid && "border-destructive",
      )}
    >
      <Handle
        type="target"
        position={Position.Left}
        className="!size-3 !bg-brand"
      />
      <div className="flex items-start gap-2 px-3 pt-3">
        <GitBranch className="mt-0.5 size-4 shrink-0 text-brand" />
        <span className="min-w-0 flex-1 line-clamp-2 break-words text-body-sm font-semibold">
          {data.node.title || data.label}
        </span>
        {data.invalid && (
          <AlertCircle
            aria-label={data.missing}
            className="size-4 shrink-0 text-destructive"
          />
        )}
      </div>
      <div className="space-y-2 p-3">
        {data.currentIssue && (
          <span className="inline-flex rounded-sm bg-brand/10 px-2 py-0.5 text-caption font-medium text-brand">
            {data.currentIssueLabel}
          </span>
        )}
        {!data.progressView && <p className="line-clamp-2 text-caption text-muted-foreground">
          {data.node.description || data.missing}
        </p>}
        <div className="flex items-center gap-1.5 text-caption">
          {data.node.assignee ? (
            <ActorAvatar
              actorType={data.node.assignee.type}
              actorId={data.node.assignee.id}
              name={data.assigneeLabel}
              size="xs"
              profileLink={false}
            />
          ) : (
            <UserRound className="size-3.5" />
          )}
          <span className="truncate">
            {data.assigneeLabel}
          </span>
        </div>
        {data.executionNode && <ExecutionBadge state={data.executionNode.state} round={data.executionNode.round} node={data.executionNode}
          fact={issue} />}
        {data.progressView && issue && <WorkflowChildIssueLink issue={issue}/>}
        {!data.progressView && <LinkedIssueSummary wsId={data.wsId} issueId={data.issueId} batch={data.issueBatch} linkUnavailable={executionIssueLinkUnavailable(data.executionNode)} />}
      </div>
      <Handle
        type="source"
        position={Position.Right}
        className="!size-3 !bg-brand"
      />
    </div>
  );
}
const nodeTypes = { workflow: memo(ReferenceNode, (previous, next) =>
  previous.selected === next.selected && Object.keys(previous.data).every((key) =>
    previous.data[key as keyof typeof previous.data] === next.data[key as keyof typeof next.data],
  ),
) };
const selectClass =
  "h-9 w-full rounded-md border border-input bg-background px-2 text-body-sm focus:outline-none focus:ring-2 focus:ring-ring";
const overviewOptions = (count: number, template = false) => ({
  padding: 0.15,
  maxZoom: 1,
  ...(count <= 2 && !template ? { minZoom: 0.7 } : {}),
});
export type WorkflowFocus = { nodeId?: string; edgeId?: string };

export function WorkflowCanvas({
  wsId,
  graph,
  onChange,
  editHistory,
  readOnly = false,
  executionReadOnly = readOnly,
  requireAssignee = true,
  externalProblems = [],
  parentIssueId,
  highlightIssueId,
  nodeActionIssueId,
  expanded = false,
  onToggleExpanded,
  referenceId,
  execution,
  issueBatch,
  coordinationDisabled = false,
  progressView = false,
  initialFocus,
  onEdit,
  panel,
  templatePanel,
  localEdits = false,
}: {
  wsId: string;
  graph: WorkflowGraph;
  onChange: (graph: WorkflowGraph, group?:string) => void;
  editHistory?: CanvasHistoryControls;
  readOnly?: boolean;
  executionReadOnly?: boolean;
  requireAssignee?: boolean;
  externalProblems?: WorkflowProblem[];
  parentIssueId?: string;
  highlightIssueId?: string;
  nodeActionIssueId?: string;
  expanded?: boolean;
  onToggleExpanded?: () => void;
  referenceId?: string;
  execution?: WorkflowExecution;
  issueBatch?: WorkflowIssueBatch;
  coordinationDisabled?: boolean;
  progressView?: boolean;
  initialFocus?: WorkflowFocus;
  onEdit?: (focus: WorkflowFocus) => void;
  panel?: WorkflowDocument;
  templatePanel?: TemplatePanelOptions;
  localEdits?: boolean;
}) {
  const c = useWorkflowCopy();
  const { t } = useT("workflowOrchestration");
  const executionCopy = useExecutionCopy();
  const { resolvedTheme } = useTheme();
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const memberQuery = useQuery(memberListOptions(wsId));
  const agentQuery = useQuery(agentListOptions(wsId));
  const { data: members = [] } = memberQuery;
  const { data: agents = [] } = agentQuery;
  const { data: squads = [] } = useQuery(squadListOptions(wsId));
  const context = {
    userId,
    role: members.find((m) => m.user_id === userId)?.role ?? null,
  };
  const hasPanel = !!(templatePanel || panel);
  const mika = (hasPanel || onEdit) && userId && agentQuery.isSuccess && memberQuery.isSuccess
    ? findWorkflowMika(agents, context) : undefined;
  // When Mika becomes available, offer the tab without replacing an open manual editor.
  const [showChat, setShowChat] = useState(() =>
    !localEdits && (!!mika || agentQuery.isPending || memberQuery.isPending));
  const chatActive = hasPanel && !!mika && showChat;
  const executionNodes = useMemo(() => new Map(execution?.nodes.map((item) => [item.nodeId,item])), [execution?.nodes]);
  const actionCards = useRef(new Map<string, HTMLDivElement>());
  const { decisionsFor, draftProps } = useDecisionCards(wsId, referenceId, execution);
  const decisions = progressView ? decisionsFor(graph) : [];
  const cardIds = new Set(decisions.map(def => def.id));
  const currentSteps = progressView && execution && ["active", "paused"].includes(execution.state)
    ? [...decisions, ...graph.nodes.filter(def => !cardIds.has(def.id) && isCurrentStep(executionNodes.get(def.id)))]
    : decisions;
  const selectExecutionNode = (id: string) => {
    setSelected(id || undefined);
    setSelectedEdge(undefined);
    requestAnimationFrame(() => actionCards.current.get(id)?.scrollIntoView?.({ block: "nearest" }));
  };
  const linkedIssueId = (node:WorkflowNode) => {
    const executed=executionNodes.get(node.id);
    return executed ? executed.issueId ?? undefined : node.issueId;
  };
  const [selected, setSelected] = useState<string | undefined>(
    () => initialFocus?.nodeId ??
      graph.nodes.find(
        (node) => linkedIssueId(node) === highlightIssueId && !!highlightIssueId,
      )?.id,
  );
  const highlighted = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!highlightIssueId || highlighted.current === highlightIssueId) return;
    const target=graph.nodes.find((node) => {
      const executed=executionNodes.get(node.id);
      return (executed ? executed.issueId : node.issueId) === highlightIssueId;
    });
    if (target) {setSelected(target.id);highlighted.current=highlightIssueId;}
  }, [highlightIssueId, graph.nodes, executionNodes]);
  const displayedDecision = decisions.find(def => def.id === selected) ?? decisions[0];
  const visibleDecisions = decisions.length > 2 && displayedDecision && !decisions.slice(0,2).some(def => def.id === displayedDecision.id)
    ? [decisions[0]!,displayedDecision] : decisions.slice(0,2);
  const [dragPositions, setDragPositions] = useState<Map<string, WorkflowNode["position"]>>();
  const [removeRequested, setRemoveRequested] = useState(false);
  const [selectedEdge, setSelectedEdge] = useState<string | undefined>(initialFocus?.edgeId);
  const [reworkDrafts, setReworkDrafts] = useState<Record<string, WorkflowReworkDraft>>({});
  const currentExecutionNode = execution?.nodes.find((item) => item.issueId === nodeActionIssueId);
  const retainedRework = currentExecutionNode ? reworkDrafts[currentExecutionNode.nodeId] : undefined;
  const scopedNodeId = currentExecutionNode?.nodeId;
  const selectedNodeRemoved = !!scopedNodeId && selected === scopedNodeId && !graph.nodes.some((item) => item.id === scopedNodeId);
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const flow = useRef<ReactFlowInstance<CanvasNode> | null>(null);
  const canvas = useRef<HTMLDivElement>(null);
  const templateMode = !!templatePanel;
  const previousViewport = useRef<ReturnType<ReactFlowInstance["getViewport"]> | undefined>(undefined);
  const wasExpanded = useRef(expanded);
  const expandButton = useRef<HTMLButtonElement>(null);
  const graphRef = useRef(graph);
  graphRef.current = graph;
  const fitGraph = useCallback(() => {
    void flow.current?.fitView(overviewOptions(graphRef.current.nodes.length, templateMode));
  }, [templateMode]);
  useLayoutEffect(() => {
    if (wasExpanded.current === expanded) return;
    wasExpanded.current = expanded;
    if (expanded) previousViewport.current = flow.current?.getViewport();
    // ResizeObserver updates React Flow's dimensions after the dialog moves
    // its mounted canvas. Fit the large view only once, then restore inline.
    let frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(() => {
        if (expanded) fitGraph();
        else {
          if (previousViewport.current) void flow.current?.setViewport(previousViewport.current);
          expandButton.current?.focus({ preventScroll: true });
        }
      });
    });
    return () => cancelAnimationFrame(frame);
  }, [expanded, fitGraph]);
  const locateNode = (id: string) => {
    selectExecutionNode(id);
    const target = graphRef.current.nodes.find(item => item.id === id);
    if (target) void flow.current?.setCenter(target.position.x + 112, target.position.y + 90, { zoom: 1, duration: prefersReducedMotion() ? 0 : 180 });
  };
  const nodeIds = graph.nodes.map((node) => node.id).join(",");
  useEffect(() => {
    const frame = requestAnimationFrame(fitGraph);
    return () => cancelAnimationFrame(frame);
  }, [nodeIds, fitGraph]);
  // The template editor switches from a split view to stacked panes on
  // narrow screens. React Flow retains its old pan offset across resizes.
  useEffect(() => {
    const pane = canvas.current;
    if (!templateMode || !pane || typeof ResizeObserver === "undefined") return;
    let width = pane.clientWidth;
    let frame = 0;
    const observer = new ResizeObserver(() => {
      if (!pane.clientWidth || pane.clientWidth === width) return;
      width = pane.clientWidth;
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(fitGraph);
    });
    observer.observe(pane);
    return () => { observer.disconnect(); cancelAnimationFrame(frame); };
  }, [templateMode, fitGraph]);
  // Start the inline map near the first actionable step. Never recenter
  // during polling, editing, or a user-initiated zoom.
  const firstStep = currentSteps[0]?.id;
  const positioned = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!progressView || expanded || !firstStep || !referenceId || graph.nodes.length < 7 ||
        selected || positioned.current === referenceId) return;
    const frame = requestAnimationFrame(() => {
      if (!flow.current) return;
      const ids = new Set([firstStep]);
      for (const edge of graphRef.current.edges) {
        if (edge.kind !== "dependency") continue;
        if (edge.target === firstStep) ids.add(edge.source);
        if (edge.source === firstStep) ids.add(edge.target);
      }
      positioned.current = referenceId;
      void flow.current.fitView({ nodes: [...ids].map(id => ({ id })), padding: 0.12, minZoom: 0.55, maxZoom: 1 });
    });
    return () => cancelAnimationFrame(frame);
  }, [progressView, expanded, firstStep, referenceId, graph.nodes.length, selected]);
  const update = (next: WorkflowGraph, group?: string) => {
    if (!readOnly) onChange(next,group);
  };
  const problems = useMemo(
    () => [...validateGraph(graph, { requireAssignee }), ...externalProblems],
    [graph, requireAssignee, externalProblems],
  );
  const badIds = useMemo(() => new Set(problems.map((p) => p.nodeId)), [problems]);
  const actorOptions = useMemo(() => [
    ...members.map((m) => ({
      type: "member",
      id: m.user_id,
      name: m.name || m.email,
      group: c.member,
    })),
    ...agents.filter((a) => !a.archived_at).map((a) => ({
      type: "agent",
      id: a.id,
      name: a.name,
      group: c.agent,
    })),
    ...squads
      .filter((s) => !s.archived_at)
      .map((s) => ({ type: "squad", id: s.id, name: s.name, group: c.squad })),
  ], [members, agents, squads, c.member, c.agent, c.squad]);
  const actorNames = useMemo(() => new Map(actorOptions.map((actor) => [`${actor.type}:${actor.id}`, actor.name])), [actorOptions]);
  const nodes: CanvasNode[] = useMemo(() => graph.nodes.map((n) => ({
    id: n.id,
    type: "workflow",
    position: dragPositions?.get(n.id) ?? n.position,
    selected: selected === n.id,
    data: {
      currentIssue: !!highlightIssueId && (executionNodes.has(n.id) ? executionNodes.get(n.id)?.issueId : n.issueId) === highlightIssueId,
      issueId:executionNodes.has(n.id) ? executionNodes.get(n.id)?.issueId ?? undefined : n.issueId,
      currentIssueLabel: c.currentIssueNode,
      wsId,
      node: n,
      progressView,
      invalid: badIds.has(n.id),
      label: c.node,
      missing: c.required,
      assigneeLabel: n.assignee ? actorNames.get(`${n.assignee.type}:${n.assignee.id}`) || (progressView && n.assignee.name) || c.missingActor : requireAssignee ? c.required : c.templateAssignee,
      issueBatch,
      executionNode: executionNodes.get(n.id),
    },
  })), [graph.nodes, selected, highlightIssueId, c, wsId, badIds, requireAssignee, issueBatch, executionNodes, dragPositions, actorNames, progressView]);
  const edges = useMemo(() => graph.edges.map((e) => ({
    ...e,
    type: "smoothstep",
    selected: selectedEdge === e.id,
    label: e.label || (e.kind === "feedback" ? c.feedback : undefined),
    markerEnd: { type: MarkerType.ArrowClosed },
    style: {
      stroke:
        e.kind === "feedback"
          ? "var(--color-warning)"
          : "var(--color-brand)",
      strokeWidth: selectedEdge === e.id ? 3 : 2,
      strokeDasharray: e.kind === "feedback" ? "6 4" : undefined,
    },
  })), [graph.edges, selectedEdge, c.feedback]);
  const node = graph.nodes.find((n) => n.id === selected);
  const edge = graph.edges.find((e) => e.id === selectedEdge);
  const applied = templatePanel ? graph : panel?.activeGraph;
  const appliedNode = applied?.nodes.find(n => n.id === selected);
  const appliedEdge = applied?.edges.find(e => e.id === selectedEdge);
  const target = (appliedNode ? appliedNode.title || c.node : undefined) || (appliedEdge ?
    [appliedEdge.source, appliedEdge.target].map(id => applied?.nodes.find(n => n.id === id)?.title || c.node).join(" → ") : undefined);
  const patchNode = (patch: Partial<WorkflowNode>, textField?:string) =>
    update({
      ...graph,
      nodes: graph.nodes.map((n) =>
        n.id === selected ? { ...n, ...patch } : n,
      ),
    }, textField ? `node:${selected}:${textField}` : undefined);
  const removeNode = () => {
    update({
      ...graph,
      nodes: graph.nodes.filter((n) => n.id !== selected),
      edges: graph.edges.filter(
        (e) => e.source !== selected && e.target !== selected,
      ),
    });
    setSelected(undefined);
  };
  const connect = (source: string, target: string) => {
    if (
      !source ||
      !target ||
      source === target ||
      !graph.nodes.some(node=>node.id===source) || !graph.nodes.some(node=>node.id===target) ||
      graph.edges.some((e) => e.source === source && e.target === target)
    )
      return;
    update({
      ...graph,
      edges: [
        ...graph.edges,
        { id: crypto.randomUUID(), source, target, kind: "dependency" },
      ],
    });
  };
  const addNode = () => {
    const id = crypto.randomUUID();
    update({
      ...graph,
      nodes: [
        ...graph.nodes,
        {
          id,
          title: "",
          description: "",
          assignee: null,
          position: {
            x: graph.nodes.length * 70 + 50,
            y: graph.nodes.length * 35 + 50,
          },
        },
      ],
    });
    setShowChat(false);
    setSelected(id);
    setSelectedEdge(undefined);
  };
  return (
    <div className={cn("@container/workflow flex min-h-0 flex-1 flex-col", hasPanel && "max-md:flex-none")}>
        {execution && decisions[0] && <JoinSummary execution={execution} graph={graph} nodeId={decisions[0].id}/>}
        {currentSteps.length > 0 && <div data-testid="workflow-current-steps" className="flex min-w-0 flex-wrap items-center gap-1 border-t border-surface-border px-3 py-1.5">
          <span className="text-caption font-medium">{t($ => $.progress.currentSteps)}</span>
          {currentSteps.slice(0, 2).map(def => {
            const state = executionNodes.get(def.id)!;
            const fact = state.issueId ? issueBatch?.factsById?.get(state.issueId) : undefined;
            const owner = fact?.assigneeId && fact.assigneeType ? {id:fact.assigneeId, type:fact.assigneeType} : def.assignee;
            const ownerName = owner ? actorNames.get(`${owner.type}:${owner.id}`) ?? (owner.id === def.assignee?.id ? def.assignee.name : undefined) : undefined;
            return <Button key={def.id} type="button" size="xs" variant="secondary" data-node-id={def.id} aria-pressed={selected === def.id}
              className="max-w-full gap-1" onClick={() => locateNode(def.id)}>
              <span className="max-w-44 truncate">{def.title}</span>
              {ownerName && <span className="max-w-24 truncate text-muted-foreground">· {ownerName}</span>}
              <ExecutionBadge state={state.state} node={state} fact={fact}/>
            </Button>;
          })}
          {currentSteps.length > 2 && <select aria-label={t($ => $.progress.moreCurrentSteps)} className="h-7 max-w-36 rounded-sm border border-input bg-background px-1 text-caption"
            value="" onChange={event=>{if(event.target.value)locateNode(event.target.value);}}>
            <option value="">{t($=>$.progress.moreCurrentSteps)} ({currentSteps.length-2})</option>
            {currentSteps.slice(2).map(def=><option value={def.id} key={def.id}>{def.title}</option>)}
          </select>}
        </div>}
      {decisions.length > 0 && execution && referenceId && <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,18rem),1fr))] gap-2 px-3 pb-2 has-[details[open]]:items-start has-[textarea]:items-start">
        {decisions.map(def => <div key={def.id} data-testid="workflow-decision-card" data-node-id={def.id} hidden={!visibleDecisions.some(item => item.id === def.id)}
          ref={element => {if (element) actionCards.current.set(def.id, element); else actionCards.current.delete(def.id);}}
          className={cn("min-w-0 rounded-lg border border-surface-border p-3 [&>section]:h-full", selected === def.id && "border-brand",
            visibleDecisions.some(item=>item.id===def.id) && displayedDecision?.id !== def.id && "hidden @min-[40rem]/workflow:block")}>
          <WorkflowNodeProgress {...draftProps(def.id)} previewEvidence={visibleDecisions.some(item => item.id === def.id)} wsId={wsId} referenceId={referenceId} graph={graph} node={def} execution={execution}
            disabled={coordinationDisabled} issueBatch={issueBatch}
            assigneeName={def.assignee ? actorNames.get(`${def.assignee.type}:${def.assignee.id}`) ?? def.assignee.name : undefined} />
        </div>)}
      </div>}
      <div className="flex shrink-0 flex-wrap items-center gap-1 border-y border-surface-border px-3 py-1.5">
        {!readOnly && (
          <>
            <Button size="sm" onClick={addNode}>
              <Plus className="size-4" />
              {c.add}
            </Button>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={c.undo}
              disabled={!editHistory?.canUndo}
              onClick={editHistory?.undo}
              aria-keyshortcuts="Control+Z Meta+Z"
            >
              <Undo2 className="size-4" />
            </Button>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={c.redo}
              disabled={!editHistory?.canRedo}
              onClick={editHistory?.redo}
              aria-keyshortcuts="Control+Shift+Z Meta+Shift+Z Control+Y"
            >
              <Redo2 className="size-4" />
            </Button>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => {
                const layout = layoutGraph(graph);
                if (layout.nodes.some((n,i)=>n.position.x !== graph.nodes[i]?.position.x || n.position.y !== graph.nodes[i]?.position.y)) update(layout);
                requestAnimationFrame(() => {
                  void flow.current?.fitView({ padding: 0.2 });
                });
              }}
            >
              <LayoutGrid className="size-4" />
              {c.layout}
            </Button>
          </>
        )}
        {graph.nodes.length > 0 && (
          <select
            aria-label={c.nodeDetails}
            className="h-8 max-w-48 rounded-md border border-input bg-background px-2 text-caption"
            value={selected ?? ""}
            onChange={(event) => locateNode(event.target.value)}
          >
            <option value="">{c.nodeDetails}</option>
            {graph.nodes.map((node) => (
              <option key={node.id} value={node.id}>
                {node.title || c.node}
              </option>
            ))}
          </select>
        )}
        <span className="ml-auto hidden text-caption text-muted-foreground lg:inline">
          {chatActive ? t($ => $.panel.select) : progressView ? t($ => $.progress.canvasHint) : readOnly ? c.readOnly : c.instructions}
        </span>
        {graph.nodes.length > 1 && (
          <Button variant="ghost" size="sm" onClick={fitGraph}>
            <Scan className="size-4" />
            {c.fitGraph}
          </Button>
        )}
        {onEdit && <Button type="button" size="sm" variant="outline" aria-haspopup="dialog"
          onClick={() => onEdit({nodeId: node?.id, edgeId: edge?.id})}>
          {mika ? <><MessageSquare className="size-4" aria-hidden="true" />{t($ => $.panel.edit)}</> :
            <><Pencil className="size-4" aria-hidden="true" />{t($ => $.panel.manual)}</>}
        </Button>}
        {hasPanel && mika && <div className="inline-flex rounded-md bg-muted p-0.5" role="group" aria-label={t($=>$.panel.mode)}>
          <Button type="button" size="xs" variant={showChat ? "outline" : "ghost"} aria-pressed={showChat} onClick={() => setShowChat(true)}>
            <MessageSquare aria-hidden="true" className="size-3.5"/>{t($=>$.panel.agent)}
          </Button>
          <Button type="button" size="xs" variant={showChat ? "ghost" : "outline"} aria-pressed={!showChat} onClick={() => setShowChat(false)}>
            {t($=>$.panel.manual)}
          </Button>
        </div>}
        {onToggleExpanded && (
          <Button ref={expandButton} type="button" variant="outline" size="sm" data-workflow-expand
            onClick={onToggleExpanded} aria-haspopup={progressView ? "dialog" : undefined} aria-pressed={expanded}>
            {expanded ? <Minimize2 className="size-4" /> : <Maximize2 className="size-4" />}
            {progressView ? expanded ? t($ => $.progress.reduce) : t($ => $.progress.enlarge) : expanded ? c.collapse : c.expand}
          </Button>
        )}
      </div>
      <div className={cn("flex min-h-0 flex-col md:flex-row", hasPanel && "max-md:flex-none", progressView ? expanded ? "h-[80svh] min-h-96" : "h-[clamp(14rem,38svh,26rem)]" : "flex-1")}>
        <div
          className="relative min-h-56 flex-1 bg-background"
          ref={canvas}
          data-testid="workflow-canvas" role="region" aria-label={t($ => $.progress.graph)} tabIndex={0}
          aria-description={t($ => $.progress.graphKeys)}
          onKeyDown={event => {
            if (event.target !== event.currentTarget || event.metaKey || event.ctrlKey || event.altKey) return;
            if (event.key === "+" || event.key === "=") void flow.current?.zoomIn();
            else if (event.key === "-") void flow.current?.zoomOut();
            else if (event.key === "0") fitGraph();
            else return;
            event.preventDefault();
            event.stopPropagation();
          }}
        >
          <ReactFlow<CanvasNode>
            nodes={nodes}
            edges={edges}
            nodeTypes={nodeTypes}
            onInit={(instance) => {
              flow.current = instance;
              if (initialFocus?.nodeId || initialFocus?.edgeId) {
                const focusEdge = graph.edges.find(e => e.id === initialFocus.edgeId);
                const ids = focusEdge ? [focusEdge.source, focusEdge.target] : [initialFocus.nodeId];
                const focusNodes = graph.nodes.filter(n => ids.includes(n.id));
                if (focusNodes.length) requestAnimationFrame(() => {
                  void instance.fitView({nodes: focusNodes, padding: 0.35, maxZoom: 1});
                });
              }
            }}
            onNodeClick={(_, n) => {
              selectExecutionNode(n.id);
            }}
            onEdgeClick={(_, e) => {
              setSelectedEdge(e.id);
              setSelected(undefined);
            }}
            onPaneClick={() => {
              setSelected(undefined);
              setSelectedEdge(undefined);
            }}
            nodesDraggable={!readOnly}
            nodesConnectable={!readOnly}
            zoomOnScroll
            zoomOnPinch
            preventScrolling
            deleteKeyCode={null}
            onNodeDrag={(_, node, dragged) => setDragPositions(new Map((dragged.length ? dragged : [node]).map(n=>[n.id,n.position])))}
            onNodeDragStop={(_, node, dragged) => {
              setDragPositions(undefined);
              const current = graphRef.current;
              const positions = new Map((dragged.length ? dragged : [node]).map(n=>[n.id,n.position]));
              const nextNodes = current.nodes.map(old=>{
                const position=positions.get(old.id);
                return position && (position.x!==old.position.x || position.y!==old.position.y) ? {...old,position} : old;
              });
              if (nextNodes.some((n,i)=>n!==current.nodes[i])) update({...current,nodes:nextNodes});
            }}
            onConnect={({ source, target }) => connect(source, target)}
            fitView
            fitViewOptions={overviewOptions(graph.nodes.length, templateMode)}
            minZoom={progressView || templateMode ? 0.02 : 0.2}
            maxZoom={2}
            colorMode={resolvedTheme === "dark" ? "dark" : "light"}
          >
            <Background gap={20} />
            <Controls showInteractive={false} />
          </ReactFlow>
          {!graph.nodes.length && (
            <div className="pointer-events-none absolute inset-0 flex items-center justify-center">
              <div className="rounded-xl border border-dashed bg-surface/90 px-8 py-6 text-body-sm text-muted-foreground">
                {templatePanel ? (chatActive ? t($ => $.panel.templateEmpty) : c.add) : c.emptyCanvas}
              </div>
            </div>
          )}
        </div>
        {hasPanel && mika && <aside hidden={!showChat} className={cn(
          "min-h-0 w-full shrink-0 overflow-hidden border-t border-surface-border bg-background md:h-auto md:w-[clamp(21rem,33vw,30rem)] md:border-l md:border-t-0",
          templateMode ? "h-[clamp(18rem,36svh,30rem)]" : "h-[58svh]",
        )}>
          <Suspense fallback={<p className="p-3 text-caption">{c.loading}</p>}>
          <WorkflowPanelChat key={templatePanel ? mika.id : panel?.id + ":" + mika.id} agentId={mika.id} document={panel} template={templatePanel} target={target}
            targetKey={appliedNode ? "node:" + appliedNode.id : appliedEdge ? "edge:" + appliedEdge.id : undefined}
            active={showChat} localEdits={localEdits}
            clearTarget={() => { setSelected(undefined); setSelectedEdge(undefined); }} />
          </Suspense>
        </aside>}
        {!progressView && <aside hidden={chatActive} className="max-h-72 w-full shrink-0 space-y-4 overflow-y-auto border-t border-surface-border bg-surface p-4 md:max-h-none md:w-80 md:border-l md:border-t-0">
          {node ? (
            <>
              <fieldset disabled={readOnly} className="space-y-4">
                <div className="flex items-center justify-between">
                  <h3 className="text-body-sm font-semibold">
                    {c.nodeDetails}
                  </h3>
                  {!readOnly && (
                    <div className="flex">
                      <Button
                        size="icon-xs"
                        variant="ghost"
                        aria-label={c.copy}
                        onClick={() => {
                          const id = crypto.randomUUID();
                          update({
                            ...graph,
                            nodes: [
                              ...graph.nodes,
                              {
                                ...node,
                                id,
                                issueId: undefined,
                                position: {
                                  x: node.position.x + 40,
                                  y: node.position.y + 150,
                                },
                              },
                            ],
                          });
                          setSelected(id);
                        }}
                      >
                        <Copy className="size-3.5" />
                      </Button>
                      <Button
                        size="icon-xs"
                        variant="ghost"
                        aria-label={c.delete}
                        onClick={() => linkedIssueId(node) ? setRemoveRequested(true) : removeNode()}
                      >
                        <Trash2 className="size-3.5" />
                      </Button>
                    </div>
                  )}
                </div>
                <label className="block space-y-1 text-caption">
                  {c.title} *
                  <Input
                    aria-invalid={!node.title.trim()}
                    value={node.title}
                    onChange={(e) => patchNode({ title: e.target.value },"title")}
                  />
                </label>
                <label className="block space-y-1 text-caption">
                  {c.description} *
                  <Textarea
                    aria-invalid={!node.description.trim()}
                    value={node.description}
                    rows={4}
                    onChange={(e) => patchNode({ description: e.target.value },"description")}
                  />
                </label>
                <div className="space-y-1 text-caption">
                  <span>{c.assignee} *</span>
                  <AssigneePicker
                    squadLeaderPermission={(leader) => canAssignAgentToIssue(leader, context)}
                    assigneeType={
                      node.assignee?.type === "member" ||
                      node.assignee?.type === "agent" ||
                      node.assignee?.type === "squad"
                        ? node.assignee.type
                        : null
                    }
                    assigneeId={node.assignee?.id ?? null}
                    onUpdate={(updates) => {
                      const type = updates.assignee_type;
                      const id = updates.assignee_id;
                      const actor = actorOptions.find(
                        (option) => option.type === type && option.id === id,
                      );
                      patchNode({
                        assignee:
                          actor &&
                          (actor.type === "member" ||
                            actor.type === "agent" ||
                            actor.type === "squad")
                            ? { type: actor.type, id: actor.id, name: actor.name }
                            : null,
                      });
                    }}
                    triggerRender={
                      <Button
                        type="button"
                        variant="outline"
                        aria-label={c.assignee}
                        aria-invalid={!node.assignee}
                        className="w-full justify-start"
                      />
                    }
                    align="start"
                  />
                </div>
                <details key={node.id} open={node.deliverable || node.acceptance ? true : undefined} className="space-y-3">
                  <summary className="cursor-pointer text-caption text-muted-foreground">{c.moreDetails}</summary>
                <label className="block space-y-1 text-caption">
                  {c.deliverable}
                  <Textarea
                    value={node.deliverable ?? ""}
                    rows={2}
                    onChange={(e) => patchNode({ deliverable: e.target.value },"deliverable")}
                  />
                </label>
                <label className="block space-y-1 text-caption">
                  {c.acceptance}
                  <Textarea
                    value={node.acceptance ?? ""}
                    rows={2}
                    onChange={(e) => patchNode({ acceptance: e.target.value },"acceptance")}
                  />
                </label>
                </details>
                <label className="flex items-center gap-2 text-caption">
                  <Checkbox
                    checked={node.requiresConfirmation ?? false}
                    onCheckedChange={checked =>
                      patchNode({ requiresConfirmation: checked })
                    }
                  />
                  {c.confirmation}
                </label>
                <p className="text-caption text-muted-foreground">{node.requiresConfirmation ? c.confirmationHint : t($ => $.editor.automaticReviewHint)}</p>
              </fieldset>
              <LinkedIssuePicker
                wsId={wsId}
                value={linkedIssueId(node)}
                linkUnavailable={executionIssueLinkUnavailable(executionNodes.get(node.id))}
                onChange={(issueId) => patchNode({ issueId })}
                disabled={readOnly || !!execution?.confirmedBy}
                parentIssueId={parentIssueId}
                plannedAssignee={node.assignee}
                batch={issueBatch}
                linkedIssueIds={graph.nodes.filter((other) => other.id !== node.id).flatMap((other) => {const id=linkedIssueId(other);return id ? [id] : [];})}
              />
              {referenceId && execution && <WorkflowNodeExecutionControls
                key={node.id} wsId={wsId} referenceId={referenceId} execution={execution} graph={graph} nodeId={node.id}
                nodeScoped={!!nodeActionIssueId && linkedIssueId(node) === nodeActionIssueId}
                reworkDraft={reworkDrafts[node.id]}
                onReworkDraftChange={(draft) => setReworkDrafts((current) => {
                  const next = { ...current };
                  if (draft) next[node.id] = draft;
                  else delete next[node.id];
                  return next;
                })}
                disabled={coordinationDisabled || (executionReadOnly && (!nodeActionIssueId || linkedIssueId(node) !== nodeActionIssueId))}
              />}
            </>
          ) : retainedRework?.reason && selectedNodeRemoved ? (
            <div className="space-y-2">
              <p role="status" className="text-caption text-muted-foreground">{executionCopy.reworkContextChanged}</p>
              <label className="block space-y-1 text-caption">{executionCopy.reason}<Textarea readOnly value={retainedRework.reason} rows={4} /></label>
            </div>
          ) : edge ? (
            <fieldset disabled={readOnly} className="space-y-4">
              <h3 className="text-body-sm font-semibold">{c.connection}</h3>
              <label className="block space-y-1 text-caption">
                {c.connection}
                <select
                  className={selectClass}
                  value={edge.kind}
                  onChange={(e) =>
                    update({
                      ...graph,
                      edges: graph.edges.map((old) =>
                        old.id === edge.id
                          ? { ...old, kind: e.target.value }
                          : old,
                      ),
                    })
                  }
                >
                  <option value="dependency">{c.dependency}</option>
                  <option value="feedback">{c.feedback}</option>
                </select>
              </label>
              <label className="block space-y-1 text-caption">
                {c.label}
                {edge.kind === "feedback" ? " *" : ""}
                <Textarea
                  value={edge.label ?? ""}
                  onChange={(e) =>
                    update({
                      ...graph,
                      edges: graph.edges.map((old) =>
                        old.id === edge.id
                          ? { ...old, label: e.target.value }
                          : old,
                      ),
                    }, `edge:${edge.id}:label`)
                  }
                />
              </label>
              {!readOnly && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    update({
                      ...graph,
                      edges: graph.edges.filter((e) => e.id !== edge.id),
                    });
                    setSelectedEdge(undefined);
                  }}
                >
                  <Trash2 className="size-4" />
                  {c.delete}
                </Button>
              )}
            </fieldset>
          ) : (
            <>
              <h3 className="text-body-sm font-semibold">{c.reference}</h3>
              <p className="text-caption text-muted-foreground">
                {c.selectNode}
              </p>
              {!readOnly && graph.nodes.length > 1 && (
                <fieldset className="space-y-2">
                  <legend className="mb-2 text-caption font-medium">
                    {c.addConnection}
                  </legend>
                  <label className="block text-caption">
                    {c.connectFrom}
                    <select
                      className={selectClass}
                      value={from}
                      onChange={(e) => setFrom(e.target.value)}
                    >
                      <option value="">—</option>
                      {graph.nodes.map((n) => (
                        <option key={n.id} value={n.id}>
                          {n.title || c.node}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="block text-caption">
                    {c.connectTo}
                    <select
                      className={selectClass}
                      value={to}
                      onChange={(e) => setTo(e.target.value)}
                    >
                      <option value="">—</option>
                      {graph.nodes
                        .filter((n) => n.id !== from)
                        .map((n) => (
                          <option key={n.id} value={n.id}>
                            {n.title || c.node}
                          </option>
                        ))}
                    </select>
                  </label>
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={!from || !to}
                    onClick={() => connect(from, to)}
                  >
                    {c.addConnection}
                  </Button>
                </fieldset>
              )}
            </>
          )}
          {problems.length > 0 && !readOnly && (
            <div
              role="status"
              className="rounded-md border border-destructive/30 bg-destructive/5 p-3 text-caption"
            >
              <p className="mb-2 font-medium text-destructive">
                {problems.length} {c.errorCount}
              </p>
              <ul className="space-y-1">
                {problems.map((p, i) => (
                  <li key={`${p.nodeId}:${p.field}:${i}`}>
                    <button
                      type="button"
                      className="text-left text-destructive underline-offset-2 hover:underline"
                      onClick={() => {
                        setSelected(p.nodeId);
                        setSelectedEdge(undefined);
                        if (p.nodeId)
                          void flow.current?.fitView({
                            nodes: [{ id: p.nodeId }],
                            maxZoom: 1,
                          });
                      }}
                    >
                      {p.nodeId
                        ? `${graph.nodes.find((n) => n.id === p.nodeId)?.title || c.node}: `
                        : ""}
                      {problemText(p.field, c, "code" in p && typeof p.code === "string" ? p.code : undefined)}
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </aside>}
      </div>
      {progressView && node && referenceId && !decisions.some(item => item.id === node.id) && (
        <aside className="border-t border-surface-border bg-surface p-3">
          {execution && executionNodes.has(node.id) ?
            <WorkflowNodeProgress key={node.id} {...draftProps(node.id)} wsId={wsId} referenceId={referenceId} graph={graph} node={node} execution={execution}
              disabled={coordinationDisabled} issueBatch={issueBatch}
              assigneeName={node.assignee ? actorNames.get(`${node.assignee.type}:${node.assignee.id}`) ?? node.assignee.name : undefined}
              onClose={() => setSelected(undefined)} /> :
            <div className="space-y-1 text-body-sm"><h3 className="font-semibold">{node.title}</h3><p className="whitespace-pre-wrap">{node.description}</p></div>}
        </aside>
      )}
      {progressView && edge && <div className="border-t border-surface-border px-3 py-2 text-body-sm">
        <strong>{edge.kind === "feedback" ? c.feedback : c.dependency}</strong> · {graph.nodes.find(item=>item.id===edge.source)?.title} → {graph.nodes.find(item=>item.id===edge.target)?.title}
        {edge.label && <p>{edge.label}</p>}
      </div>}
      <AlertDialog open={removeRequested} onOpenChange={setRemoveRequested}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{c.linkedNodeDelete}</AlertDialogTitle>
            <AlertDialogDescription>{c.linkedNodeDeleteHint}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{c.cancel}</AlertDialogCancel>
            <AlertDialogAction variant="destructive" onClick={() => { removeNode(); setRemoveRequested(false); }}>{c.delete}</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

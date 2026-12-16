"use client";

import type { WorkflowExecution, WorkflowGraph } from "@multica/core/seeyon/workflows";
import { ChevronRight, Info } from "@multica/ui/icons";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";

// Keep the request bound to the same dependency closure shown in the preview.
export function previewRework(
  graph: WorkflowGraph, nodeId: string, keepConsumers?: ReadonlyMap<string, WorkflowExecution["nodes"][number]>,
) {
  const dependents = new Set([nodeId]);
  for (const source of dependents) {
    if (keepConsumers && source !== nodeId) continue;
    for (const edge of graph.edges) {
      if (edge.kind !== "dependency" || edge.source !== source) continue;
      // Existing consumers keep their input. Only unstarted direct successors still wait.
      const target = keepConsumers?.get(edge.target);
      if (!keepConsumers || target?.state === "waiting" || target?.state === "ready") dependents.add(edge.target);
    }
  }
  return {
    downstream: graph.nodes.filter(node => node.id !== nodeId && dependents.has(node.id)),
    retained: graph.nodes.filter(node => !dependents.has(node.id)),
  };
}

export function ReworkScope({ graph, execution, nodeId, amendment, nodeOnly, interactive }: {
  graph: WorkflowGraph;
  execution: WorkflowExecution;
  nodeId: string;
  amendment: boolean;
  nodeOnly?: boolean;
  interactive?: boolean;
}) {
  const { t } = useT("workflowOrchestration");
  const paths = useWorkspacePaths();
  if (amendment) return <p className="text-label leading-5 text-muted-foreground">{t($ => $.impact.amendment)}</p>;

  const current = graph.nodes.find(node => node.id === nodeId);
  if (!current) return null;
  const state = new Map(execution.nodes.map(node => [node.nodeId, node]));
  const { downstream, retained } = previewRework(graph, nodeId, nodeOnly ? state : undefined);
  const manual = downstream.filter(node => state.get(node.id)?.state === "released");
  const managed = downstream.filter(node => state.get(node.id)?.state !== "released");
  const known = managed.every(node => typeof state.get(node.id)?.reworkRestartsRound === "boolean");
  const restart = managed.filter(node => state.get(node.id)?.reworkRestartsRound);
  const waiting = managed.filter(node => !state.get(node.id)?.reworkRestartsRound);
  const returns = graph.edges.filter(edge => edge.kind === "feedback" && edge.source === nodeId);
  const alternatives = returns.flatMap(edge => {
    const target = graph.nodes.find(node => node.id === edge.target);
    const issueId = state.get(edge.target)?.issueId;
    return target && issueId ? [{ edge, target, issueId }] : [];
  });
  const list = (label: string, nodes: WorkflowGraph["nodes"]) => nodes.length > 0 &&
    <p className="ps-5.5"><strong className="me-2 font-medium text-foreground">{label}</strong>{nodes.map(node => node.title).join(" / ")}</p>;
  return <div aria-live="polite" className="min-w-0 space-y-1 text-label leading-5 text-muted-foreground [overflow-wrap:anywhere]" data-testid="workflow-rework-scope">
    <p className="flex items-start gap-2">
      <Info aria-hidden="true" className="mt-0.5 size-3.5 shrink-0"/>
      {nodeOnly ? t($ => $.impact.keepDownstream, { name: current.title }) : t($ => $.impact.start, { name: current.title })}
    </p>
    {nodeOnly ? list(t($ => $.impact.wait), downstream) : known ? <>
      {list(t($ => $.impact.restart), restart)}
      {list(t($ => $.impact.wait), waiting)}
    </> : list(t($ => $.progress.reworkImpact), managed)}
    {list(t($ => $.impact.manual), manual)}
    {manual.length > 0 && <p className="ps-5.5">{t($ => $.impact.manualHint)}</p>}
    {retained.length > 0 && <details className="group/retained ps-5.5">
      <summary className="flex min-h-6 w-fit cursor-pointer list-none items-center gap-1 rounded-sm text-label text-brand hover:underline focus-visible:outline-2 focus-visible:outline-ring [&::-webkit-details-marker]:hidden">
        <span>{t($ => $.impact.retained, { count: retained.length })}</span>
        <ChevronRight aria-hidden="true" className="size-3.5 shrink-0 transition-transform group-open/retained:rotate-90 motion-reduce:transition-none"/>
      </summary>
      <p className="pt-0.5">{retained.map(node => node.title).join(" / ")}</p>
    </details>}
    {!interactive && alternatives.length > 0 && <p>{t($ => $.impact.returnTo)}{" "}
      {alternatives.map(({edge, target, issueId}) => <span key={edge.id} className="me-2">
        <AppLink href={paths.issueDetail(issueRouteRef({ id: issueId, identifier: null }))} className="text-brand hover:underline">{target.title}</AppLink>
        {edge.label && <> ({edge.label})</>}
      </span>)}
    </p>}
  </div>;
}

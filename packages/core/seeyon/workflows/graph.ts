import type { WorkflowDocument, WorkflowGraph } from "./schema";
export type GraphProblem = { nodeId?: string; field: string };
export function validateGraph(
  graph: WorkflowGraph,
  { requireAssignee = true }: { requireAssignee?: boolean } = {},
): GraphProblem[] {
  const problems: GraphProblem[] = [];
  if (!graph.nodes.length) problems.push({ field: "nodes" });
  for (const n of graph.nodes) {
    if (!n.title.trim()) problems.push({ nodeId: n.id, field: "title" });
    if (!n.description.trim())
      problems.push({ nodeId: n.id, field: "description" });
    if (
      (requireAssignee || n.assignee != null) &&
      (!n.assignee?.id ||
        !["member", "agent", "squad"].includes(n.assignee.type))
    )
      problems.push({ nodeId: n.id, field: "assignee" });
  }
  const ids = new Set(graph.nodes.map((n) => n.id));
  for (const e of graph.edges) {
    if (!ids.has(e.source) || !ids.has(e.target) || e.source === e.target)
      problems.push({ nodeId: e.source, field: "edge" });
    if (e.kind === "feedback" && !e.label?.trim())
      problems.push({ nodeId: e.source, field: "feedback" });
  }
  const visited = new Set<string>(),
    stack = new Set<string>();
  const visit = (id: string): boolean => {
    if (stack.has(id)) return true;
    if (visited.has(id)) return false;
    visited.add(id);
    stack.add(id);
    for (const e of graph.edges.filter(
      (e) => e.source === id && e.kind !== "feedback",
    ))
      if (visit(e.target)) return true;
    stack.delete(id);
    return false;
  };
  if (graph.nodes.some((n) => visit(n.id))) problems.push({ field: "cycle" });
  return problems;
}
export function layoutGraph(graph: WorkflowGraph): WorkflowGraph {
  const depths = new Map(graph.nodes.map((n) => [n.id, 0]));
  for (let i = 0; i < graph.nodes.length; i++)
    for (const e of graph.edges.filter((e) => e.kind !== "feedback"))
      depths.set(
        e.target,
        Math.min(
          graph.nodes.length,
          Math.max(depths.get(e.target) ?? 0, (depths.get(e.source) ?? 0) + 1),
        ),
      );
  const rows = new Map<number, number>();
  return {
    ...graph,
    nodes: graph.nodes.map((n) => {
      const depth = depths.get(n.id) ?? 0,
        row = rows.get(depth) ?? 0;
      rows.set(depth, row + 1);
      return { ...n, position: { x: depth * 290, y: row * 260 } };
    }),
  };
}
export const emptyGraph = (): WorkflowGraph => ({ nodes: [], edges: [] });

/** Restoring plan fields must not rewind newer Issue associations for surviving nodes. */
export function restorePlanGraph(historical: WorkflowGraph, current: WorkflowGraph): WorkflowGraph {
  const graph = structuredClone(historical);
  const links = new Map(current.nodes.map((node) => [node.id, node.issueId]));
  for (const node of graph.nodes) {
    if (links.has(node.id)) node.issueId = links.get(node.id);
  }
  return graph;
}

export function matchesAppliedPlan(document: WorkflowDocument) {
  return (document.activeName == null || document.name === document.activeName) &&
    JSON.stringify(document.graph) === JSON.stringify(document.activeGraph ?? document.graph);
}

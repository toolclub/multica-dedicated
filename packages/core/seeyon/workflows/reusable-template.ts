import type { WorkflowGraph } from "./schema";

export type TemplateStep = {
  sourceId: string;
  included: boolean;
  title: string;
  deliverable: string;
  acceptance: string;
};

// Start from the workflow definition only. Comments, Issue IDs, users, run
// data and the requirement-specific instructions must stay with the source.
export function reusableSteps(graph: WorkflowGraph): TemplateStep[] {
  return graph.nodes.map((n) => ({
    sourceId: n.id,
    included: true,
    title: n.title,
    deliverable: n.deliverable ?? "",
    acceptance: n.acceptance ?? "",
  }));
}

export function reusableGraph(
  source: WorkflowGraph,
  steps: TemplateStep[],
  includeCriteria: boolean,
): WorkflowGraph {
  const chosen = new Map(
    steps.filter((step) => step.included).map((step) => [step.sourceId, step]),
  );
  const ids = new Map<string, string>();
  const nodes: WorkflowGraph["nodes"] = [];
  for (const node of source.nodes) {
    const step = chosen.get(node.id);
    if (!step) continue;
    const id = `step-${nodes.length + 1}`;
    ids.set(node.id, id);
    nodes.push({
      id,
      title: step.title.trim(),
      description: "",
      assignee: null,
      position: { ...node.position },
      ...(node.requiresConfirmation || node.assignee?.type === "member"
        ? { requiresConfirmation: true }
        : {}),
      ...(includeCriteria && step.deliverable.trim()
        ? { deliverable: step.deliverable.trim() }
        : {}),
      ...(includeCriteria && step.acceptance.trim()
        ? { acceptance: step.acceptance.trim() }
        : {}),
    });
  }
  const edges: WorkflowGraph["edges"] = [];
  for (const edge of source.edges) {
    const from = ids.get(edge.source),
      to = ids.get(edge.target);
    if (from && to)
      edges.push({
        id: `edge-${edges.length + 1}`,
        source: from,
        target: to,
        kind: edge.kind,
        ...(edge.kind === "feedback"
          ? { label: includeCriteria ? edge.label : undefined }
          : {}),
      });
  }
  return { nodes, edges };
}

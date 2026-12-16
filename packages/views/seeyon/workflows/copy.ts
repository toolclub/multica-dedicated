import { useMemo } from "react";
import { useT } from "../../i18n";
import english from "../../locales/en/workflowOrchestration.json";
type Copy = typeof english.editor;
export function useWorkflowCopy(): Copy {
  const { t } = useT("workflowOrchestration");
  return useMemo(
    () =>
      Object.fromEntries(
        Object.keys(english.editor).map((key) => [
          key,
          t(($) => $.editor[key as keyof Copy]),
        ]),
      ) as Copy,
    [t],
  );
}
export function problemText(field: string, c: Copy, code?: string): string {
  const codes: Record<string, string> = {
    workflow_description_limit: c.workflowDetailsTooLong,
    graph_limit: c.graphLimit,
    nodes_required: c.nodes,
    node_id_invalid: c.invalidNodeId,
    position_invalid: c.invalidPosition,
    node_content_limit: c.nodeContentLimit,
    title_required: c.requiredTitle,
    description_required: c.requiredDescription,
    assignee_required: c.requiredAssignee,
    assignee_unavailable: c.missingActor,
    edge_id_invalid: c.invalidEdge,
    edge_endpoint_invalid: c.invalidEdge,
    edge_kind_invalid: c.invalidEdge,
    feedback_label_required: c.feedbackRequired,
    dependency_cycle: c.cycle,
    context_limit: c.contextTooLong,
    issue_id_invalid: c.invalidIssue,
    parent_required: c.linkParentFirst,
    issue_not_child: c.linkRestriction,
    issue_duplicate: c.invalidIssue,
    cycle: c.cycle,
    context_too_long: c.contextTooLong,
    invalid_issue: c.invalidIssue,
    duplicate_issue: c.invalidIssue,
    invalid_edge: c.invalidEdge,
    feedback_required: c.feedbackRequired,
  };
  if (code && codes[code]) return codes[code];
  const normalized = code?.replace(/^workflow_/, "");
  if (normalized && codes[normalized]) return codes[normalized];
  return (
    (
      {
        context: c.contextTooLong,
        workflow_description: c.workflowDetailsTooLong,
        title: c.requiredTitle,
        description: c.requiredDescription,
        assignee: c.requiredAssignee,
        nodes: c.nodes,
        edge: c.invalidEdge,
        feedback: c.feedbackRequired,
        issue_id: c.invalidIssue,
        cycle: c.cycle,
      } as Record<string, string>
    )[field] ?? c.incomplete
  );
}

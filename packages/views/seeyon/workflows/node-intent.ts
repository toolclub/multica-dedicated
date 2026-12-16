import type { WorkflowStatusContext } from "@multica/core/seeyon/workflows";
import type { UpdateIssueRequest, WorkflowIssueStatusIntent } from "@multica/core/types";

export function nodeIntent(intent: "advance" | "status_only", nodes: WorkflowStatusContext[], batch = false): Partial<UpdateIssueRequest> {
  if (batch) {
    return {
      ...(intent === "status_only" && {workflow_status_intent: intent}),
      workflow_observations: Object.fromEntries(nodes.map(node => [node.issue_id, nodeIntent(intent, [node])])),
    };
  }
  const node = nodes.length === 1 ? nodes[0] : undefined;
  return {
    workflow_status_intent: intent,
    ...(node ? {
      workflow_document_id: node.document_id,
      workflow_node_id: node.node_id,
      workflow_node_round: node.round,
      workflow_dispatch_epoch: node.dispatch_epoch,
      ...(intent === "advance" && node.issue_revision !== undefined ? {workflow_issue_revision: node.issue_revision} : {}),
    } : {}),
  };
}

// Confirmations carry unrelated modal fields. Only forward the selected status
// intent and its observed node identity to the issue mutation.
export function workflowIntentFields(data: Partial<UpdateIssueRequest> | Record<string, unknown> | null): WorkflowIssueStatusIntent {
  const intent: WorkflowIssueStatusIntent = {};
  if (data?.workflow_status_intent === "advance" || data?.workflow_status_intent === "status_only") {
    intent.workflow_status_intent = data.workflow_status_intent;
    if (typeof data.workflow_node_id === "string") intent.workflow_node_id = data.workflow_node_id;
    if (typeof data.workflow_document_id === "string") intent.workflow_document_id = data.workflow_document_id;
    if (typeof data.workflow_node_round === "number") intent.workflow_node_round = data.workflow_node_round;
    if (typeof data.workflow_dispatch_epoch === "number") intent.workflow_dispatch_epoch = data.workflow_dispatch_epoch;
    if (typeof data.workflow_issue_revision === "number") intent.workflow_issue_revision = data.workflow_issue_revision;
  }
  return intent;
}

import type { WorkflowExecution } from "@multica/core/seeyon/workflows";

type ExecutionNode = WorkflowExecution["nodes"][number];

export function needsWorkflowDecision(node?: ExecutionNode) {
  if (!node?.issueId) return false;
  if (node.statusDisposition === "deferred") return !!node.allowedActions?.includes("advance");
  return node.allowedActions?.includes("accept") ?? node.state === "review";
}

// Only a directly requested rework is shown as a live receipt. A later step
// also inherits the notes but has not itself been restarted by a member.
export function followsRework(node?: ExecutionNode) {
  return !!node?.pendingReworkRequests?.length || node?.reworkPendingDelivery === true;
}

export function showNodeCard(node?: ExecutionNode) {
  return needsWorkflowDecision(node) || followsRework(node) || node?.reason === "workflow_acceptance_pending";
}

export function isCurrentStep(node?: ExecutionNode) {
  if (!node) return false;
  if (showNodeCard(node)) return true;
  return node.state === "ready" || node.state === "running" || node.state === "review" ||
    node.state === "blocked" || (node.state === "released" && node.dependencyAccepted === false);
}

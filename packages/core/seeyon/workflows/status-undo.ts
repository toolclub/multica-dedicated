import type { QueryClient } from "@tanstack/react-query";
import type { UpdateIssueRequest } from "../../types";
import { workflowKeys } from "./queries";
import type { WorkflowStatusContext } from "./status-context";

/** An inverse status patch may accept a deferred result or restart an accepted
 * round. Menu and drop lookups also cover managed changes with no explicit
 * intent, such as withdrawing a deferred delivery. */
export function isWorkflowStatusChange(
  cache: QueryClient,
  workspaceId: string,
  ids: readonly string[],
  updates: Partial<UpdateIssueRequest>,
): boolean {
  if (!updates.status) return false;
  if (updates.workflow_status_intent || updates.workflow_observations) return true;
  const targets = new Set(ids);
  return cache.getQueriesData<WorkflowStatusContext[]>({
    queryKey: workflowKeys.statusContexts(workspaceId),
  }).some(([, rows]) => rows?.some(row => targets.has(row.issue_id)));
}

/** A previously ordinary issue can join a workflow before the undo lands. */
export function workflowUndoIntent(patch: UpdateIssueRequest): Partial<UpdateIssueRequest> {
  return patch.status ? { workflow_status_intent: "status_only" } : {};
}

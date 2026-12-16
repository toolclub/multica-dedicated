import { useCallback } from "react";
import { errorCode } from "@multica/core/api";
import { useExecutionCopy, type ExecutionCopy } from "./execution-copy";

/** Shared by workflow controls and native issue mutation boundaries. */
export function executionMessage(
  code: string,
  copy: ExecutionCopy,
): string | undefined {
  const keys: Record<string, keyof ExecutionCopy> = {
    workflow_acceptance_stale: "deliveryChanged",
    workflow_rework_required: "changedResult",
    workflow_rerun_source_changed: "rerunSourceChanged",
    workflow_task_context_required: "runContextRequired",
    credential_sharing_confirmation_required: "authorizationRequired",
    workflow_originator_required: "authorizationRequired",
    workflow_originator_unavailable: "authorizationRequired",
    workflow_control_forbidden: "controlForbidden",
    workflow_parent_missing: "parentMissing",
    workflow_parent_execution_incomplete: "parentExecutionIncomplete",
    workflow_legacy_reference_not_managed: "legacyReference",
    workflow_request_context_required: "goalRequired",
    workflow_execution_unsettled: "unsettled",
    workflow_operation_in_progress: "busy",
    workflow_project_statuses_required: "statusesRequired",
    workflow_project_handoff_conflict: "handoffConflict",
    workflow_parent_closed: "parentReopen",
    workflow_parent_reopen_required: "parentReopen",
    workflow_coordinator_required: "coordinatorRequired",
    workflow_plan_changed: "planChanged",
    workflow_plan_update_pending: "planUpdatePending",
    workflow_released_issue_delete_requires_done: "releasedDeleteBlocked",
    workflow_released_node_affected: "releasedNodeAffected",
    workflow_execution_not_confirmed: "confirm",
    workflow_resource_busy: "resourceBusy",
  };
  const key = keys[code];
  return key ? copy[key] : undefined;
}

export function useWorkflowErrorMessage() {
  const copy = useExecutionCopy();
  return useCallback(
    (error: unknown): string | undefined => {
      const code = errorCode(error);
      if (!code?.startsWith("workflow_")) return undefined;
      return (
        executionMessage(code, copy) ??
        (/conflict|stale|changed/.test(code)
          ? copy.conflict
          : copy.managedIssueHint)
      );
    },
    [copy],
  );
}

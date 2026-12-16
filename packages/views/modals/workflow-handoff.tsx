"use client";

import { useIssueSurfaceActions } from "../issues/surface/use-issue-surface-actions";
import { workflowIntentFields } from "../seeyon/workflows/node-intent";
import { useT } from "../i18n";
import { WorkflowHandoffConfirmDialog } from "../workflows/handoff-confirm-dialog";

/**
 * The workflow handoff confirmation for entry points that cannot host the
 * dialog themselves, such as an issue's context menu (MUL-7420). Applies the
 * status change once confirmed.
 */
export function WorkflowHandoffModal({
  open = true,
  onClose,
  onOpenChangeComplete,
  data,
}: {
  open?: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data: Record<string, unknown> | null;
}) {
  const { t } = useT("issues");
  const { actions } = useIssueSurfaceActions({ createDefaults: {} });
  const issueId = typeof data?.issueId === "string" ? data.issueId : "";
  const identifier = typeof data?.identifier === "string" ? data.identifier : "";
  const status = typeof data?.status === "string" ? data.status : "";
  if (!issueId || !status) return null;
  return (
    <WorkflowHandoffConfirmDialog
      open={open}
      issue={{ id: issueId, identifier }}
      toStatus={status}
      onCancel={onClose}
      onOpenChangeComplete={onOpenChangeComplete}
      onConfirm={({ stopPreviousRuns }) => {
        onClose();
        actions.updateIssue(issueId, {
          status,
          ...workflowIntentFields(data),
          ...(stopPreviousRuns ? { stop_previous_assignee_runs: true } : {}),
        }, { errorMessage: t(($) => $.detail.update_failed) });
      }}
    />
  );
}

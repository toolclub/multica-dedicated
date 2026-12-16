"use client";

import { useWorkflowErrorMessage } from "../../seeyon/workflows/error-message";

import { useCallback, useMemo } from "react";
import { toast } from "sonner";
import type { UpdateIssueRequest } from "@multica/core/types";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  useBatchDeleteIssues,
  useBatchUpdateIssues,
  useUpdateIssue,
} from "@multica/core/issues/mutations";
import { errorCode } from "@multica/core/api";
import { useModalStore } from "@multica/core/modals";
import {
  captureSingleIssueUndoSnapshot,
  pushSingleIssueUndo,
  useOptionalQueryClient,
  type IssueUndoKind,
} from "../actions/issue-undo";
import {
  type IssueSurfaceActions,
  type IssueSurfaceMutationOptions,
} from "./actions-context";
import type { IssueCreateDefaults } from "./types";
import { useT } from "../../i18n";

export type MoveIssueUpdates = Pick<
  UpdateIssueRequest,
  | "status"
  | "assignee_type"
  | "assignee_id"
  | "position"
  | "workflow_status_intent"
  | "workflow_document_id"
  | "workflow_node_id"
  | "workflow_node_round"
  | "workflow_dispatch_epoch"
  | "workflow_issue_revision"
  | "stop_previous_assignee_runs"
  | "parent_issue_id"
  | "project_id"
> & {
  before_id: string | null;
  after_id: string | null;
};

export interface IssueSurfaceActionController {
  actions: IssueSurfaceActions;
  openCreateIssue: (defaults?: IssueCreateDefaults) => void;
  moveIssue: (
    issueId: string,
    updates: MoveIssueUpdates,
    onSettled?: () => void,
  ) => void;
}

export function useIssueSurfaceActions({
  createDefaults,
}: {
  createDefaults: IssueCreateDefaults;
}): IssueSurfaceActionController {
  const { t } = useT("projects");
  const { t: tIssues } = useT("issues");
  // seeyon: native edits can be rejected by managed workflow guards.
  const workflowErrorMessage = useWorkflowErrorMessage();
  const qc = useOptionalQueryClient();
  const wsId = useWorkspaceId();
  const updateIssueMutation = useUpdateIssue();
  const batchUpdateMutation = useBatchUpdateIssues();
  const batchDeleteMutation = useBatchDeleteIssues();

  const undoMessageForKind = useCallback(
    (kind: IssueUndoKind): string => {
      switch (kind) {
        case "status":
          return tIssues(($) => $.undo.status_updated);
        case "assignee":
          return tIssues(($) => $.undo.assignee_updated);
        case "priority":
          return tIssues(($) => $.undo.priority_updated);
        case "project":
          return tIssues(($) => $.undo.project_updated);
        case "move":
          return tIssues(($) => $.undo.issue_moved);
        default:
          return tIssues(($) => $.undo.issue_updated);
      }
    },
    [tIssues],
  );

  const updateIssue = useCallback(
    (
      issueId: string,
      updates: Partial<UpdateIssueRequest>,
      options?: IssueSurfaceMutationOptions,
    ) => {
      const undoSnapshot = captureSingleIssueUndoSnapshot(
        qc,
        wsId,
        issueId,
        updates,
      );
      const undoMessage = undoSnapshot ? undoMessageForKind(undoSnapshot.kind) : null;
      const undoLabel = tIssues(($) => $.undo.action);
      const undoFailed = tIssues(($) => $.undo.failed);

      // Keep UI callbacks observer-scoped; undo registration and error feedback
      // attach to the request promise so they survive caller unmount.
      void updateIssueMutation
        .mutateAsync(
          { id: issueId, ...updates },
          {
            onSuccess: (issue) => options?.onSuccess?.(issue),
            onError: (err) => options?.onError?.(err),
            onSettled: () => options?.onSettled?.(),
          },
        )
        .then(
          (response) => {
            if (qc && undoSnapshot && undoMessage) {
              pushSingleIssueUndo({
                response,
                qc,
                wsId,
                snapshot: undoSnapshot,
                message: undoMessage,
                undoLabel,
                undoFailedMessage: undoFailed,
              });
            }
          },
          (err: unknown) => {
            toast.error(
              workflowErrorMessage(err) ?? (errorCode(err) === "revision_conflict"
                ? tIssues(($) => $.revision.conflict)
                : err instanceof Error && err.message
                ? err.message
                : (options?.errorMessage ??
                    t(($) => $.detail.toast_move_issue_failed))),
            );
          },
        );
    },
    [qc, t, tIssues, undoMessageForKind, updateIssueMutation, workflowErrorMessage, wsId],
  );

  const moveIssue = useCallback(
    (
      issueId: string,
      updates: MoveIssueUpdates,
      onSettled?: () => void,
    ) => {
      const { before_id, after_id, ...optimisticUpdates } = updates;
      const undoSnapshot = captureSingleIssueUndoSnapshot(
        qc,
        wsId,
        issueId,
        optimisticUpdates,
        { isMove: true },
      );
      const undoMessage = tIssues(($) => $.undo.issue_moved);
      const undoLabel = tIssues(($) => $.undo.action);
      const undoFailed = tIssues(($) => $.undo.failed);

      void updateIssueMutation
        .mutateAsync(
          {
            id: issueId,
            ...optimisticUpdates,
            move_intent: { before_id, after_id },
          },
          { onSettled },
        )
        .then(
          (response) => {
            if (qc && undoSnapshot) {
              pushSingleIssueUndo({
                response,
                qc,
                wsId,
                snapshot: undoSnapshot,
                message: undoMessage,
                undoLabel,
                undoFailedMessage: undoFailed,
              });
            }
          },
          (err: unknown) => {
            toast.error(
              workflowErrorMessage(err) ?? (errorCode(err) === "revision_conflict"
                ? tIssues(($) => $.revision.conflict)
                : err instanceof Error && err.message
                ? err.message
                : t(($) => $.detail.toast_move_issue_failed)),
            );
          },
        );
    },
    [qc, t, tIssues, updateIssueMutation, workflowErrorMessage, wsId],
  );

  const openCreateIssue = useCallback(
    (defaults?: IssueCreateDefaults) => {
      useModalStore
        .getState()
        .open("create-issue", { ...createDefaults, ...defaults });
    },
    [createDefaults],
  );

  const actions = useMemo<IssueSurfaceActions>(
    () => ({
      isPending:
        updateIssueMutation.isPending ||
        batchUpdateMutation.isPending ||
        batchDeleteMutation.isPending,
      createIssue: openCreateIssue,
      updateIssue,
      moveIssue: (issueId, updates, options) =>
        updateIssue(issueId, updates, {
          errorMessage: t(($) => $.detail.toast_move_issue_failed),
          ...options,
        }),
      batchUpdate: (issueIds, updates, ops) =>
        batchUpdateMutation.mutateAsync({ ids: issueIds, updates, ...ops }),
      batchDelete: async (issueIds) => {
        await batchDeleteMutation.mutateAsync(issueIds);
      },
    }),
    [
      batchDeleteMutation,
      batchUpdateMutation,
      openCreateIssue,
      t,
      updateIssue,
      updateIssueMutation.isPending,
    ],
  );

  return { actions, openCreateIssue, moveIssue };
}

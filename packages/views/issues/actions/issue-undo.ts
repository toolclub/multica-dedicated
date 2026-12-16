import { useContext } from "react";
import { QueryClientContext, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import type { BatchUpdateIssuesResponse, Issue, UpdateIssueRequest } from "@multica/core/types";
import {
  BatchUndoError,
  captureIssueUndoGuard,
  findCachedIssue,
  revertBatchIssues,
  revertSingleIssue,
  type IssueUndoGroup,
  type IssueUndoGuard,
} from "@multica/core/issues/undo";
import { getCurrentWsId } from "@multica/core/platform";
import { isWorkflowStatusChange } from "@multica/core/seeyon/workflows";
import { pushWorkspaceUndo } from "../../common/workspace-undo";

/** Read the nearest QueryClient without throwing when rendered outside a provider (e.g. isolated unit tests). */
export function useOptionalQueryClient(): QueryClient | undefined {
  return useContext(QueryClientContext);
}

export type IssueUndoKind =
  | "status"
  | "assignee"
  | "priority"
  | "project"
  | "move"
  | "update";

export interface SingleIssueUndoSnapshot {
  issueId: string;
  revision?: number;
  identifier: string | null;
  kind: IssueUndoKind;
  previousPatch: UpdateIssueRequest;
  guard?: IssueUndoGuard;
}

export interface BatchIssueUndoSnapshot {
  groups: IssueUndoGroup[];
  count: number;
}

const REVERSIBLE_BATCH_FIELDS = [
  "status",
  "priority",
  "assignee_type",
  "assignee_id",
  "project_id",
  "due_date",
  "start_date",
  "parent_issue_id",
] as const;

type ReversibleBatchField = (typeof REVERSIBLE_BATCH_FIELDS)[number];

function hasOwn(obj: object, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(obj, key);
}

/**
 * Snapshot the previous values of reversible fields before a single-issue
 * mutation or drag-and-drop move runs.
 *
 * Undo boundary:
 * - Included: status, assignee, priority, project, and board/list move
 *   (status/assignee/project/parent/position).
 * - Excluded: create/delete flows, text edits (title/description), blockers,
 *   and duplicate links.
 */
export function captureSingleIssueUndoSnapshot(
  qc: QueryClient | undefined,
  wsId: string,
  issueId: string,
  updates: Partial<UpdateIssueRequest>,
  options: { isMove?: boolean; fallbackIssue?: Issue | null } = {},
): SingleIssueUndoSnapshot | null {
  if (!qc) return null;
  // seeyon: restoring a status cannot undo a workflow decision.
  if (isWorkflowStatusChange(qc, wsId, [issueId], updates)) return null;
  const current =
    findCachedIssue(qc, wsId, issueId) ?? options.fallbackIssue ?? undefined;
  if (!current) return null;

  const previousPatch: UpdateIssueRequest = {};
  const changedKinds: IssueUndoKind[] = [];

  if (
    hasOwn(updates, "status") &&
    updates.status !== undefined &&
    updates.status !== current.status
  ) {
    previousPatch.status = current.status;
    changedKinds.push("status");
  }

  const assigneeChanged =
    (updates.assignee_type !== undefined && updates.assignee_type !== current.assignee_type) ||
    (updates.assignee_id !== undefined && updates.assignee_id !== current.assignee_id);
  if (assigneeChanged) {
    previousPatch.assignee_type = current.assignee_type ?? null;
    previousPatch.assignee_id = current.assignee_id ?? null;
    changedKinds.push("assignee");
  }

  if (
    hasOwn(updates, "priority") &&
    updates.priority !== undefined &&
    updates.priority !== current.priority
  ) {
    previousPatch.priority = current.priority;
    changedKinds.push("priority");
  }

  if (
    hasOwn(updates, "project_id") &&
    (updates.project_id ?? null) !== (current.project_id ?? null)
  ) {
    previousPatch.project_id = current.project_id ?? null;
    changedKinds.push("project");
  }

  if (options.isMove) {
    if (
      hasOwn(updates, "parent_issue_id") &&
      (updates.parent_issue_id ?? null) !== (current.parent_issue_id ?? null)
    ) {
      previousPatch.parent_issue_id = current.parent_issue_id ?? null;
    }
    if (
      hasOwn(updates, "position") &&
      updates.position !== undefined &&
      updates.position !== current.position
    ) {
      previousPatch.position = current.position;
    }
  }

  if (Object.keys(previousPatch).length === 0) return null;
  const guard = captureIssueUndoGuard(qc, wsId, current, updates);
  if (guard === null) return null;

  const kind: IssueUndoKind = options.isMove
    ? "move"
    : changedKinds.length === 1
      ? changedKinds[0]!
      : "update";

  return {
    issueId,
    revision: current.revision,
    identifier: current.identifier ?? null,
    kind,
    previousPatch,
    ...(guard && { guard }),
  };
}

/**
 * Snapshot per-issue previous values before a batch update runs, grouped by
 * identical inverse payload so undo issues the minimum number of batch calls.
 */
export function captureBatchIssueUndoSnapshot(
  qc: QueryClient | undefined,
  wsId: string,
  ids: readonly string[],
  updates: Partial<UpdateIssueRequest>,
  issuesHint?: readonly Issue[],
): BatchIssueUndoSnapshot | null {
  if (!qc) return null;
  // seeyon: a partial inverse would misrepresent a mixed batch as undone.
  if (isWorkflowStatusChange(qc, wsId, ids, updates)) return null;
  const fields = REVERSIBLE_BATCH_FIELDS.filter(
    (field) => hasOwn(updates, field) && updates[field] !== undefined,
  );
  if (fields.length === 0 || ids.length === 0) return null;

  const hintById = issuesHint
    ? new Map(issuesHint.map((issue) => [issue.id, issue]))
    : null;

  const grouped = new Map<string, IssueUndoGroup>();
  let count = 0;

  for (const id of ids) {
    const issue = hintById?.get(id) ?? findCachedIssue(qc, wsId, id);
    if (!issue) return null;

    const prev: Record<string, unknown> = {};
    for (const field of fields) {
      const prevVal = readReversibleField(issue, field);
      const nextVal = updates[field] ?? null;
      if (prevVal !== nextVal) prev[field] = prevVal;
    }
    if (Object.keys(prev).length === 0) continue;

    // Keep assignee_type and assignee_id paired so restoring never leaves half a tuple.
    if (hasOwn(prev, "assignee_type") || hasOwn(prev, "assignee_id")) {
      prev.assignee_type = issue.assignee_type ?? null;
      prev.assignee_id = issue.assignee_id ?? null;
    }

    const guard = captureIssueUndoGuard(qc, wsId, issue, updates);
    if (guard === null) return null;
    const key = guard ? id : JSON.stringify(
      Object.keys(prev)
        .sort()
        .map((k) => [k, prev[k]]),
    );
    const existing = grouped.get(key);
    if (existing) {
      existing.ids.push(id);
    } else {
      grouped.set(key, { ids: [id], updates: prev as UpdateIssueRequest, ...(guard && { guard }) });
    }
    count += 1;
  }

  if (count === 0) return null;
  return { groups: [...grouped.values()], count };
}

function readReversibleField(
  issue: Issue,
  field: ReversibleBatchField,
): unknown {
  switch (field) {
    case "status":
      return issue.status;
    case "priority":
      return issue.priority;
    case "assignee_type":
      return issue.assignee_type ?? null;
    case "assignee_id":
      return issue.assignee_id ?? null;
    case "project_id":
      return issue.project_id ?? null;
    case "due_date":
      return issue.due_date ?? null;
    case "start_date":
      return issue.start_date ?? null;
    case "parent_issue_id":
      return issue.parent_issue_id ?? null;
  }
}

export function pushSingleIssueUndo({
  qc,
  wsId,
  snapshot,
  response,
  message,
  undoLabel,
  undoFailedMessage,
}: {
  qc: QueryClient;
  wsId: string;
  snapshot: SingleIssueUndoSnapshot;
  response?: Issue;
  message: string;
  undoLabel: string;
  undoFailedMessage: string;
}): void {
  // A concurrent writer may have made this exact edit first. A successful
  // no-op or an unknown preimage grants no inverse for this client.
  if (response?.previous_revision !== undefined && (
    response.previous_revision === null || response.previous_revision !== snapshot.revision ||
    response.revision !== response.previous_revision + 1
  )) return;
  pushWorkspaceUndo({
    workspaceId: wsId,
    scope: "issue",
    message,
    undoLabel,
    undo: async () => {
      await revertSingleIssue(qc, wsId, snapshot.issueId, snapshot.previousPatch, snapshot.guard);
    },
    onError: (err) => {
      toast.error(
        err instanceof Error && err.message ? err.message : undoFailedMessage,
      );
    },
  });
}

export function pushBatchIssueUndo({
  qc,
  wsId,
  snapshot,
  message,
  undoLabel,
  undoFailedMessage,
  response,
  retryLabel = undoLabel,
  unknownMessage = undoFailedMessage,
  retrying = false,
}: {
  qc: QueryClient;
  wsId: string;
  snapshot: BatchIssueUndoSnapshot;
  message: string;
  undoLabel: string;
  undoFailedMessage: string;
  response?: BatchUpdateIssuesResponse;
  retryLabel?: string;
  unknownMessage?: string;
  retrying?: boolean;
}): void {
  // Someone may have completed an edit between the selection and the write.
  // "unchanged" is a successful outcome, but there is nothing of ours to undo.
  if (response?.results) {
    const changed = new Set(response.results.filter((row) => row.outcome === "updated").map((row) => row.issue_id));
    const groups = snapshot.groups
      .map((group) => ({ ...group, ids: group.ids.filter((id) => changed.has(id)) }))
      .filter((group) => group.ids.length > 0);
    if (!groups.length) {
      toast.success(message);
      return;
    }
    snapshot = { groups, count: groups.reduce((sum, group) => sum + group.ids.length, 0) };
  }
  pushWorkspaceUndo({
    workspaceId: wsId,
    scope: "issue-batch",
    message,
    undoLabel,
    undo: async () => {
      await revertBatchIssues(qc, wsId, snapshot.groups);
    },
    onError: (err) => {
      if (!(err instanceof BatchUndoError)) {
        toast.error(undoFailedMessage);
        return;
      }
      const count = err.retry.reduce((sum, group) => sum + group.ids.length, 0);
      const failure = err.unknown ? unknownMessage : undoFailedMessage;
      const title = `${failure} (${count + err.unknown}/${snapshot.count})`;
      const active = getCurrentWsId();
      if (!count || (active && active !== wsId)) {
        toast.error(title);
        return;
      }
      pushBatchIssueUndo({
        qc, wsId, snapshot: { groups: err.retry, count }, message: title,
        undoLabel: retryLabel, retryLabel, unknownMessage, undoFailedMessage, retrying: true,
      });
    },
  }, retrying ? "error" : "success");
}

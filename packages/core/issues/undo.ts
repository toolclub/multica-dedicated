import type { QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import {
  issueWorkflowKeys,
  resolveProjectWorkflow,
  stepHandlerActor,
  stepHandsOff,
  workflowAllowsStatus,
  workflowStep,
} from "../issue-workflows/queries";
import { projectKeys } from "../projects/queries";
import { workflowUndoIntent } from "../seeyon/workflows/status-undo";
import type {
  BatchUpdateIssuesResponse,
  Issue,
  ListIssueWorkflowsResponse,
  ListProjectsResponse,
  UpdateIssueRequest,
} from "../types";
import {
  applyIssueChange,
  bucketedListEntries,
  flatListEntries,
  invalidateIssueDerivatives,
  invalidateStaleListKeys,
  rollbackIssueChange,
  sidebarListEntries,
  tableRowEntries,
} from "./cache-coordinator";
import { flushIssueProjectionRefresh } from "./projection-refresh";
import { issueKeys } from "./queries";
import { normalizeStatusPatch } from "./status-category";
import { issueChangedDims } from "./surface/membership";
import { reconcileIssueFullSnapshotRevision } from "./ws-updaters";

export interface IssueUndoGuard {
  revision: number;
  projectId: string | null;
  status?: string;
  original: Pick<Issue, "status" | "assignee_type" | "assignee_id">;
  expectedAssignee?: Pick<Issue, "assignee_type" | "assignee_id">;
  returningToHandler?: boolean;
}

/** A project column can change the assignee in either direction. A move to
 * another project can also remap the status without an explicit status edit. */
export function captureIssueUndoGuard(
  qc: QueryClient,
  wsId: string,
  issue: Issue,
  updates: UpdateIssueRequest,
): IssueUndoGuard | undefined | null {
  const projectId = updates.project_id === undefined ? issue.project_id : updates.project_id;
  const moving = projectId !== issue.project_id;
  const changingStatus = updates.status !== undefined && updates.status !== issue.status;
  const changingAssignee =
    (updates.assignee_type !== undefined && updates.assignee_type !== issue.assignee_type) ||
    (updates.assignee_id !== undefined && updates.assignee_id !== issue.assignee_id);
  let returningToHandler: boolean | undefined = false;
  let expectedAssignee: IssueUndoGuard["expectedAssignee"];
  if (changingAssignee) {
    expectedAssignee = {
      assignee_type: updates.assignee_type === undefined ? issue.assignee_type : updates.assignee_type,
      assignee_id: updates.assignee_id === undefined ? issue.assignee_id : updates.assignee_id,
    };
  } else {
    if (!projectId || (!moving && !changingStatus)) return undefined;
    const project = qc.getQueryData<ListProjectsResponse>(projectKeys.list(wsId))
      ?.projects.find((p) => p.id === projectId);
    const workflows = qc.getQueryData<ListIssueWorkflowsResponse>(issueWorkflowKeys.list(wsId))?.workflows;
    const flow = project?.workflow_id && !workflows?.some((workflow) => workflow.id === project.workflow_id)
      ? null
      : resolveProjectWorkflow(workflows, project);
    const target = workflowStep(flow, updates.status ?? issue.status);
    if (moving) {
      const keepsStatus = updates.status || flow?.is_default || (flow && workflowAllowsStatus(flow, issue.status));
      if (!updates.enter_workflow_step && keepsStatus) return undefined;
    } else {
      returningToHandler = flow ? stepHandsOff(workflowStep(flow, issue.status)) : undefined;
      if (returningToHandler === false && !stepHandsOff(target)) return undefined;
    }
    const handler = target?.handler.type === "creator"
      ? { type: issue.creator_type, id: issue.creator_id }
      : stepHandlerActor(target, project);
    if (handler) {
      expectedAssignee = { assignee_type: handler.type, assignee_id: handler.id };
    } else if (flow && !updates.enter_workflow_step) {
      expectedAssignee = { assignee_type: issue.assignee_type, assignee_id: issue.assignee_id };
    }
  }
  // A changed issue advances exactly one revision, including an automatic
  // handoff. Without a baseline an old server cannot distinguish a later edit.
  if (!issue.revision) return null;
  return {
    revision: issue.revision + 1,
    projectId,
    status: updates.status ?? (moving ? undefined : issue.status),
    expectedAssignee,
    original: {
      status: issue.status,
      assignee_type: issue.assignee_type,
      assignee_id: issue.assignee_id,
    },
    returningToHandler,
  };
}

class IssueUndoConflict extends Error {}

async function guardedUndoPatch(
  wsId: string, id: string, patch: UpdateIssueRequest, guard: IssueUndoGuard,
): Promise<UpdateIssueRequest> {
  const current = await api.getIssue(id);
  const { original, expectedAssignee } = guard;
  const reassigned = current.assignee_type !== original.assignee_type ||
    current.assignee_id !== original.assignee_id;
  if (current.workspace_id !== wsId || current.id !== id ||
      current.revision !== guard.revision || current.project_id !== guard.projectId ||
      (guard.status !== undefined && current.status !== guard.status) ||
      (reassigned && expectedAssignee && (current.assignee_type !== expectedAssignee.assignee_type ||
        current.assignee_id !== expectedAssignee.assignee_id))) {
    throw new IssueUndoConflict();
  }
  const updates = { ...patch, expected_revision: current.revision };
  if (current.status !== original.status) updates.status = original.status;
  // Explicit assignee fields suppress another handoff on the way back.
  // Otherwise leave an unchanged assignee out of permission checks.
  if (reassigned || (guard.returningToHandler ?? (await api.previewWorkflowHandoff(id, original.status)).handoff)) {
    updates.assignee_type = original.assignee_type;
    updates.assignee_id = original.assignee_id;
  }
  return updates;
}

/**
 * Locate an issue in any loaded TanStack Query cache for `wsId`.
 * Used before optimistic writes to capture reversible undo snapshots without
 * coupling callers to which surface owns the issue row.
 */
export function findCachedIssue(
  qc: QueryClient | undefined,
  wsId: string,
  issueId: string,
): Issue | undefined {
  if (!qc) return undefined;
  const detail = qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId));
  if (detail) return detail;
  for (const [, cache] of bucketedListEntries(qc, wsId)) {
    for (const bucket of Object.values(cache.byStatus)) {
      if (!bucket) continue;
      const match = bucket.issues.find((issue) => issue.id === issueId);
      if (match) return match;
    }
  }
  for (const [, cache] of flatListEntries(qc, wsId)) {
    for (const page of cache.pages) {
      const match = page.issues.find((issue) => issue.id === issueId);
      if (match) return match;
    }
  }
  for (const [, cache] of tableRowEntries(qc, wsId)) {
    const match = cache.rows.find((row) => row.issue.id === issueId);
    if (match) return match.issue;
  }
  for (const [, cache] of sidebarListEntries(qc, wsId)) {
    const match = cache.issues.find((issue) => issue.id === issueId);
    if (match) return match;
  }
  const childrenCaches = qc.getQueriesData<Issue[]>({
    queryKey: [...issueKeys.all(wsId), "children"],
  });
  for (const [, children] of childrenCaches) {
    const match = children?.find((issue) => issue.id === issueId);
    if (match) return match;
  }
  return undefined;
}

/**
 * Revert a single reversible issue write from a workspace undo entry.
 *
 * Plain async function rather than a hook so it remains valid after the
 * component that made the forward write unmounts (e.g., closing a picker,
 * leaving a detail page, or switching views). Passes `suppress_run: true` so
 * undoing an assignment or status change never spawns a fresh agent run.
 */
export async function revertSingleIssue(
  qc: QueryClient,
  wsId: string,
  id: string,
  previousPatch: UpdateIssueRequest,
  guard?: IssueUndoGuard,
): Promise<Issue> {
  if (guard) previousPatch = await guardedUndoPatch(wsId, id, previousPatch, guard);
  const {
    suppress_run: _suppressRun,
    stop_previous_assignee_runs: _stopPreviousAssigneeRuns,
    enter_workflow_step: _enterWorkflowStep,
    duplicate_of_issue_id: _duplicateOfIssueId,
    description: _description,
    description_base: _descriptionBase,
    blocked_by: _blockedBy,
    remove_blocked_by: _removeBlockedBy,
    title_base: _titleBase,
    expected_revision: _expectedRevision,
    ...optimisticPatch
  } = previousPatch;

  void qc.cancelQueries({ queryKey: issueKeys.list(wsId) });
  void qc.cancelQueries({ queryKey: issueKeys.myAll(wsId) });
  void qc.cancelQueries({ queryKey: issueKeys.flatAll(wsId) });
  void qc.cancelQueries({ queryKey: issueKeys.tableAll(wsId) });

  const prevDetail = qc.getQueryData<Issue>(issueKeys.detail(wsId, id));
  const change = applyIssueChange(qc, wsId, id, optimisticPatch as Partial<Issue>, {
    changed: issueChangedDims(optimisticPatch, prevDetail),
    baseIssue: prevDetail,
  });

  // Keep the parent's sub-issues cache in sync (mirrors `useUpdateIssue`), so
  // undoing an edit made from `SubIssueRow` updates the parent detail page in 0ms.
  let parentId: string | null =
    prevDetail?.parent_issue_id ??
    change.prevIssue?.parent_issue_id ??
    null;
  if (!parentId) {
    const childrenCaches = qc.getQueriesData<Issue[]>({
      queryKey: [...issueKeys.all(wsId), "children"],
    });
    for (const [key, data] of childrenCaches) {
      if (!data?.some((c) => c.id === id)) continue;
      const candidate = key[key.length - 1];
      if (typeof candidate === "string") {
        parentId = candidate;
        break;
      }
    }
  }
  const prevChildren = parentId
    ? qc.getQueryData<Issue[]>(issueKeys.children(wsId, parentId))
    : undefined;
  const detachedFromParent =
    parentId !== null &&
    Object.prototype.hasOwnProperty.call(previousPatch, "parent_issue_id") &&
    previousPatch.parent_issue_id !== parentId;
  if (parentId) {
    const normalizedPatch = normalizeStatusPatch(optimisticPatch);
    qc.setQueryData<Issue[]>(
      issueKeys.children(wsId, parentId),
      (old) =>
        detachedFromParent
          ? old?.filter((c) => c.id !== id)
          : old?.map((c) => (c.id === id ? { ...c, ...normalizedPatch } : c)),
    );
  }

  try {
    const serverIssue = await api.updateIssue(id, {
      ...previousPatch,
      // seeyon: suppress_run alone does not prevent workflow acceptance.
      ...workflowUndoIntent(previousPatch),
      suppress_run: true,
    });
    const { properties: _staleBag, previous_revision: _writeBaseline, ...reconcilable } = serverIssue;
    const reconcile = applyIssueChange(
      qc,
      wsId,
      serverIssue.id,
      reconcilable as typeof serverIssue,
      {
        changed: issueChangedDims(previousPatch, serverIssue),
        baseIssue: serverIssue,
        acceptCurrent: (current) =>
          current.revision === undefined ||
          (serverIssue.revision !== undefined &&
            serverIssue.revision > current.revision),
      },
    );
    if (parentId && !detachedFromParent) {
      qc.setQueryData<Issue[]>(
        issueKeys.children(wsId, parentId),
        (old) => old?.map((c) => (c.id === serverIssue.id ? { ...c, ...reconcilable } : c)),
      );
    }
    reconcileIssueFullSnapshotRevision(qc, wsId, serverIssue.id, serverIssue.revision);
    invalidateStaleListKeys(qc, reconcile.staleKeys);
    return serverIssue;
  } catch (err) {
    rollbackIssueChange(qc, wsId, id, change);
    if (parentId && prevChildren !== undefined) {
      qc.setQueryData(issueKeys.children(wsId, parentId), prevChildren);
    }
    void qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, id) });
    void qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.myAll(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.flatAll(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
    if (parentId) {
      void qc.invalidateQueries({ queryKey: issueKeys.children(wsId, parentId) });
    }
    throw err;
  } finally {
    invalidateIssueDerivatives(qc, wsId, {
      statusOrProjectChanged:
        previousPatch.status !== undefined ||
        Object.prototype.hasOwnProperty.call(previousPatch, "project_id"),
    });
    void qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
    if (parentId) {
      void qc.invalidateQueries({ queryKey: issueKeys.children(wsId, parentId) });
      void qc.invalidateQueries({ queryKey: issueKeys.childProgress(wsId) });
    }
    const newParentId = previousPatch.parent_issue_id;
    if (newParentId && newParentId !== parentId) {
      void qc.invalidateQueries({ queryKey: issueKeys.children(wsId, newParentId) });
      void qc.invalidateQueries({ queryKey: issueKeys.childProgress(wsId) });
    }
    if (parentId || newParentId) {
      void qc.invalidateQueries({ queryKey: issueKeys.childrenByParentsAll(wsId) });
    }
    invalidateStaleListKeys(qc, change.staleKeys);
    flushIssueProjectionRefresh(qc, wsId);
  }
}

export interface IssueUndoGroup {
  ids: string[];
  updates: UpdateIssueRequest;
  guard?: IssueUndoGuard;
}

export class BatchUndoError extends Error {
  constructor(readonly retry: IssueUndoGroup[], readonly unknown: number) {
    super();
  }
}

// A short legacy count cannot tell us which IDs to retry. Only retry IDs
// explicitly skipped by a complete receipt, never already restored issues.
function skippedUndoIds(ids: string[], response: BatchUpdateIssuesResponse): string[] | null {
  if (response.unconfirmed || response.dry_run) return null;
  const { results, updated, errors = [] } = response;
  if (!results) {
    if (updated === ids.length && !errors.length) return [];
    if (!updated) return ids;
    return null;
  }
  const pending = new Set(ids);
  const skipped: string[] = [];
  for (const result of results) {
    if (!pending.delete(result.issue_id)) return null;
    if (result.outcome === "skipped") skipped.push(result.issue_id);
    else if (result.outcome !== "updated" && result.outcome !== "unchanged") return null;
  }
  if (pending.size || updated !== ids.length - skipped.length ||
      errors.some(({ issueId }) => !skipped.includes(issueId))) return null;
  return skipped;
}

/** Single-issue writes support expected_revision. Batch writes do not. */
async function revertGroup(wsId: string, group: IssueUndoGroup): Promise<string[] | null> {
  const { ids, updates, guard } = group;
  if (guard) {
    const id = ids[0]!;
    const patch = await guardedUndoPatch(wsId, id, updates, guard);
    await api.updateIssue(id, { ...patch, ...workflowUndoIntent(patch), suppress_run: true });
    return [];
  }
  return skippedUndoIds(ids, await api.batchUpdateIssues(ids, {
    ...updates,
    ...workflowUndoIntent(updates),
    suppress_run: true,
  }));
}

export async function revertBatchIssues(
  qc: QueryClient,
  wsId: string,
  groups: readonly IssueUndoGroup[],
): Promise<void> {
  if (groups.length === 0) return;
  const allIds = groups.flatMap((group) => group.ids);
  const statusOrProjectChanged = groups.some(
    (group) =>
      group.updates.status !== undefined ||
      Object.prototype.hasOwnProperty.call(group.updates, "project_id"),
  );
  try {
    const retry: IssueUndoGroup[] = [];
    let unknown = 0;
    // A selection can have hundreds of distinct handoffs. Bound the fan-out
    // and wait for every write before invalidating projections.
    for (let i = 0; i < groups.length; i += 6) {
      const chunk = groups.slice(i, i + 6);
      const results = await Promise.allSettled(chunk.map((group) => revertGroup(wsId, group)));
      results.forEach((result, index) => {
        const group = chunk[index]!;
        if (result.status === "rejected" || result.value === null) unknown += group.ids.length;
        else if (result.value.length) retry.push({ ...group, ids: result.value });
      });
    }
    if (unknown || retry.length) throw new BatchUndoError(retry, unknown);
  } finally {
    void qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.myAll(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.flatAll(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
    void qc.invalidateQueries({ queryKey: [...issueKeys.all(wsId), "children"] });
    void qc.invalidateQueries({ queryKey: issueKeys.childProgress(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.childrenByParentsAll(wsId) });
    for (const id of allIds) {
      void qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, id) });
    }
    invalidateIssueDerivatives(qc, wsId, { statusOrProjectChanged });
    flushIssueProjectionRefresh(qc, wsId);
  }
}

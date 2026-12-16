import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { workflowKeys } from "@multica/core/seeyon/workflows";
import { issueKeys } from "@multica/core/issues/queries";
import { workspaceUndoStack } from "@multica/core/undo";
import { issueWorkflowKeys } from "@multica/core/issue-workflows/queries";
import { projectKeys } from "@multica/core/projects/queries";
import type { Issue, UpdateIssueRequest } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import { getTestResources, renderWithI18n } from "../../test/i18n";
import {
  captureBatchIssueUndoSnapshot,
  captureSingleIssueUndoSnapshot,
  pushBatchIssueUndo,
  pushSingleIssueUndo,
} from "./issue-undo";
import { useIssueSurfaceActions } from "../surface/use-issue-surface-actions";

vi.mock("sonner", () => {
  let seq = 0;
  return {
    toast: {
      success: vi.fn(() => ++seq),
      error: vi.fn(),
      dismiss: vi.fn(),
    },
  };
});

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

const WS = "ws-1";

function makeIssue(overrides: Partial<Issue> = {}): Issue {
  return {
    id: "issue-1",
    workspace_id: WS,
    identifier: "MUL-1",
    number: 1,
    title: "Fix undo",
    description: null,
    status: "todo",
    priority: "medium",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: "proj-1",
    position: 100,
    due_date: null,
    start_date: null,
    stage: null,
    metadata: {},
    properties: {},
    revision: 1,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

describe("issue-undo", () => {
  let qc: QueryClient;

  beforeEach(() => {
    vi.clearAllMocks();
    workspaceUndoStack.clear();
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    qc.setQueryData(projectKeys.list(WS), { projects: [{ id: "proj-1" }] });
    qc.setQueryData(issueWorkflowKeys.list(WS), { workflows: [{ is_default: true, steps: [] }] });
  });

  it("captures only reversible fields and skips no-op or non-reversible text edits", () => {
    const issue = makeIssue();
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);

    expect(captureSingleIssueUndoSnapshot(qc, WS, issue.id, { title: "New title" })).toBeNull();
    expect(captureSingleIssueUndoSnapshot(qc, WS, issue.id, { status: "todo" })).toBeNull();

    const statusSnap = captureSingleIssueUndoSnapshot(qc, WS, issue.id, { status: "done" });
    expect(statusSnap).toEqual({
      issueId: issue.id,
      revision: issue.revision,
      identifier: "MUL-1",
      kind: "status",
      previousPatch: { status: "todo" },
    });

    const moveSnap = captureSingleIssueUndoSnapshot(
      qc,
      WS,
      issue.id,
      { status: "in_progress", position: 250 },
      { isMove: true },
    );
    expect(moveSnap).toEqual({
      issueId: issue.id,
      revision: issue.revision,
      identifier: "MUL-1",
      kind: "move",
      previousPatch: { status: "todo", position: 100 },
    });
  });

  it("never replays a managed status as an ordinary inverse patch, including moves and mixed batches", () => {
    const issue = makeIssue({ status: "done", parent_issue_id: "parent" });
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);
    const reopen = { status: "in_progress", workflow_status_intent: "advance" as const };
    expect(captureSingleIssueUndoSnapshot(qc, WS, issue.id, reopen)).toBeNull();
    expect(captureSingleIssueUndoSnapshot(qc, WS, issue.id, { ...reopen, position: 250 }, { isMove: true })).toBeNull();
    const other = makeIssue({ id: "other" });
    expect(captureBatchIssueUndoSnapshot(qc, WS, [issue.id, other.id], {
      status: "in_progress", workflow_observations: { [issue.id]: reopen },
    }, [issue, other])).toBeNull();

    // Leaving deferred Done has no explicit intent. Undoing that transition
    // with plain Done would accept a delivery the member has not reviewed.
    qc.setQueryData([...workflowKeys.statusContexts(WS), [issue.id]], [
      { issue_id: issue.id, status_disposition: "deferred" },
    ]);
    expect(captureSingleIssueUndoSnapshot(qc, WS, issue.id, { status: "in_progress" })).toBeNull();
    expect(captureBatchIssueUndoSnapshot(qc, WS, [issue.id, other.id], { status: "in_progress" }, [issue, other])).toBeNull();
    expect(captureSingleIssueUndoSnapshot(qc, WS, issue.id, { priority: "high" })).not.toBeNull();
    expect(captureSingleIssueUndoSnapshot(qc, WS, other.id, { status: "done" }, { fallbackIssue: other })).not.toBeNull();
  });

  it("survives caller unmount and reverts single issue update with suppress_run: true", async () => {
    const issue = makeIssue({ status: "todo", priority: "low" });
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);

    let resolveForward!: (updated: Issue) => void;
    const updateIssue = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise<Issue>((resolve) => {
            resolveForward = resolve;
          }),
      )
      .mockImplementationOnce(async (_id: string, patch: Record<string, unknown>) => ({
        ...issue,
        ...patch,
        revision: 3,
      }));

    setApiInstance({ updateIssue } as unknown as ApiClient);

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    // Mount hook inside i18n provider via renderWithI18n wrapper
    let controller!: ReturnType<typeof useIssueSurfaceActions>;
    function Harness() {
      controller = useIssueSurfaceActions({ createDefaults: {} });
      return null;
    }
    const view = renderWithI18n(wrapper({ children: <Harness /> }));

    act(() => {
      controller.actions.updateIssue(issue.id, { status: "in_progress" });
    });

    // Unmount caller BEFORE the forward write settles.
    await waitFor(() => expect(updateIssue).toHaveBeenCalledTimes(1));
    view.unmount();

    await act(async () => {
      resolveForward({ ...issue, status: "in_progress", revision: 2 });
    });

    await waitFor(() => expect(workspaceUndoStack.hasUndo(WS)).toBe(true));
    expect(toast.success).toHaveBeenCalledTimes(1);

    await act(async () => {
      await workspaceUndoStack.undoLatest(WS);
    });

    expect(updateIssue).toHaveBeenNthCalledWith(2, issue.id, {
      status: "todo",
      suppress_run: true,
      workflow_status_intent: "status_only",
    });
    expect(qc.getQueryData<Issue>(issueKeys.detail(WS, issue.id))?.status).toBe("todo");
  });

  it.each([
    { previous_revision: 2, revision: 2, undo: false },
    { previous_revision: 2, revision: 3, undo: false },
    { previous_revision: 1, revision: 1, undo: false },
    { previous_revision: null, revision: 2, undo: false },
    { previous_revision: 1, revision: 2, undo: true },
    { previous_revision: undefined, revision: 2, undo: true },
  ])("checks the locked baseline before offering assignment undo %#", async ({ previous_revision, revision, undo }) => {
    const issue = makeIssue({ revision: 1 });
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);
    const assignment = { assignee_type: "member" as const, assignee_id: "C" };
    const updateIssue = vi.fn().mockResolvedValue({ ...issue, ...assignment, previous_revision, revision });
    setApiInstance({ updateIssue } as unknown as ApiClient);
    const { result } = renderHook(() => useIssueSurfaceActions({ createDefaults: {} }), {
      wrapper: ({ children }) => (
        <I18nProvider locale="en" resources={getTestResources()}>
          <QueryClientProvider client={qc}>{children}</QueryClientProvider>
        </I18nProvider>
      ),
    });
    const settled = vi.fn();
    act(() => result.current.actions.updateIssue(issue.id, assignment, { onSettled: settled }));
    await waitFor(() => expect(settled).toHaveBeenCalled());
    expect(updateIssue).toHaveBeenCalledWith(issue.id, assignment);
    expect(workspaceUndoStack.hasUndo(WS)).toBe(undo);
  });

  it("groups heterogeneous previous batch values and restores each issue on undo", async () => {
    const i1 = makeIssue({ id: "i1", status: "todo", priority: "low" });
    const i2 = makeIssue({ id: "i2", status: "in_progress", priority: "high" });
    const i3 = makeIssue({ id: "i3", status: "todo", priority: "urgent" });
    const batchUpdateIssues = vi.fn().mockResolvedValue({ updated: 2 });
    setApiInstance({ batchUpdateIssues } as unknown as ApiClient);

    const snapshot = captureBatchIssueUndoSnapshot(
      qc,
      WS,
      ["i1", "i2", "i3"],
      { status: "done" },
      [i1, i2, i3],
    );
    expect(snapshot).not.toBeNull();
    expect(snapshot?.groups).toHaveLength(2);

    pushBatchIssueUndo({
      qc,
      wsId: WS,
      snapshot: snapshot!,
      message: "Updated 3 issues",
      undoLabel: "Undo",
      undoFailedMessage: "Failed to undo change",
    });

    await workspaceUndoStack.undoLatest(WS);

    expect(batchUpdateIssues).toHaveBeenCalledTimes(2);
    expect(batchUpdateIssues).toHaveBeenCalledWith(["i1", "i3"], {
      status: "todo",
      suppress_run: true,
      workflow_status_intent: "status_only",
    });
    expect(batchUpdateIssues).toHaveBeenCalledWith(["i2"], {
      status: "in_progress",
      suppress_run: true,
      workflow_status_intent: "status_only",
    });
  });

  it("records undo for board/list drag-and-drop moveIssue and restores previous status and position", async () => {
    const issue = makeIssue({ id: "i-drag", status: "todo", position: 42 });
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);

    const moveIssue = vi.fn(async () => ({ ...issue, status: "in_progress", position: 99, revision: 2 }));
    const updateIssue = vi.fn(async (_id: string, patch: Record<string, unknown>) => ({
      ...issue,
      ...patch,
      revision: 3,
    }));
    setApiInstance({ moveIssue, updateIssue } as unknown as ApiClient);

    const { result } = renderHook(
      () => useIssueSurfaceActions({ createDefaults: {} }),
      {
        wrapper: ({ children }: { children: ReactNode }) => (
          <QueryClientProvider client={qc}>{children}</QueryClientProvider>
        ),
      },
    );

    const onSettled = vi.fn();
    act(() => {
      result.current.moveIssue(
        issue.id,
        { status: "in_progress", position: 99, before_id: "a", after_id: "b" },
        onSettled,
      );
    });

    await waitFor(() => expect(workspaceUndoStack.hasUndo(WS)).toBe(true));
    expect(onSettled).toHaveBeenCalledTimes(1);

    await act(async () => {
      await workspaceUndoStack.undoLatest(WS);
    });

    expect(updateIssue).toHaveBeenCalledWith(issue.id, {
      status: "todo",
      position: 42,
      suppress_run: true,
      workflow_status_intent: "status_only",
    });
  });

  it("optimistically patches, invalidates, and rolls back parent children cache when undoing a sub-issue edit", async () => {
    const parentId = "parent-1";
    const child = makeIssue({
      id: "child-1",
      parent_issue_id: parentId,
      status: "todo",
      priority: "low",
    });
    // Sub-issue exists only in parent's children cache (e.g. SubIssueRow on parent detail page)
    qc.setQueryData<Issue[]>(issueKeys.children(WS, parentId), [child]);

    const snapshot = captureSingleIssueUndoSnapshot(qc, WS, child.id, { status: "done" });
    expect(snapshot).not.toBeNull();
    // Simulate forward update having landed in children cache
    qc.setQueryData<Issue[]>(issueKeys.children(WS, parentId), [{ ...child, status: "done" }]);

    let resolveUndo!: (v: Issue) => void;
    const updateIssue = vi.fn(
      () =>
        new Promise<Issue>((res) => {
          resolveUndo = res;
        }),
    );
    setApiInstance({ updateIssue } as unknown as ApiClient);
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");

    pushSingleIssueUndo({
      qc,
      wsId: WS,
      snapshot: snapshot!,
      message: "Status updated",
      undoLabel: "Undo",
      undoFailedMessage: "Failed to undo",
    });

    const undoPromise = workspaceUndoStack.undoLatest(WS);
    // 0ms optimistic revert in parent's children cache before server resolves
    expect(qc.getQueryData<Issue[]>(issueKeys.children(WS, parentId))?.[0]?.status).toBe("todo");

    resolveUndo({ ...child, status: "todo", revision: 2 });
    await undoPromise;

    expect(updateIssue).toHaveBeenCalledWith(child.id, {
      status: "todo",
      suppress_run: true,
      workflow_status_intent: "status_only",
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: issueKeys.children(WS, parentId),
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: issueKeys.childProgress(WS),
    });

    // Failure rolls back children cache to pre-undo status
    qc.setQueryData<Issue[]>(issueKeys.children(WS, parentId), [{ ...child, status: "done" }]);
    const failingUpdate = vi.fn().mockRejectedValue(new Error("boom"));
    setApiInstance({ updateIssue: failingUpdate } as unknown as ApiClient);
    pushSingleIssueUndo({
      qc,
      wsId: WS,
      snapshot: snapshot!,
      message: "Status updated",
      undoLabel: "Undo",
      undoFailedMessage: "Failed to undo",
    });

    await workspaceUndoStack.undoLatest(WS);
    expect(qc.getQueryData<Issue[]>(issueKeys.children(WS, parentId))?.[0]?.status).toBe("done");
  });

  function setupHandoff(source = false) {
    qc.setQueryData(projectKeys.list(WS), { projects: [{ id: "proj-1", workflow_id: "wf" }] });
    qc.setQueryData(issueWorkflowKeys.list(WS), {
      workflows: [{ id: "wf", steps: ["todo", "in_progress"].map(status_key => ({
        status_key, handler: status_key === (source ? "todo" : "in_progress")
          ? { type: "member", id: "receiver" } : { type: "none" },
      })) }],
    });
  }

  function pushBatch(issues: Issue[], updates: UpdateIssueRequest) {
    const snapshot = captureBatchIssueUndoSnapshot(qc, WS, issues.map(i => i.id), updates, issues);
    expect(snapshot).not.toBeNull();
    pushBatchIssueUndo({
      qc, wsId: WS, snapshot: snapshot!, message: "Updated", undoLabel: "Undo",
      undoFailedMessage: "Failed to undo change",
    });
  }

  it.each(["source", "target"])("restores each original assignee when the %s column hands off", async (column) => {
    const source = column === "source";
    setupHandoff(source);
    const issues = [
      makeIssue({ id: "a", assignee_type: "member", assignee_id: "one" }),
      makeIssue({ id: "b" }),
    ];
    const getIssue = vi.fn(async (id: string) => ({
      ...issues.find(i => i.id === id)!, revision: 2, status: "in_progress",
      ...(!source && { assignee_type: "member", assignee_id: "receiver" }),
    }));
    const updateIssue = vi.fn(async (id: string) => issues.find(i => i.id === id));
    setApiInstance({ getIssue, updateIssue } as unknown as ApiClient);
    pushBatch(issues, { status: "in_progress" });
    expect(await workspaceUndoStack.undoLatest(WS)).toBe(true);
    for (const issue of issues) {
      expect(updateIssue).toHaveBeenCalledWith(issue.id, {
        status: "todo", assignee_type: issue.assignee_type, assignee_id: issue.assignee_id,
        expected_revision: 2, suppress_run: true, workflow_status_intent: "status_only",
      });
    }
  });

  it.each([
    { revision: 2, assignee_id: "colleague" },
    { revision: 3, assignee_id: "receiver" },
  ])("refuses to undo a drag with an unexpected assignee or revision %#", async (after) => {
    setupHandoff();
    const issue = makeIssue();
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);
    const snapshot = captureSingleIssueUndoSnapshot(qc, WS, issue.id, { status: "in_progress", position: 5 }, { isMove: true });
    const updateIssue = vi.fn();
    const getIssue = vi.fn().mockResolvedValue({
      ...issue, status: "in_progress", assignee_type: "member", ...after,
    });
    setApiInstance({ getIssue, updateIssue } as unknown as ApiClient);
    pushSingleIssueUndo({ qc, wsId: WS, snapshot: snapshot!, message: "Moved", undoLabel: "Undo", undoFailedMessage: "Undo failed" });
    expect(await workspaceUndoStack.undoLatest(WS)).toBe(false);
    expect(updateIssue).not.toHaveBeenCalled();
    expect(toast.error).toHaveBeenCalled();
  });

  it("checks the return step when the project workflow had not yet loaded", async () => {
    const issue = makeIssue({ project_id: "unknown" });
    const getIssue = vi.fn().mockResolvedValue({ ...issue, revision: 2, status: "in_progress" });
    const previewWorkflowHandoff = vi.fn().mockResolvedValue({ handoff: false });
    const updateIssue = vi.fn().mockResolvedValue(issue);
    setApiInstance({ getIssue, updateIssue, previewWorkflowHandoff } as unknown as ApiClient);
    pushBatch([issue], { status: "in_progress" });
    expect(await workspaceUndoStack.undoLatest(WS)).toBe(true);
    expect(previewWorkflowHandoff).toHaveBeenCalledWith(issue.id, "todo");
    expect(updateIssue).toHaveBeenCalledWith(issue.id, {
      status: "todo", suppress_run: true, expected_revision: 2, workflow_status_intent: "status_only",
    });
  });

  it("does not offer to restore a handoff without an issue revision", () => {
    setupHandoff();
    const issue = makeIssue({ revision: undefined });
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);
    expect(captureSingleIssueUndoSnapshot(qc, WS, issue.id, { status: "in_progress" })).toBeNull();
    expect(captureBatchIssueUndoSnapshot(qc, WS, [issue.id], { status: "in_progress" })).toBeNull();
    expect(captureSingleIssueUndoSnapshot(qc, WS, issue.id, { priority: "high" })).not.toBeNull();
  });

  it("omits an unchanged assignee when the forward handoff did not assign anyone", async () => {
    setupHandoff();
    const issue = makeIssue({ assignee_type: "member", assignee_id: "one" });
    const getIssue = vi.fn().mockResolvedValue({ ...issue, revision: 2, status: "in_progress" });
    const updateIssue = vi.fn().mockResolvedValue(issue);
    setApiInstance({ getIssue, updateIssue } as unknown as ApiClient);
    pushBatch([issue], { status: "in_progress" });
    expect(await workspaceUndoStack.undoLatest(WS)).toBe(true);
    expect(updateIssue).toHaveBeenCalledWith(issue.id, {
      expected_revision: 2, status: "todo", suppress_run: true, workflow_status_intent: "status_only",
    });
  });

  it("restores an implicit status remap on an administrative project move", async () => {
    setupHandoff();
    const issue = makeIssue({ project_id: "old", status: "in_review" });
    const getIssue = vi.fn().mockResolvedValue({ ...issue, revision: 2, status: "todo", project_id: "proj-1" });
    const updateIssue = vi.fn().mockResolvedValue(issue);
    setApiInstance({ getIssue, updateIssue } as unknown as ApiClient);
    pushBatch([issue], { project_id: "proj-1" });
    expect(await workspaceUndoStack.undoLatest(WS)).toBe(true);
    expect(updateIssue).toHaveBeenCalledWith(issue.id, {
      project_id: "old", expected_revision: 2, status: "in_review", suppress_run: true, workflow_status_intent: "status_only",
    });
  });

  it("retries only skipped IDs across inverse groups, leaving successes alone", async () => {
    const issues = [makeIssue({ id: "a" }), makeIssue({ id: "b" }), makeIssue({ id: "c", priority: "low" })];
    const batchUpdateIssues = vi.fn()
      .mockResolvedValueOnce({ updated: 1, results: [
        { issue_id: "a", outcome: "updated" }, { issue_id: "b", outcome: "skipped", code: "workflow_rejected" },
      ] })
      .mockResolvedValueOnce({ updated: 1, results: [{ issue_id: "c", outcome: "unchanged" }] })
      .mockResolvedValueOnce({ updated: 1 });
    setApiInstance({ batchUpdateIssues } as unknown as ApiClient);
    pushBatch(issues, { priority: "high" });
    expect(await workspaceUndoStack.undoLatest(WS)).toBe(false);
    expect(toast.error).toHaveBeenCalled();
    expect(await workspaceUndoStack.undoLatest(WS)).toBe(true);
    expect(batchUpdateIssues).toHaveBeenCalledTimes(3);
    expect(batchUpdateIssues).toHaveBeenLastCalledWith(["b"], { priority: "medium", suppress_run: true });
    expect(workspaceUndoStack.hasUndo(WS)).toBe(false);
  });
});

import { describe, it, expect, beforeEach, vi } from "vitest";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import { ApiError } from "@multica/core/api";
import type { Issue, UpdateIssueRequest } from "@multica/core/types";
import { BatchActionToolbar } from "./batch-action-toolbar";

// MUL-4155: batch status changes must apply directly (no run-confirm modal),
// while agent/squad assignment still confirms and delete still confirms. These
// tests drive the pickers' onUpdate callbacks and assert which path is taken.

const selection = vi.hoisted(() => ({
  selectedIds: new Set<string>(),
  clear: vi.fn(),
  toggle: vi.fn(),
  select: vi.fn(),
  deselect: vi.fn(),
}));
const deletionPolicy = vi.hoisted(() => ({ allowed: true }));
vi.mock("@multica/core/issues/use-issue-deletion", () => ({
  useIssueDeletion: () => ({ canDelete: () => deletionPolicy.allowed, offersDelete: true }),
}));
vi.mock("@multica/core/permissions", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/permissions")>()),
  useIsGuest: () => false,
}));

vi.mock("@multica/core/issues/stores/selection-store", () => ({
  useIssueSelectionStore: (selector: (s: typeof selection) => unknown) => selector(selection),
}));

const batchUpdate = vi.hoisted(() => vi.fn().mockResolvedValue({ updated: 1 }));
const batchDelete = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
vi.mock("@multica/core/issues/mutations", () => ({
  useBatchUpdateIssues: () => ({ mutateAsync: batchUpdate, isPending: false }),
  useBatchDeleteIssues: () => ({ mutateAsync: batchDelete, isPending: false }),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/issue-workflows", () => ({
  useIssueWorkflows: () => ({ workflows: [] }),
  sharedWorkflowStatusKeys: () => null,
}));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: () => ({ data: [] }),
  useQueryClient: () => ({fetchQuery: async () => ({enabled:false})}),
}));

const openModal = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/modals", () => ({
  useModalStore: (selector: (s: { open: typeof openModal }) => unknown) => selector({ open: openModal }),
}));

vi.mock("../../i18n", async () => {
  const workflow=(await import("../../locales/en/workflowOrchestration.json")).default;
  return {useT:(namespace?:string)=>namespace === "workflowOrchestration"
    ? {t:(selector:(copy:typeof workflow)=>string,values?:{count:number})=>selector(workflow).replace("{{count}}",String(values?.count ?? ""))}
    : {
    t: (select: (keys: unknown) => unknown) => {
      const path: string[] = [];
      const keys: unknown = new Proxy({}, { get: (_target, key) => (path.push(String(key)), keys) });
      select(keys);
      return path.join(".");
    },
  }};
});
const toast = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn() }));
vi.mock("sonner", () => ({ toast }));

// Interactive picker stubs: each renders buttons that fire the real onUpdate the
// toolbar passes in, so we exercise handleBatchStatus / handleBatchAssignee.
const ACTIVE_STATUSES = ["todo", "in_progress", "in_review", "blocked"] as const;
const TERMINAL_STATUSES = ["done", "cancelled"] as const;
vi.mock("./pickers", () => ({
  StatusPicker: ({ onUpdate }: { onUpdate: (u: Partial<UpdateIssueRequest>) => void }) => (
    <div>
      {[...ACTIVE_STATUSES, ...TERMINAL_STATUSES, "backlog"].map((s) => (
        <button
          key={s}
          data-testid={`status-${s}`}
          onClick={() => onUpdate({ status: s as UpdateIssueRequest["status"] })}
        />
      ))}
    </div>
  ),
  PriorityPicker: () => <div data-testid="priority-picker" />,
  AssigneePicker: ({ onUpdate }: { onUpdate: (u: Partial<UpdateIssueRequest>) => void }) => (
    <div>
      <button
        data-testid="assign-agent"
        onClick={() => onUpdate({ assignee_type: "agent", assignee_id: "agent-1" })}
      />
      <button
        data-testid="assign-member"
        onClick={() => onUpdate({ assignee_type: "member", assignee_id: "user-1" })}
      />
    </div>
  ),
  AssigneePickerPanel: () => null,
  DueDatePicker: () => null,
  StartDatePicker: () => null,
}));
vi.mock("./pickers/batch-label-picker", () => ({ BatchLabelPicker: () => null }));
vi.mock("../../projects/components/project-picker", () => ({ ProjectPicker: () => null }));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ getShareableUrl: (path: string) => `https://app.example${path}` }),
}));

async function openDeleteItem() {
  fireEvent.click(screen.getByRole("button", { name: "batch.more" }));
  return screen.findByRole("menuitem", { name: "batch.delete_count" });
}

function makeIssue(overrides: Partial<Issue> = {}): Issue {
  return {
    id: "a",
    workspace_id: "ws-1",
    number: 1,
    identifier: "MUL-1",
    title: "Issue",
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: null,
    position: 1,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

beforeEach(() => {
  deletionPolicy.allowed = true;
  selection.selectedIds = new Set(["a"]);
  batchUpdate.mockClear();
  batchDelete.mockClear();
  openModal.mockClear();
  selection.clear.mockClear();
  toast.success.mockClear();
  toast.warning.mockClear();
});

it("offers bounded stage choices for a mixed selection of sub-issues", async () => {
  const issues = [
    makeIssue({ id: "a", parent_issue_id: "parent", stage: 2 }),
    makeIssue({ id: "b", parent_issue_id: "parent", stage: 3_000_001 }),
  ];
  selection.selectedIds = new Set(["a", "b"]);
  render(<BatchActionToolbar issues={issues} />);
  fireEvent.click(screen.getByRole("button", { name: "batch.more" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "batch.stage" }));
  const options = await screen.findAllByRole("menuitem", { name: "stage.value" });
  expect(options).toHaveLength(12);
  fireEvent.click(options[11]!);
  expect(batchUpdate).toHaveBeenCalledWith({ ids: ["a", "b"], updates: { stage: 3_000_002 } });
});

describe("BatchActionToolbar status routing (MUL-4155)", () => {
  it("applies every status target directly, never opening the run-confirm modal", async () => {
    for (const status of [...ACTIVE_STATUSES, ...TERMINAL_STATUSES, "backlog"]) {
      batchUpdate.mockClear();
      openModal.mockClear();
      // A backlog issue in the selection is the case that historically could
      // start a run — it still must not pop the confirm modal now.
      const { unmount } = render(<BatchActionToolbar issues={[makeIssue({ status: "backlog" })]} />);
      fireEvent.click(screen.getByTestId(`status-${status}`));
      await waitFor(() => expect(batchUpdate).toHaveBeenCalledWith({ ids: ["a"], updates: { status } }));
      expect(openModal).not.toHaveBeenCalled();
      unmount();
    }
  });

  it("warns instead of reporting success when the server skips some issues", async () => {
    selection.selectedIds = new Set(["a", "b"]);
    batchUpdate.mockResolvedValueOnce({ updated: 1 });
    render(<BatchActionToolbar issues={[makeIssue({ id: "a" }), makeIssue({ id: "b" })]} />);
    fireEvent.click(screen.getByTestId("status-done"));
    await waitFor(() => expect(toast.warning).toHaveBeenCalled());
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("still routes agent assignment through the run-confirm modal", () => {
    render(<BatchActionToolbar issues={[makeIssue({ status: "todo" })]} />);
    fireEvent.click(screen.getByTestId("assign-agent"));
    expect(openModal).toHaveBeenCalledWith(
      "issue-run-confirm",
      expect.objectContaining({ issueIds: ["a"], mode: "assign", assigneeType: "agent", assigneeId: "agent-1" }),
    );
    expect(batchUpdate).not.toHaveBeenCalled();
  });

  it("uses assign-parked mode when a single parked issue is assigned to an agent", () => {
    render(<BatchActionToolbar issues={[makeIssue({ status: "backlog" })]} />);
    fireEvent.click(screen.getByTestId("assign-agent"));
    expect(openModal).toHaveBeenCalledWith(
      "issue-run-confirm",
      expect.objectContaining({
        issueIds: ["a"],
        mode: "assign-parked",
        status: "backlog",
        assigneeType: "agent",
        assigneeId: "agent-1",
      }),
    );
    expect(batchUpdate).not.toHaveBeenCalled();
  });

  it("applies agent assignment directly when every selected issue is terminal", () => {
    selection.selectedIds = new Set(["a", "b"]);
    render(
      <BatchActionToolbar
        issues={[makeIssue({ id: "a", status: "done" }), makeIssue({ id: "b", status: "cancelled" })]}
      />,
    );
    fireEvent.click(screen.getByTestId("assign-agent"));
    expect(openModal).not.toHaveBeenCalled();
    expect(batchUpdate).toHaveBeenCalledWith({
      ids: ["a", "b"],
      updates: { assignee_type: "agent", assignee_id: "agent-1" },
    });
  });

  it("applies member assignment directly (never starts a run)", () => {
    render(<BatchActionToolbar issues={[makeIssue({ status: "todo" })]} />);
    fireEvent.click(screen.getByTestId("assign-member"));
    expect(openModal).not.toHaveBeenCalled();
    expect(batchUpdate).toHaveBeenCalledWith({
      ids: ["a"],
      updates: { assignee_type: "member", assignee_id: "user-1" },
    });
  });

  it("disables deleting a selection containing an unauthorized issue", async () => {
    deletionPolicy.allowed = false;
    render(<BatchActionToolbar issues={[makeIssue()]} />);
    const item = await openDeleteItem();
    expect(item).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(item);
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(batchDelete).not.toHaveBeenCalled();
  });

  it("keeps delete out of the bar and opens the dedicated confirmation from the More menu", async () => {
    render(<BatchActionToolbar issues={[makeIssue({ status: "todo" })]} />);
    expect(screen.queryByRole("button", { name: /delete/ })).not.toBeInTheDocument();
    fireEvent.click(await openDeleteItem());
    expect(await screen.findByRole("alertdialog")).toBeInTheDocument();
    expect(openModal).not.toHaveBeenCalled();
    expect(batchDelete).not.toHaveBeenCalled();
  });
});

describe("BatchActionToolbar selection after apply (MUL-8179)", () => {
  it("keeps the selection after an update by default, so edits can be chained", async () => {
    render(<BatchActionToolbar issues={[makeIssue()]} />);
    fireEvent.click(screen.getByTestId("status-done"));
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    expect(selection.clear).not.toHaveBeenCalled();
  });

  it("clears the selection once an update fully applies when opted in", async () => {
    render(<BatchActionToolbar issues={[makeIssue()]} clearSelectionOnApply />);
    fireEvent.click(screen.getByTestId("status-done"));
    await waitFor(() => expect(selection.clear).toHaveBeenCalledTimes(1));
  });

  it("keeps the selection after a partial update so it can be retried", async () => {
    selection.selectedIds = new Set(["a", "b"]);
    batchUpdate.mockResolvedValueOnce({ updated: 1 });
    render(
      <BatchActionToolbar
        issues={[makeIssue({ id: "a" }), makeIssue({ id: "b" })]}
        clearSelectionOnApply
      />,
    );
    fireEvent.click(screen.getByTestId("status-done"));
    await waitFor(() => expect(toast.warning).toHaveBeenCalled());
    expect(selection.clear).not.toHaveBeenCalled();
  });

  it("hands the run-confirm modal a clear callback instead of clearing up front", () => {
    render(<BatchActionToolbar issues={[makeIssue({ status: "todo" })]} clearSelectionOnApply />);
    fireEvent.click(screen.getByTestId("assign-agent"));
    expect(selection.clear).not.toHaveBeenCalled();
    const data = openModal.mock.calls[0]![1] as { onApplied?: () => void };
    data.onApplied?.();
    expect(selection.clear).toHaveBeenCalledTimes(1);
  });
});

it("warns with the failed count and workflow recovery path without reporting complete success", async()=>{
  selection.selectedIds=new Set(["a","b"]);
  batchUpdate.mockResolvedValueOnce({updated:1,errors:[{issueId:"b",code:"workflow_acceptance_required"}]});
  render(<BatchActionToolbar issues={[makeIssue({id:"a"}),makeIssue({id:"b"})]} clearSelectionOnApply />);
  fireEvent.click(screen.getByTestId("status-done"));
  await waitFor(()=>expect(toast.warning).toHaveBeenCalledWith(expect.stringContaining("Tasks not changed: 1")));
  expect(toast.warning).toHaveBeenCalledWith(expect.stringContaining("Open the affected tasks"));
  expect(toast.success).not.toHaveBeenCalled();
  expect(selection.clear).not.toHaveBeenCalled();
});

it("localizes a workflow refusal from atomic batch deletion without claiming success or clearing selection",async()=>{
  batchDelete.mockRejectedValueOnce(new ApiError("workflow_released_issue_delete_requires_done",409,"",{code:"workflow_released_issue_delete_requires_done"}));
  render(<BatchActionToolbar issues={[makeIssue({id:"a"})]}/>);
  fireEvent.click(await openDeleteItem());
  fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "batch.delete" }));
  await waitFor(()=>expect(toast.error).toHaveBeenCalledWith(expect.stringContaining("Complete this task")));
  expect(toast.success).not.toHaveBeenCalled();
  expect(selection.clear).not.toHaveBeenCalled();
});

it("keeps the batch selection when an incomplete workflow prevents parent deletion", async () => {
  selection.selectedIds = new Set(["a", "b"]);
  batchDelete.mockRejectedValueOnce(new ApiError("Incomplete execution", 409, "Conflict", {
    code: "workflow_parent_execution_incomplete",
  }));
  render(<BatchActionToolbar issues={[makeIssue({ id: "a" }), makeIssue({ id: "b" })]} />);
  fireEvent.click(await openDeleteItem());
  fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "batch.delete" }));
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith(
    "This workflow is not complete. Complete the workflow before deleting its parent task.",
  ));
  expect(batchDelete).toHaveBeenCalledWith(["a", "b"]);
  expect(toast.success).not.toHaveBeenCalled();
  expect(selection.clear).not.toHaveBeenCalled();
});

it("keeps the selection and explains how to review a replaced delivery", async () => {
  batchUpdate.mockResolvedValueOnce({ updated:0, errors:[{issueId:"a",code:"workflow_acceptance_stale"}] });
  render(<BatchActionToolbar issues={[makeIssue()]} clearSelectionOnApply />);
  fireEvent.click(screen.getByTestId("status-done"));
  await waitFor(() => expect(toast.warning).toHaveBeenCalledWith(expect.stringContaining("review the latest delivery")));
  expect(toast.success).not.toHaveBeenCalled();
  expect(selection.clear).not.toHaveBeenCalled();
});

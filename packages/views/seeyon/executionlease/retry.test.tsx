import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import type { AgentTask } from "@multica/core/types";
import { toast } from "sonner";
import { renderWithI18n } from "../../test/i18n";
import { canRetryRun, RetryRunButton } from "../../issues/components/retry-run-button";

vi.mock("@multica/core/api", () => ({ api: { rerunIssue: vi.fn() }, dispatchReasonCode: () => undefined }));
vi.mock("sonner", () => ({ toast: { error: vi.fn() } }));

const task: AgentTask = { id: "run-1", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
  status: "cancelled", priority: 0, created_at: "2026-11-09T00:00:00Z", dispatched_at: null,
  started_at: null, completed_at: null, result: null, error: null };

afterEach(() => { cleanup(); vi.clearAllMocks(); });

describe("interrupted execution retry controls", () => {
  it("blocks replacement controls while stop confirmation is missing", () => {
    expect(canRetryRun({ ...task, execution_stop_pending: true })).toBe(false);
    expect(canRetryRun({ ...task, execution_stop_pending: false })).toBe(true);
    expect(canRetryRun({ ...task, status: "running" })).toBe(false);
  });

  it("does not expose raw server recovery errors as retry feedback", async () => {
    vi.mocked(api.rerunIssue).mockRejectedValueOnce(new Error("previous execution lost its lease; waiting for its stop receipt"));
    renderWithI18n(<RetryRunButton task={task} issueId="issue-1" />);
    fireEvent.click(screen.getByRole("button", { name: "Retry run" }));
    await waitFor(() => expect(toast.error).toHaveBeenCalled());
    expect(vi.mocked(toast.error).mock.calls[0]?.[0]).not.toContain("previous execution lost its lease");
  });
});

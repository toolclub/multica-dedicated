// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import { revertBatchIssues } from "./undo";

vi.mock("../api", () => ({ api: { batchUpdateIssues: vi.fn() } }));

describe("batch undo receipts", () => {
  const write = vi.mocked(api.batchUpdateIssues);
  const group = { ids: ["a", "b"], updates: { priority: "low" as const } };
  const undo = () => revertBatchIssues(new QueryClient(), "ws", [group]);
  beforeEach(() => { write.mockReset(); });

  it.each([
    { updated: 1 },
    { updated: 0, unconfirmed: true },
    { updated: 2, dry_run: true },
    { updated: 2, errors: [{ issueId: "b", code: "workflow_rejected" }] },
    { updated: 2, results: [{ issue_id: "a", outcome: "updated" as const }] },
    { updated: 2, results: ["a", "a"].map(issue_id => ({ issue_id, outcome: "updated" as const })) },
    { updated: 2, results: ["a", "b"].map(issue_id => ({ issue_id, outcome: "would_update" as const })) },
  ])("never retries an ambiguous response %#", async (response) => {
    write.mockResolvedValue(response);
    await expect(undo()).rejects.toMatchObject({ retry: [], unknown: 2 });
    expect(write).toHaveBeenCalledTimes(1);
  });

  it("accepts a full legacy count and retries a confirmed zero", async () => {
    write.mockResolvedValueOnce({ updated: 2 }).mockResolvedValueOnce({ updated: 0 });
    await expect(undo()).resolves.toBeUndefined();
    await expect(undo()).rejects.toMatchObject({ retry: [group], unknown: 0 });
  });

  it("collects a later refusal even if another request lost its response", async () => {
    write.mockRejectedValueOnce(new Error("disconnected")).mockResolvedValueOnce({
      updated: 0, results: [{ issue_id: "c", outcome: "skipped" }],
    });
    const refused = { ids: ["c"], updates: { priority: "urgent" as const } };
    await expect(revertBatchIssues(new QueryClient(), "ws", [group, refused]))
      .rejects.toMatchObject({ retry: [refused], unknown: 2 });
  });
});

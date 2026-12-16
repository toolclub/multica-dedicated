// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, TimelineEntry } from "../../types";
import { selectDelivery } from "./select-delivery";

const firstDate = "2026-11-23T01:00:00Z";
const laterDate = "2026-11-23T02:00:00Z";

function run(overrides: Partial<AgentTask> = {}): AgentTask {
  return {
    id: "direct-run",
    issue_id: "issue",
    agent_id: "agent",
    runtime_id: "runtime",
    kind: "direct",
    status: "completed",
    priority: 0,
    created_at: firstDate,
    dispatched_at: firstDate,
    started_at: firstDate,
    completed_at: firstDate,
    result: null,
    error: null,
    ...overrides,
  };
}

function publication(overrides: Partial<TimelineEntry> = {}): TimelineEntry {
  return {
    id: "delivery",
    type: "comment",
    comment_type: "comment",
    parent_id: null,
    source_task_id: "direct-run",
    actor_type: "agent",
    actor_id: "agent",
    content: "Delivered",
    created_at: firstDate,
    ...overrides,
  };
}

describe("selectDelivery", () => {
  it("selects the newest eligible run even when an older parallel run posts later", () => {
    const first = publication({ created_at: "2026-11-23T03:00:00Z" });
    const latest = publication({ id: "latest", source_task_id: "latest-run", created_at: laterDate });
    expect(selectDelivery("issue", [
      run({ id: "latest-run", created_at: laterDate }),
      run(),
    ], [latest, first])).toBe(latest);
  });

  it("keeps the previous delivery while a new direct run is still working", () => {
    const first = publication();
    const inProgress = publication({ id: "draft", source_task_id: "running", created_at: laterDate });
    expect(selectDelivery("issue", [
      run(),
      run({ id: "running", status: "running", created_at: laterDate }),
    ], [first, inProgress])).toBe(first);
  });

  it("accepts a completed retry of a direct run", () => {
    const delivery = publication();
    expect(selectDelivery("issue", [
      run({ id: "failed-direct", status: "failed" }),
      run({ parent_task_id: "failed-direct" }),
    ], [delivery])).toBe(delivery);
  });

  it("does not promote a rerun of a reply whose trigger was removed", () => {
    expect(selectDelivery("issue", [
      run({ id: "old-reply", trigger_summary: "Original question" }),
      run({ attribution: { source: "direct_human", precise: true, rerun_of_task_id: "old-reply" } }),
    ], [publication()])).toBeUndefined();
  });

  it.each<Partial<AgentTask>>([
    { kind: "comment" },
    { kind: undefined },
    { kind: "quick_create" },
    { issue_id: "other-issue" },
    { status: "failed" },
    { status: "cancelled" },
    { wakeup_id: "wakeup" },
    { trigger_comment_id: "trigger" },
    { trigger_summary: "A deleted trigger" },
    { coalesced_comment_ids: ["trigger"] },
    { delivered_comment_ids: ["trigger"] },
    { attribution: { source: "comment_source", precise: true, evidence: { kind: "comment", ref_id: "trigger" } } },
  ])("rejects a run with %j", (overrides) => {
    expect(selectDelivery("issue", [run(overrides)], [publication()])).toBeUndefined();
  });

  it.each<Partial<TimelineEntry>>([
    { parent_id: "thread", content: "Updated per your feedback" },
    { deleted_at: laterDate },
    { comment_type: "system" },
    { comment_type: "progress_update" },
    { actor_type: "member" },
    { actor_id: "another-agent" },
    { source_task_id: "unknown-run" },
    { content: "  " },
  ])("rejects a comment with %j", (overrides) => {
    expect(selectDelivery("issue", [run()], [publication(overrides)])).toBeUndefined();
  });
});

// @vitest-environment node
import { expect, it } from "vitest";
import { memoryUploadJobSchema, memoryUploadValidation, uploadGroupStatus } from "./memory-upload";

const wire = { id: "i", owner_id: "owner", workspace_id: "ws", request_id: "r", agent_id: "a", filename: "a.zip", path: "one.md", status: "queued", created_at: "now", updated_at: "now" };

it("requires job identities while tolerating omitted optional fields and future states", () => {
  expect(memoryUploadJobSchema.safeParse({ ...wire, agent_id: "" }).success).toBe(false);
  const job = memoryUploadJobSchema.parse({ ...wire, status: "future" });
  expect(job).toMatchObject({ resultIds: [], errorCode: "", waitingReason: "" });
  expect(uploadGroupStatus([job])).toBe("unknown");
  expect(uploadGroupStatus([job, { ...job, status: "running" }])).toBe("running");
});

it("accepts ZIP and plain documents with independent byte limits", () => {
  expect(memoryUploadValidation({ name: "reports.ZIP", size: 1024 * 1024 })).toBeNull();
  expect(memoryUploadValidation({ name: "reports.zip", size: 1024 * 1024 + 1 })).toBe("too_large");
  expect(memoryUploadValidation({ name: "notes.MD", size: 32769 })).toBe("too_large");
  expect(memoryUploadValidation({ name: "notes.txt", size: 32768 })).toBeNull();
  expect(memoryUploadValidation({ name: "notes.txt.exe", size: 2 })).toBe("unsupported");
});

it("preserves old upload history when an incremental receipt is missing or unreadable", () => {
  const counts = { inserted: 0, updated: 1, unchanged: 8, protected: 1 };
  expect(memoryUploadJobSchema.parse({ ...wire, status: "completed", delta_counts: counts }).deltaCounts).toEqual(counts);
  for (const value of [undefined, null, { updated: "one" }]) {
    expect(memoryUploadJobSchema.parse({ ...wire, status: "completed", delta_counts: value }).deltaCounts).toBeUndefined();
  }
});

it("distinguishes verified file coverage from old or inconsistent receipts", () => {
  const job = { ...wire, status: "completed", coverage_counts: { total: 23, reviewed: 22, skipped: 1, with_results: 8 } };
  expect(memoryUploadJobSchema.parse(job).coverage).toEqual({ total: 23, reviewed: 22, skipped: 1, withResults: 8 });
  expect(memoryUploadJobSchema.parse({ ...wire, status: "completed" }).coverage).toBeUndefined();
  expect(memoryUploadJobSchema.parse({ ...job, coverage_counts: { ...job.coverage_counts, total: 24 } }).coverage).toBeUndefined();
  expect(memoryUploadJobSchema.parse({
    ...wire, status: "queued", coverage_counts: { total: 10, reviewed: 4, skipped: 1, with_results: 5 },
  }).coverage).toEqual({ total: 10, reviewed: 4, skipped: 1, withResults: 5 });
  expect(memoryUploadJobSchema.parse({
    ...wire, status: "failed", error_code: "partial_review", coverage_counts: { total: 10, reviewed: 4, skipped: 1, with_results: 5 },
  }).coverage).toEqual({ total: 10, reviewed: 4, skipped: 1, withResults: 5 });
});

it("keeps overflow entries in the inserted count and exposes the pending subset", () => {
  const x = memoryUploadJobSchema.parse({ ...wire, delta_counts: {
    inserted: 12, updated: 0, unchanged: 2, protected: 0, pending_activation: 5,
  } });
  expect(x.deltaCounts).toEqual({ inserted: 12, updated: 0, unchanged: 2, protected: 0, pendingActivation: 5 });
});

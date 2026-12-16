import { z } from "zod";

const count = z.number().int().nonnegative();
const deltaCountsSchema = z.object({
  inserted: count, updated: count, unchanged: count, protected: count, searchable: count.optional(), review_required: count.optional(), pending_activation: count.optional(),
}).transform(({ pending_activation, review_required, ...counts }) => ({
  ...counts, ...(review_required ? { reviewRequired: review_required } : {}), ...(pending_activation ? { pendingActivation: pending_activation } : {}),
}));

const coverageSchema = z.object({
  total: count, reviewed: count, skipped: count, with_results: count,
}).refine((v) => v.reviewed + v.skipped <= v.total && v.with_results <= v.total - v.skipped);

export const memoryUploadJobSchema = z.object({
  id: z.string().min(1),
  request_id: z.string().min(1),
  owner_id: z.string().min(1),
  workspace_id: z.string().min(1),
  agent_id: z.string().min(1),
  filename: z.string(),
  path: z.string(),
  status: z.string(),
  waiting_reason: z.string().nullish(),
  error_code: z.string().nullish(),
  result_ids: z.array(z.string().min(1)).nullish(),
  coverage_counts: coverageSchema.nullish().catch(null),
  delta_counts: deltaCountsSchema.nullish().catch(null),
  created_at: z.string(),
  updated_at: z.string(),
}).transform((v) => {
  const coverage = v.coverage_counts;
  const coverageValid =
    !!coverage &&
    (v.status !== "completed" ||
      (coverage.reviewed + coverage.skipped === coverage.total &&
        coverage.with_results <= coverage.reviewed));
  return {
    id: v.id, requestId: v.request_id, ownerId: v.owner_id, workspaceId: v.workspace_id, agentId: v.agent_id, filename: v.filename,
    path: v.path, status: v.status, errorCode: v.error_code ?? "", waitingReason: v.waiting_reason ?? "",
    ...(coverageValid ? { coverage: {
      total: coverage.total, reviewed: coverage.reviewed,
      skipped: coverage.skipped, withResults: coverage.with_results,
    } } : {}),
    ...(v.delta_counts ? { deltaCounts: v.delta_counts } : {}),
    resultIds: v.result_ids ?? [], createdAt: v.created_at, updatedAt: v.updated_at,
  };
});
export type MemoryUploadJob = z.output<typeof memoryUploadJobSchema>;
export const memoryUploadListSchema = z.object({ items: z.array(memoryUploadJobSchema) });

export function memoryUploadValidation(file: Pick<File, "name" | "size">) {
  if (!/\.(zip|md|markdown|txt)$/i.test(file.name)) return "unsupported";
  if (file.size === 0) return "empty";
  const limit = /\.zip$/i.test(file.name) ? 1024 * 1024 : 32 * 1024;
  if (file.size > limit) return "too_large";
  return null;
}

export function uploadGroupStatus(jobs: MemoryUploadJob[]) {
  if (jobs.some((job) => job.status === "running")) return "running";
  if (jobs.some((job) => job.status === "queued")) return "queued";
  if (jobs.some((job) => job.status === "failed")) return "failed";
  if (jobs.every((job) => job.status === "completed")) return "completed";
  return "unknown";
}

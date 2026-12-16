import { z } from "zod";
import { parseWithFallback } from "../../api/schema";

export const issueBatchFailureSchema = z
  .object({ issue_id: z.string().min(1), code: z.string().min(1) })
  .transform(({ issue_id, ...failure }) => ({ ...failure, issueId: issue_id }));
export const issueBatchUpdateResultSchema = z.object({
  updated: z.number().int().nonnegative(),
  errors: z.array(issueBatchFailureSchema).default([]),
});
export type IssueBatchFailure = z.infer<typeof issueBatchFailureSchema>;
export type IssueBatchUpdateResult = z.infer<
  typeof issueBatchUpdateResultSchema
>;

export function parseIssueBatchUpdateResult(
  raw: unknown,
): IssueBatchUpdateResult {
  const result = parseWithFallback(raw, issueBatchUpdateResultSchema, null, {
    endpoint: "POST /api/issues/batch-update",
  });
  if (!result) throw new Error("Invalid issue batch update response");
  return result;
}
export function workflowBatchFailures(
  errors: readonly IssueBatchFailure[] = [],
) {
  return errors.filter((failure) => failure.code.startsWith("workflow_"));
}

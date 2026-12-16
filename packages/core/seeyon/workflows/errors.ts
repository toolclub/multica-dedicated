import { z } from "zod";
import { ApiError, parseWithFallback } from "../../api";
const failureSchema = z.object({
  error: z.string().optional(),
  code: z.string().optional(),
  problems: z
    .array(
      z
        .object({
          node_id: z.string().optional(),
          field: z.string(),
          code: z.string().optional(),
          message: z.string().optional(),
        })
        .transform((p) => ({
          nodeId: p.node_id,
          field: p.field,
          code: p.code,
          message: p.message,
        })),
    )
    .nullish().transform((problems) => problems ?? []),
}).transform(({ code, ...failure }) => ({ ...failure, error: code ?? failure.error }));
export type WorkflowProblem = z.infer<typeof failureSchema>["problems"][number];
export function workflowFailure(error: unknown) {
  return parseWithFallback<z.infer<typeof failureSchema>>(
    error instanceof ApiError ? error.body : {},
    failureSchema,
    { error: undefined, problems: [] },
    { endpoint: "seeyon/workflows/error" },
  );
}

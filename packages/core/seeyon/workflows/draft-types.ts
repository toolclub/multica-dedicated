import { z } from "zod";
import { graphSchema, type WorkflowGraph } from "./schema";

export const WORKFLOW_DRAFT_TTL_MS = 7 * 24 * 60 * 60 * 1000;
export type WorkflowEditorDraft = {
  documentId?: string;
  baseVersion?: number;
  name: string;
  graph: WorkflowGraph;
  dirty: boolean;
  picker: boolean;
  expanded: boolean;
  templateId?: string;
  templateRevision?: number;
  projectId?: string;
};
export type CachedDraft = Omit<WorkflowEditorDraft, "picker" | "expanded"> & {
  updatedAt: number;
};

export const cachedDraftSchema = z.object({
  documentId: z.string().optional(),
  baseVersion: z.number().int().positive().optional(),
  name: z.string(),
  graph: z.preprocess((value) => {
    if (
      !value ||
      typeof value !== "object" ||
      !("nodes" in value) ||
      !Array.isArray(value.nodes)
    )
      return value;
    return {
      ...value,
      nodes: value.nodes.map((node: unknown) =>
        node && typeof node === "object"
          ? {
              ...node,
              issue_id: "issueId" in node ? node.issueId : undefined,
              requires_confirmation:
                "requiresConfirmation" in node
                  ? node.requiresConfirmation
                  : undefined,
            }
          : node,
      ),
    };
  }, graphSchema),
  dirty: z.literal(true),
  templateId: z.string().optional(),
  templateRevision: z.number().int().positive().optional(),
  projectId: z.string().optional(),
  updatedAt: z.number().finite().nonnegative(),
});

export function workflowDraftScope(
  wsId: string,
  userId: string,
  context: string,
) {
  return `${wsId}:${userId}:${context}`;
}
export function restoreWorkflowDraft(
  entry: CachedDraft | undefined,
  now = Date.now(),
): WorkflowEditorDraft | undefined {
  if (!entry || entry.updatedAt + WORKFLOW_DRAFT_TTL_MS <= now)
    return undefined;
  const { updatedAt: _updatedAt, ...draft } = entry;
  return { ...draft, picker: false, expanded: false };
}

export type WorkflowDraftBackup = { id: string; draft: CachedDraft };

export function serializeDraft(value: unknown): string {
  return (
    JSON.stringify(value, (_key, item) =>
      item && typeof item === "object" && !Array.isArray(item)
        ? Object.fromEntries(
            Object.keys(item)
              .sort()
              .map((key) => [key, item[key]]),
          )
        : item,
    ) ?? "undefined"
  );
}

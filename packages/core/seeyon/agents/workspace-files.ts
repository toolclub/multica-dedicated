import { z } from "zod";
import { queryOptions } from "@tanstack/react-query";
import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";

const checksum = z.string().regex(/^[a-f0-9]{64}$/);
export const workspaceFileResultSchema = z
  .object({
    path: z.string().min(1),
    content: z.string(),
    checksum,
    read_at: z.string(),
    has_rules: z.boolean().default(false),
    writable: z.boolean().default(false),
    readonly_reason: z.string().default(""),
    source: z.string().default("unknown"),
    scope: z.string().default("unknown"),
  })
  .transform((value) => ({
    path: value.path,
    content: value.content,
    checksum: value.checksum,
    readAt: value.read_at,
    hasRules: value.has_rules,
    writable: value.writable === true && value.scope === "workspace",
    readonlyReason: value.readonly_reason,
    source: value.source,
    scope: value.scope,
  }));
export type WorkspaceFileResult = z.output<typeof workspaceFileResultSchema>;
export const workspaceFileOperationSchema = z
  .object({
    id: z.string().min(1),
    agent_id: z.string().min(1),
    runtime_id: z.string().min(1),
    path: z.string().min(1),
    action: z.enum(["read", "write", "import_memory"]),
    import_summary: z
      .object({
        added: z.number().int().nonnegative(),
        updated: z.number().int().nonnegative(),
        unchanged: z.number().int().nonnegative(),
        preserved: z.number().int().nonnegative(),
        skipped: z.number().int().nonnegative(),
      })
      .nullish(),
    status: z.string(),
    error_code: z.string().nullish(),
    result: workspaceFileResultSchema.nullish(),
  })
  .transform((value) => ({
    id: value.id,
    agentId: value.agent_id,
    runtimeId: value.runtime_id,
    path: value.path,
    action: value.action,
    status: value.status,
    errorCode: value.error_code ?? "",
    result: value.result ?? null,
    importSummary: value.import_summary ?? null,
  }));
export type WorkspaceFileOperation = z.output<
  typeof workspaceFileOperationSchema
>;
export const workspaceFileOptionsSchema = z
  .object({
    agent_id: z.string().min(1),
    runtime_id: z.string().default(""),
    local_root: z.string().default(""),
    supported: z.boolean().default(false),
    reason: z.string().default(""),
    binding_source: z.enum(["none", "manual", "installation"]).catch("none"),
    binding_key: z.union([checksum, z.literal("")]).optional(),
    suggested_root: z.string().default(""),
    can_bind: z.boolean().default(false),
    import_supported: z.boolean().default(false),
    snapshot: workspaceFileResultSchema.nullish(),
    paths: z
      .array(z.object({ path: z.string().min(1), label: z.string() }))
      .default([]),
  })
  .transform((value) => ({
    agentId: value.agent_id,
    runtimeId: value.runtime_id,
    localRoot: value.local_root,
    supported: value.supported,
    reason: value.reason,
    paths: value.paths,
    bindingSource: value.binding_source,
    bindingKey: value.binding_key,
    suggestedRoot: value.suggested_root,
    canBind: value.can_bind,
    importSupported: value.import_supported,
    snapshot: value.snapshot ?? null,
  }));
export type WorkspaceFileOptions = z.output<typeof workspaceFileOptionsSchema>;
export type WorkspaceFileRequest = {
  agentId: string;
  requestId: string;
  expectedBindingKey?: string;
  path: string;
} & (
  | { action: "read" | "import_memory" }
  | { action: "write"; expectedChecksum: string; content: string }
);

const base = "/api/seeyon/agents/workspace-files";
async function request<S extends z.ZodType>(
  wsId: string,
  path: string,
  schema: S,
  init?: RequestInit,
): Promise<z.output<S>> {
  const raw = await api.requestJSON(base + path, {
    ...init,
    headers: { "X-Workspace-ID": wsId, "X-Workspace-Slug": "" },
  });
  const result = parseWithFallback<z.output<S> | null>(raw, schema, null, {
    endpoint: base,
    redact: ["content", "result", "local_root", "paths", "snapshot", "suggested_root"],
  });
  if (!result) throw new Error("invalid_workspace_file_response");
  return result;
}
export const workspaceFileApi = {
  options: (wsId: string, agentId: string) =>
    request(
      wsId,
      `/options?${new URLSearchParams({ agent_id: agentId })}`,
      workspaceFileOptionsSchema,
    ),
  bind: (
    wsId: string,
    agentId: string,
    runtimeId: string,
    expectedRoot: string,
    localRoot: string,
    expectedBindingKey: string,
  ) =>
    request(wsId, "/binding", workspaceFileOptionsSchema, {
      method: "PUT",
      body: JSON.stringify({
        agent_id: agentId,
        runtime_id: runtimeId,
        expected_root: expectedRoot,
        expected_binding_key: expectedBindingKey,
        local_root: localRoot,
      }),
    }),
  start: (wsId: string, input: WorkspaceFileRequest) =>
    request(wsId, "", workspaceFileOperationSchema, {
      method: "POST",
      body: JSON.stringify({
        agent_id: input.agentId,
        request_id: input.requestId,
        expected_binding_key: input.expectedBindingKey,
        path: input.path,
        action: input.action,
        ...(input.action === "write"
          ? {
              expected_checksum: input.expectedChecksum,
              content: input.content,
            }
          : {}),
      }),
    }),
  operation: (wsId: string, id: string) =>
    request(wsId, `/${encodeURIComponent(id)}`, workspaceFileOperationSchema),
};
export const workspaceFileKeys = {
  options: (userId: string, wsId: string, agentId: string) =>
    ["seeyon-workspace-files", userId, wsId, agentId, "options"] as const,
  operation: (userId: string, wsId: string, agentId: string, id: string) =>
    ["seeyon-workspace-files", userId, wsId, agentId, "operation", id] as const,
};
export function workspaceFileOptions(
  userId: string,
  wsId: string,
  agentId: string,
) {
  return queryOptions({
    queryKey: workspaceFileKeys.options(userId, wsId, agentId),
    queryFn: () => workspaceFileApi.options(wsId, agentId),
    enabled: Boolean(userId && wsId && agentId),
    staleTime: 5_000,
  });
}
export function workspaceFilePending(status: string) {
  return status === "pending" || status === "running";
}

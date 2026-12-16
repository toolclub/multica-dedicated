import { memoryUploadJobSchema, memoryUploadListSchema } from "./memory-upload";
import { z } from "zod";
import { queryOptions } from "@tanstack/react-query";
import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";
import type { Agent } from "../../types";

export type MemoryScope =
  | { listingId: string; agentId?: never }
  | { agentId: string; listingId?: never };
export type MemoryInput = {
  kind: "rule" | "experience";
  title: string;
  summary: string;
  content: string;
  category: string;
  tags: string[];
  projectId: string;
  taskType: string;
  loadMode: "always" | "matched" | "on_demand";
  status: "active" | "disabled" | "pending" | "searchable";
};

export const agentMemorySchema = z
  .object({
    id: z.string().min(1),
    kind: z.string().default("unknown"),
    title: z.string(),
    summary: z.string().default(""),
    content: z.string(),
    category: z.string().default(""),
    tags: z
      .array(z.string())
      .nullish()
      .transform((v) => v ?? []),
    project_id: z.string().default(""),
    task_type: z.string().default(""),
    load_mode: z.string().default("on_demand"),
    status: z.string().default("unknown"),
    restore_status: z.string().optional(),
    scope: z.string().default("unknown"),
    listing_id: z.string().default(""),
    agent_id: z.string().default(""),
    source_type: z.string().default("unknown"),
    source_file: z.string().optional(),
    source_path: z.string().optional(),
    source_evidence: z.string().optional(),
    source_task_id: z.string().default(""),
    updated_at: z.string().default(""),
    edited_by: z.string().optional(),
    updated_by: z.string().default(""),
    checksum: z.string().min(1),
    can_edit: z.boolean().default(false),
  })
  .transform((v) => ({
    id: v.id,
    kind: v.kind,
    title: v.title,
    summary: v.summary,
    content: v.content,
    category: v.category,
    tags: v.tags,
    projectId: v.project_id,
    taskType: v.task_type,
    loadMode: v.load_mode,
    status: v.status,
    ...(v.restore_status === "searchable"
      ? { restoreStatus: "searchable" as const }
      : {}),
    scope: v.scope,
    listingId: v.listing_id,
    agentId: v.agent_id,
    sourceType: v.source_type,
    ...(v.source_file ? { sourceFile: v.source_file } : {}),
    ...(v.source_path ? { sourcePath: v.source_path } : {}),
    ...(v.source_evidence ? { sourceEvidence: v.source_evidence } : {}),
    sourceTaskId: v.source_task_id,
    updatedAt: v.updated_at,
    updatedBy: v.edited_by ?? v.updated_by,
    checksum: v.checksum,
    canEdit:
      v.can_edit &&
      ["rule", "experience"].includes(v.kind) &&
      ["active", "disabled", "pending", "searchable"].includes(v.status) &&
      ["always", "matched", "on_demand"].includes(v.load_mode),
  }));
export type AgentMemory = z.output<typeof agentMemorySchema>;
export const runMemorySchema = z
  .object({
    status: z.string(),
    captured_at: z.string().default(""),
    delivered_at: z.string().default(""),
    checksum: z.string(),
    entries: z.array(
      z.object({
        id: z.string(),
        title: z.string(),
        kind: z.string(),
        scope: z.string(),
        selected: z.boolean().default(false),
        checksum: z.string(),
      }),
    ),
  })
  .transform((value) => ({
    status: value.status,
    capturedAt: value.captured_at,
    deliveredAt: value.delivered_at,
    checksum: value.checksum,
    entries: value.entries,
  }));
export const memoryEventsSchema = z.object({
  items: z.array(
    z
      .object({
        id: z.string().min(1),
        memory_id: z.string(),
        title: z.string(),
        action: z.string(),
        actor_id: z.string(),
        created_at: z.string(),
        previous_checksum: z.string().default(""),
        checksum: z.string().default(""),
      })
      .transform((v) => ({
        id: v.id,
        memoryId: v.memory_id,
        title: v.title,
        action: v.action,
        actorId: v.actor_id,
        createdAt: v.created_at,
        previousChecksum: v.previous_checksum,
        checksum: v.checksum,
      })),
  ),
});
export type MemoryEvent = z.output<typeof memoryEventsSchema>["items"][number];
export const agentMemoryListSchema = z
  .object({
    items: z.array(agentMemorySchema),
    can_manage: z.boolean().default(false),
    runtime_supported: z.boolean().optional().catch(undefined),
  })
  .transform((v) => ({
    items: v.items,
    canManage: v.can_manage,
    ...(v.runtime_supported === undefined
      ? {}
      : { runtimeSupported: v.runtime_supported }),
  }));

export function canViewAgentMemory(
  agent: Pick<
    Agent,
    "owner_id" | "workspace_id" | "system_key" | "seeyon_memory_eligible"
  > &
    Partial<Pick<Agent, "archived_at">>,
  userId: string,
  wsId: string,
) {
  const eligible = parseWithFallback(
    agent.seeyon_memory_eligible,
    z
      .boolean()
      .optional()
      .transform((value) => value === true),
    false,
    { endpoint: "agent.seeyon_memory_eligible" },
  );
  return (
    eligible &&
    !!userId &&
    !!agent.owner_id &&
    agent.workspace_id === wsId &&
    !agent.system_key &&
    !agent.archived_at
  );
}

const base = "/api/seeyon/agents/memory";
async function request<S extends z.ZodType>(
  path: string,
  wsId: string,
  schema: S,
  init?: RequestInit,
): Promise<z.output<S>> {
  const raw = await api.requestJSON(base + path, {
    ...init,
    headers: { "X-Workspace-ID": wsId, "X-Workspace-Slug": "" },
  });
  const parsed = parseWithFallback<z.output<S> | null>(raw, schema, null, {
    endpoint: base,
    redact: ["items", "entries", "title", "summary", "content", "tags", "path", "filename", "source_file", "source_path", "source_evidence"],
  });
  if (parsed === null) throw new Error("invalid_memory_response");
  return parsed;
}
function scopeBody(scope: MemoryScope): Record<string, string> {
  return scope.listingId
    ? { listing_id: scope.listingId }
    : { agent_id: scope.agentId ?? "" };
}
function body(input: MemoryInput) {
  return {
    kind: input.kind,
    title: input.title.trim(),
    summary: input.summary.trim(),
    content: input.content,
    category: input.category.trim(),
    tags: input.tags,
    project_id: input.projectId,
    task_type: input.taskType.trim(),
    load_mode: input.loadMode,
    status: input.status,
  };
}
export const agentMemoryApi = {
  uploads: (wsId: string, agentId: string, requestId?: string) => {
    const path = requestId ? `/uploads/requests/${encodeURIComponent(requestId)}` : "/uploads";
    return request(`${path}?${new URLSearchParams({ agent_id: agentId })}`, wsId, memoryUploadListSchema);
  },
  upload: (wsId: string, agentId: string, file: File, requestId: string, signal: AbortSignal) => {
    const form = new FormData();
    form.append("agent_id", agentId);
    form.append("request_id", requestId);
    form.append("file", file);
    return request("/uploads", wsId, memoryUploadListSchema, { method: "POST", body: form, signal });
  },
  discardUpload: (wsId: string, agentId: string, id: string) =>
    request(`/uploads/${encodeURIComponent(id)}?${new URLSearchParams({ agent_id: agentId })}`,
      wsId, z.object({ deleted: z.literal(true) }), { method: "DELETE" }),
  retryUpload: (wsId: string, agentId: string, id: string, expectedUpdatedAt?: string) => {
    const params = new URLSearchParams({ agent_id: agentId });
    if (expectedUpdatedAt) params.set("expected_updated_at", expectedUpdatedAt);
    return request(`/uploads/${encodeURIComponent(id)}/retry?${params}`,
      wsId, memoryUploadJobSchema, { method: "POST" });
  },
  events: (wsId: string, scope: MemoryScope) =>
    request(
      `/events?${new URLSearchParams(scopeBody(scope)).toString()}`,
      wsId,
      memoryEventsSchema,
    ),
  run: (wsId: string, taskId: string) =>
    request(`/runs/${encodeURIComponent(taskId)}`, wsId, runMemorySchema),
  list: (wsId: string, scope: MemoryScope) =>
    request(
      `?${new URLSearchParams(scopeBody(scope)).toString()}`,
      wsId,
      agentMemoryListSchema,
    ),
  create: (wsId: string, scope: MemoryScope, input: MemoryInput, requestId?: string) =>
    request("", wsId, agentMemorySchema, {
      method: "POST",
      body: JSON.stringify({
        ...scopeBody(scope),
        ...body(input),
        ...(requestId === undefined ? {} : { request_id: requestId }),
      }),
    }),
  update: (wsId: string, id: string, checksum: string, input: MemoryInput) =>
    request(`/${encodeURIComponent(id)}`, wsId, agentMemorySchema, {
      method: "PATCH",
      body: JSON.stringify({ ...body(input), checksum }),
    }),
  remove: (wsId: string, id: string, checksum: string) =>
    request(
      `/${encodeURIComponent(id)}`,
      wsId,
      z.object({ deleted: z.literal(true) }),
      {
        method: "DELETE",
        body: JSON.stringify({ checksum }),
      },
    ),
};
export const agentMemoryKeys = {
  all: (userId: string, wsId: string) =>
    ["seeyon-agent-memory", wsId, userId] as const,
  scope: (userId: string, wsId: string, scope: MemoryScope) =>
    [
      ...agentMemoryKeys.all(userId, wsId),
      scope.listingId ? "listing" : "agent",
      scope.listingId || scope.agentId,
    ] as const,
};
export function agentMemoryOptions(
  userId: string,
  wsId: string,
  scope: MemoryScope,
) {
  return queryOptions({
    queryKey: agentMemoryKeys.scope(userId, wsId, scope),
    queryFn: () => agentMemoryApi.list(wsId, scope),
    enabled: !!userId && !!wsId && !!(scope.listingId || scope.agentId),
    staleTime: 15_000,
  });
}

export const publicationMemoryListSchema = z.object({
  items: z.array(z.object({
    id: z.string().min(1),
    agent_id: z.string(),
    title: z.string(),
    category: z.string().default(""),
    scope: z.string(),
    kind: z.string(),
    status: z.string(),
    checksum: z.string().min(1),
    publishable: z.boolean().default(false),
  })),
});
export type PublicationMemoryItem = z.output<typeof publicationMemoryListSchema>["items"][number];

export function publicationMemoryOptions(userId: string, wsId: string, agentId: string) {
  return queryOptions({
    queryKey: [...agentMemoryKeys.scope(userId, wsId, { agentId }), "publication"],
    queryFn: () => request(`?${new URLSearchParams({ agent_id: agentId, view: "publication" })}`, wsId, publicationMemoryListSchema),
    enabled: !!userId && !!wsId && !!agentId,
  });
}

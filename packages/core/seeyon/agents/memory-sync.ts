import { z } from "zod";
import { queryOptions } from "@tanstack/react-query";
import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";
import { agentMemoryKeys } from "./memory";

export const memorySyncSchema = z
  .object({
    agent_id: z.string().min(1),
    runtime_id: z.string().default(""),
    local_root: z.string().default(""),
    supported: z.boolean().default(false),
    binding_key: z.string().optional(),
    reason: z.string().default(""),
    status: z
      .enum([
        "pending",
        "syncing",
        "synced",
        "failed",
        "unconfirmed",
        "unsupported",
      ])
      .catch("unconfirmed"),
    desired_checksum: z.string().default(""),
    confirmed_checksum: z.string().default(""),
    confirmed_at: z.string().default(""),
    operation_id: z.string().default(""),
    error_code: z.string().default(""),
    entries: z
      .array(
        z.object({
          id: z.string(),
          title: z.string(),
          kind: z.string(),
          scope: z.string(),
          checksum: z.string(),
          content: z.string(),
        }),
      )
      .nullish()
      .transform((v) => v ?? []),
  })
  .transform((v) => ({
    agentId: v.agent_id,
    runtimeId: v.runtime_id,
    localRoot: v.local_root,
    supported: v.supported,
    bindingKey: v.binding_key,
    reason: v.reason,
    status:
      v.status === "synced" &&
      (!v.confirmed_at ||
        Number.isNaN(Date.parse(v.confirmed_at)) ||
        !v.desired_checksum ||
        v.desired_checksum !== v.confirmed_checksum)
        ? ("unconfirmed" as const)
        : v.status,
    desiredChecksum: v.desired_checksum,
    confirmedChecksum: v.confirmed_checksum,
    confirmedAt: v.confirmed_at,
    operationId: v.operation_id,
    errorCode: v.error_code,
    entries: v.entries,
  }));
export type MemorySync = z.output<typeof memorySyncSchema>;
const syncOperationSchema = z.object({
  id: z.string().min(1),
  agent_id: z.string().min(1),
  status: z.string(),
});
const base = "/api/seeyon/agents/memory/sync";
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
    redact: ["entries", "content"],
  });
  if (parsed === null) throw new Error("invalid_memory_sync_response");
  return parsed;
}
export const memorySyncApi = {
  status: (wsId: string, agentId: string, includeEntries = false) =>
    request(
      `?agent_id=${encodeURIComponent(agentId)}${includeEntries ? "&include_entries=true" : ""}`,
      wsId,
      memorySyncSchema,
    ),
  start: (wsId: string, agentId: string, requestId: string, expectedBindingKey?: string) =>
    request("", wsId, syncOperationSchema, {
      method: "POST",
      body: JSON.stringify({ agent_id: agentId, request_id: requestId, expected_binding_key: expectedBindingKey }),
    }),
};
export function memorySyncOptions(
  userId: string,
  wsId: string,
  agentId: string,
) {
  return queryOptions({
    queryKey: [...agentMemoryKeys.all(userId, wsId), "sync", agentId],
    queryFn: () => memorySyncApi.status(wsId, agentId),
    enabled: !!userId && !!wsId && !!agentId,
    staleTime: 0,
    refetchInterval: (query) =>
      query.state.data?.status === "syncing" ? 2000 : 15000,
    refetchIntervalInBackground: false,
  });
}

export function memorySyncSnapshotOptions(
  userId: string,
  wsId: string,
  agentId: string,
  receipt?: MemorySync,
) {
  return queryOptions({
    queryKey: [
      "seeyon-agent-memory-copy",
      wsId,
      userId,
      agentId,
      receipt?.runtimeId ?? "",
      receipt?.localRoot ?? "",
      receipt?.confirmedChecksum ?? "",
    ],
    queryFn: async ({ client }) => {
      const snapshot = await memorySyncApi.status(wsId, agentId, true);
      if (
        !receipt ||
        snapshot.agentId !== agentId ||
        snapshot.runtimeId !== receipt.runtimeId ||
        snapshot.localRoot !== receipt.localRoot ||
        snapshot.confirmedChecksum !== receipt.confirmedChecksum
      ) {
        await client.invalidateQueries({
          queryKey: memorySyncOptions(userId, wsId, agentId).queryKey,
        });
        throw new Error("memory_sync_snapshot_changed");
      }
      return snapshot;
    },
    enabled: !!userId && !!wsId && !!agentId && !!receipt?.confirmedChecksum,
    staleTime: Infinity,
    retry: false,
    refetchOnWindowFocus: false,
  });
}

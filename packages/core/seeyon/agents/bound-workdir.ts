import { queryOptions } from "@tanstack/react-query";
import { z } from "zod";
import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";

export const boundWorkdirSchema = z
  .object({
    path: z.string(),
    revision: z.string(),
    runtime_id: z.string(),
    configured: z.boolean(),
    stale: z.boolean().default(false),
    can_manage: z.boolean().optional(),
    shared_paths: z.array(z.string()).nullish(),
    can_bind: z.boolean().default(false),
    reason: z.string().default(""),
  })
  .transform((v) => ({
    path: v.path,
    revision: v.revision,
    runtimeId: v.runtime_id,
    configured: v.configured,
    stale: v.stale,
    canBind: v.can_bind,
    canManage: v.can_manage ?? (v.can_bind || v.configured),
    sharedPaths: v.shared_paths,
    reason: v.reason,
  }));
export type BoundWorkdir = z.output<typeof boundWorkdirSchema>;

const endpoint = "/api/seeyon/agents/bound-workdir";

async function request(wsId: string, target: string, init?: RequestInit) {
  const raw = await api.requestJSON(target, {
    ...init,
    headers: { "X-Workspace-ID": wsId, "X-Workspace-Slug": "" },
  });
  const value = parseWithFallback<BoundWorkdir | null>(raw, boundWorkdirSchema, null, {
    endpoint,
    redact: ["path"],
  });
  if (value === null) throw new Error("invalid_bound_workdir_response");
  return value;
}

export function boundWorkdirOptions(wsId: string, viewerId: string, agentId: string, runtimeId: string | null, confined: boolean) {
  return queryOptions({
    queryKey: ["seeyon-bound-workdir", wsId, viewerId, agentId, runtimeId, confined] as const,
    queryFn: () => request(wsId, `${endpoint}?${new URLSearchParams({ agent_id: agentId })}`),
  });
}

export function setBoundWorkdir(wsId: string, agentId: string, runtimeId: string, path: string, expectedRevision: string) {
  return request(wsId, endpoint, {
    method: "PUT",
    body: JSON.stringify({ agent_id: agentId, runtime_id: runtimeId, path, expected_revision: expectedRevision }),
  });
}

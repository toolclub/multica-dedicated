import { capabilitiesSchema, type PlazaCapabilities } from "./capabilities";
import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";
import type { ZodType } from "zod";
import {
  listingListSchema,
  plazaRoleListSchema,
  plazaRoleSchema,
  installationListSchema,
  type PlazaInstallation,
  operationListSchema,
  operationSchema,
  type CapabilityPackage,
  type GitLabIdentity,
  type PlazaListing,
  type PlazaOperation,
  type PlazaSelection,
  conversationsSchema,
  conversationSendSchema,
  bootstrapRegistrySchema,
  bootstrapWriteSchema,
  bootstrapEventsSchema,
  type PlazaConversation,
  type PlazaConversationSend,
  type PlazaBootstrapRegistry,
  type PlazaBootstrapVersion,
  type PlazaBootstrapEvents,
} from "./schema";

const base = "/api/seeyon/agents";
async function request<T>(
  path: string,
  schema: ZodType,
  init?: RequestInit,
  wsId?: string,
): Promise<T> {
  const data = await api.requestJSON(base + path, scoped(init, wsId));
  const result = parseWithFallback<T | null>(data, schema, null, {
    endpoint: base + path,
    redact: [
      "items",
      "draft",
      "selection",
      "context",
      "receipt",
      "gitlab",
      "token",
      "credentials",
      "messages",
      "content",
    ],
  });
  if (result === null) throw new Error("invalid_plaza_response");
  return result;
}
function scoped(
  init: RequestInit | undefined,
  wsId: string | undefined,
): RequestInit | undefined {
  if (!wsId) return init;
  return {
    ...init,
    headers: {
      ...init?.headers,
      "X-Workspace-ID": wsId,
      "X-Workspace-Slug": "",
    },
  };
}
function post(body: unknown): RequestInit {
  return { method: "POST", body: JSON.stringify(body) };
}
function selection(input: PlazaSelection) {
  return {
    workspace_id: input.workspaceId,
    listing_id: input.listingId ?? "",
    target_agent_id: input.targetAgentId ?? "",
    runtime_id: input.runtimeId,
    helper_agent_id: input.helperAgentId ?? "",
    source_agent_id: input.sourceAgentId ?? "",
    local_root: input.localRoot.trim(),
    name: input.name.trim(),
    role: input.role ?? "development",
    memory_mode: input.memoryMode ?? "none",
    ...(input.memoryEntries !== undefined ? { memory_entries: input.memoryEntries } : {}),
    personal_skills: input.personalSkills ?? false,
    rule_extensions: input.ruleExtensions ?? false,
    model: input.model ?? "",
    request_key: input.requestKey,
    product_line: input.productLine,
    install_mode: input.installMode ?? "auto",
    project_id: input.projectId ?? "",
    full_access: true,
  };
}
export const plazaApi = {
  capabilities: (id: string, releaseId: string, wsId: string) =>
    request<PlazaCapabilities>(
      `/${encodeURIComponent(id)}/capabilities?release_id=${encodeURIComponent(releaseId)}`,
      capabilitiesSchema,
      undefined,
      wsId,
    ),
  installations: (wsId?: string) =>
    request<{ items: PlazaInstallation[] }>(
      "/installations",
      installationListSchema,
      undefined,
      wsId,
    ),
  list: (
    search = "",
    wsId?: string,
    filter: { role?: string; author?: string; cursor?: string } = {},
  ) =>
    request<{ items: PlazaListing[]; nextCursor?: string }>(
      catalogPath(search, filter),
      listingListSchema,
      undefined,
      wsId,
    ),
  listRoles: (wsId: string) =>
    request<string[]>("/roles", plazaRoleListSchema, undefined, wsId),
  updateRole: (id: string, role: string, wsId: string) =>
    request<string>(
      `/${encodeURIComponent(id)}/role`,
      plazaRoleSchema,
      { method: "PATCH", body: JSON.stringify({ role }) },
      wsId,
    ),
  operations: (wsId?: string) =>
    request<{ items: PlazaOperation[] }>(
      "/operations",
      operationListSchema,
      undefined,
      wsId,
    ),
  operation: (id: string, wsId?: string) =>
    request<PlazaOperation>(
      `/operations/${encodeURIComponent(id)}`,
      operationSchema,
      undefined,
      wsId,
    ),
  prepare: (input: PlazaSelection) =>
    request<PlazaOperation>(
      "/prepare",
      operationSchema,
      post(selection(input)),
      input.workspaceId,
    ),
  // Installation always uses a private system assistant on the selected runtime.
  install: (id: string, input: PlazaSelection, gitlab?: GitLabIdentity) =>
    request<PlazaOperation>(
      `/${encodeURIComponent(id)}/install`,
      operationSchema,
      post({
        ...selection(input),
        helper_agent_id: "",
        ...(gitlab ? { gitlab } : {}),
      }),
      input.workspaceId,
    ),
  publish: (
    id: string,
    name: string,
    draft: CapabilityPackage,
    wsId?: string,
  ) =>
    request<PlazaOperation>(
      `/operations/${encodeURIComponent(id)}/publish`,
      operationSchema,
      post({ approved: true, name, draft }),
      wsId,
    ),
  register: (id: string, name: string, wsId?: string) =>
    request<PlazaOperation>(
      `/operations/${encodeURIComponent(id)}/register`,
      operationSchema,
      post({ name }),
      wsId,
    ),
  retry: (id: string, gitlab?: GitLabIdentity, wsId?: string) =>
    request<PlazaOperation>(
      `/operations/${encodeURIComponent(id)}/retry`,
      operationSchema,
      post(gitlab ? { gitlab } : {}),
      wsId,
    ),
  cancel: (id: string, wsId?: string) =>
    request<PlazaOperation>(
      `/operations/${encodeURIComponent(id)}/cancel`,
      operationSchema,
      post({}),
      wsId,
    ),
  withdraw: async (id: string, wsId?: string) => {
    await api.requestJSON(
      `${base}/${encodeURIComponent(id)}/withdraw`,
      scoped(post({}), wsId),
    );
  },
  conversations: (wsId: string, id: string) =>
    request<{ items: PlazaConversation[] }>(
      `/operations/${encodeURIComponent(id)}/conversations`,
      conversationsSchema,
      undefined,
      wsId,
    ),
  sendConversation: (
    wsId: string,
    id: string,
    sessionId: string,
    content: string,
    requestKey: string,
  ) =>
    request<PlazaConversationSend>(
      `/operations/${encodeURIComponent(id)}/conversations/${encodeURIComponent(sessionId)}/messages`,
      conversationSendSchema,
      post({ content, request_key: requestKey }),
      wsId,
    ),
  bootstrapVersions: (wsId: string) =>
    request<PlazaBootstrapRegistry>(
      "/bootstrap-versions",
      bootstrapRegistrySchema,
      undefined,
      wsId,
    ),
  uploadBootstrap: (wsId: string, file: Blob, sourceCommit: string) =>
    request<{ version: PlazaBootstrapVersion }>(
      `/bootstrap-versions${sourceCommit ? `?source_commit=${encodeURIComponent(sourceCommit)}` : ""}`,
      bootstrapWriteSchema,
      {
        method: "POST",
        body: file,
        headers: { "Content-Type": "application/octet-stream" },
      },
      wsId,
    ),
  activateBootstrap: (wsId: string, id: string) =>
    request<{ version: PlazaBootstrapVersion }>(
      `/bootstrap-versions/${encodeURIComponent(id)}/activate`,
      bootstrapWriteSchema,
      post({}),
      wsId,
    ),
  bootstrapEvents: (wsId: string) =>
    request<PlazaBootstrapEvents>(
      "/bootstrap-versions/events",
      bootstrapEventsSchema,
      undefined,
      wsId,
    ),
};

function catalogPath(
  search: string,
  filter: { role?: string; author?: string; cursor?: string },
) {
  const query = new URLSearchParams({
    ...(search ? { q: search } : {}),
    ...filter,
  }).toString();
  return query ? `/?${query}` : "/";
}

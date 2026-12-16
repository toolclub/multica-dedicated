import { queryOptions } from "@tanstack/react-query";
import { plazaApi } from "./api";
export const plazaKeys = {
  all: () => ["seeyon-agent-plaza"] as const,
  listings: (userId = "", wsId = "") =>
    [...plazaKeys.all(), wsId, userId, "listings"] as const,
  installations: (userId: string, wsId: string) =>
    [...plazaKeys.all(), wsId, userId, "installations"] as const,
  operations: (userId: string, wsId = "") =>
    [...plazaKeys.all(), wsId, userId, "operations"] as const,
  operation: (userId: string, id: string, wsId = "") =>
    [...plazaKeys.operations(userId, wsId), id] as const,
  conversations: (userId: string, wsId: string, id: string) =>
    [...plazaKeys.operation(userId, id, wsId), "conversations"] as const,
  bootstrap: (userId: string, wsId: string) =>
    [...plazaKeys.all(), wsId, userId, "bootstrap"] as const,
  bootstrapEvents: (userId: string, wsId: string) =>
    [...plazaKeys.bootstrap(userId, wsId), "events"] as const,
};
export function plazaRolesOptions(userId: string, wsId: string) {
  return queryOptions({
    queryKey: [...plazaKeys.listings(userId, wsId), "roles"],
    queryFn: () => plazaApi.listRoles(wsId),
    enabled: !!userId && !!wsId,
    staleTime: 30_000,
  });
}
export function plazaCapabilitiesOptions(userId: string, wsId: string, listingId: string, releaseId: string) {
  return queryOptions({
    queryKey: [...plazaKeys.listings(userId, wsId), "capabilities", listingId, releaseId],
    queryFn: () => plazaApi.capabilities(listingId, releaseId, wsId),
    enabled: !!userId && !!wsId && !!listingId && !!releaseId,
    staleTime: 60_000,
  });
}
export function plazaOperationsOptions(userId: string, wsId: string) {
  return queryOptions({
    queryKey: plazaKeys.operations(userId, wsId),
    queryFn: () => plazaApi.operations(wsId),
    enabled: !!userId && !!wsId,
    staleTime: 0,
    refetchInterval: 15_000,
  });
}
export function plazaOperationOptions(
  userId: string,
  id: string,
  wsId: string,
) {
  return queryOptions({
    queryKey: plazaKeys.operation(userId, id, wsId),
    queryFn: async () => {
      const operation = await plazaApi.operation(id, wsId);
      if (operation.workspaceId !== wsId)
        throw new Error("workspace_scope_mismatch");
      return operation;
    },
    enabled: !!userId && !!wsId && !!id,
    refetchInterval: (q) =>
      q.state.data && ["pending", "running"].includes(q.state.data.state)
        ? 3_000
        : false,
  });
}
export function plazaInstallationsOptions(userId: string, wsId: string) {
  return queryOptions({
    queryKey: plazaKeys.installations(userId, wsId),
    queryFn: () => plazaApi.installations(wsId),
    enabled: !!userId && !!wsId,
    staleTime: 15_000,
  });
}
export function plazaConversationsOptions(
  userId: string,
  wsId: string,
  id: string,
) {
  return queryOptions({
    queryKey: plazaKeys.conversations(userId, wsId, id),
    queryFn: () => plazaApi.conversations(wsId, id),
    enabled: !!userId && !!wsId && !!id,
    staleTime: 0,
    refetchInterval: 5_000,
  });
}
export function plazaBootstrapOptions(userId: string, wsId: string) {
  return queryOptions({
    queryKey: plazaKeys.bootstrap(userId, wsId),
    queryFn: () => plazaApi.bootstrapVersions(wsId),
    enabled: !!userId && !!wsId,
    staleTime: 15_000,
  });
}
export function plazaBootstrapEventsOptions(
  userId: string,
  wsId: string,
  enabled: boolean,
) {
  return queryOptions({
    queryKey: plazaKeys.bootstrapEvents(userId, wsId),
    queryFn: () => plazaApi.bootstrapEvents(wsId),
    enabled: enabled && !!userId && !!wsId,
    staleTime: 0,
  });
}

import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "../../api";
import { agentAppsApi } from "./api";
import { isAppOperationPending } from "./schema";

export function isAppOperationExpiredError(error: unknown): boolean {
  return error instanceof ApiError && (error.status === 404 || error.status === 410);
}

export const agentAppsKeys = {
  all: (wsId: string) => ["seeyon-agent-apps", wsId] as const,
  agent: (wsId: string, agentId: string) => ["seeyon-agent-apps", wsId, "agent", agentId] as const,
};
export const appCatalogOptions = (wsId: string) => queryOptions({
  queryKey: [...agentAppsKeys.all(wsId), "catalog"], queryFn: () => agentAppsApi.catalog(wsId), enabled: !!wsId, staleTime: 60_000,
});
export const agentAppsOptions = (wsId: string, agentId: string, runtimeId = "") => queryOptions({
  queryKey: [...agentAppsKeys.agent(wsId, agentId), runtimeId, "list"],
  queryFn: () => agentAppsApi.list(wsId, agentId), enabled: !!wsId && !!agentId,
  staleTime: 30_000,
});
export const agentAppOptions = (wsId: string, agentId: string, appId: string, runtimeId = "") => queryOptions({
  queryKey: [...agentAppsKeys.agent(wsId, agentId), runtimeId, "detail", appId],
  queryFn: () => agentAppsApi.detail(wsId, agentId, appId), enabled: !!wsId && !!agentId && !!appId,
  staleTime: 30_000,
});
export const appOperationOptions = (wsId: string, operationId: string) => queryOptions({
  queryKey: [...agentAppsKeys.all(wsId), "operation", operationId],
  queryFn: () => agentAppsApi.operation(wsId, operationId), enabled: !!wsId && !!operationId,
  staleTime: 0, gcTime: 0,
  retry: (failureCount, error) => !isAppOperationExpiredError(error) && failureCount < 1,
  refetchIntervalInBackground: true,
  refetchInterval: (query) => !isAppOperationExpiredError(query.state.error) && isAppOperationPending(query.state.data) ? 1_500 : false,
  meta: { persist: false },
});
export const appSkillOptions = (wsId: string, appId: string, skillName: string) => queryOptions({
  queryKey: [...agentAppsKeys.all(wsId), "skill", appId, skillName],
  queryFn: () => agentAppsApi.skill(wsId, appId, skillName), enabled: !!wsId && !!appId && !!skillName,
  staleTime: 60_000,
});

export function useAgentAppMutation<T, R>(wsId: string, agentId: string, mutationFn: (input: T) => Promise<R>) {
  const client = useQueryClient();
  return useMutation({ mutationFn, gcTime: 0, onSettled: async () => {
    await client.invalidateQueries({ queryKey: agentAppsKeys.agent(wsId, agentId) });
  } });
}

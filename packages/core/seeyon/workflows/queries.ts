import { queryOptions } from "@tanstack/react-query";
import { workflowApi } from "./api";
import type { WorkflowOwner } from "./schema";
export const workflowReferencePollInterval = (count: number) => count > 0 ? 30_000 : false;
export const workflowExecutionPollInterval = (state?: string) => state === "completed" ? 30_000 : 5_000;
export const workflowKeys = {
  all: (wsId: string) => ["workspaces", wsId, "seeyon-workflows"] as const,
  panel: (wsId: string, kind: string) => ["workspaces", wsId, "workflow-panel-chat", kind] as const,
  statusContexts: (wsId: string) => [...workflowKeys.all(wsId), "status-contexts"] as const,
  execution: (wsId: string, id: string) => [...workflowKeys.all(wsId), "execution", id] as const,
};
export const workflowExecutionOptions = (wsId: string, id: string) =>
  queryOptions({
    queryKey: workflowKeys.execution(wsId, id),
    queryFn: () => workflowApi.execution(id),
    refetchInterval: (query) => workflowExecutionPollInterval(query.state.data?.state),
    refetchOnWindowFocus: true,
  });
export const workflowConfigOptions = (wsId: string, workspaceSlug?: string) =>
  queryOptions({
    queryKey: [...workflowKeys.all(wsId), "config"],
    queryFn: () => workflowApi.config(workspaceSlug),
    staleTime: 30_000,
  });
export const workflowTemplatesOptions = (wsId: string, deleted = false) =>
  queryOptions({
    queryKey: [...workflowKeys.all(wsId), "templates", deleted],
    queryFn: () => workflowApi.templates(deleted),
  });
export const workflowReferencesOptions = (wsId: string, owner: WorkflowOwner, inherit = false) =>
  queryOptions({
    queryKey: [
      ...workflowKeys.all(wsId),
      "references",
      owner.chatSessionId ?? "",
      owner.issueId ?? "",
      inherit,
    ],
    queryFn: () => workflowApi.references(owner, inherit),
    refetchInterval: (query) => workflowReferencePollInterval(query.state.data?.length ?? 0),
    refetchOnWindowFocus: "always",
  });

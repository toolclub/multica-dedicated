import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, parseWithFallback } from "../../api";
import { ChatSessionSchema } from "../../api/schemas";
import { useAuthStore } from "../../auth";
import { chatKeys } from "../../chat/queries";
import type { ChatSession } from "../../types";
import { workflowApi } from "./api";
import type { WorkflowDocument } from "./schema";

export type PanelMessage = { content: string; attachmentIds?: string[]; decisionId?: string };

export function usePanelConversation(document: WorkflowDocument, agentId: string) {
  const qc = useQueryClient();
  const member = useAuthStore((state) => state.user?.id);
  const { workspaceId, id, issueId, projectId } = document;
  const queryKey = [
    "workspaces",
    workspaceId,
    "workflow-panel-chat",
    id,
    issueId,
    projectId,
    member,
    agentId,
  ] as const;
  const conversation = useQuery({
    queryKey,
    enabled: !!member && !!issueId,
    queryFn: () => workflowApi.panelChat(id, agentId),
    refetchOnMount: "always",
  });
  const send = useMutation({
    retry: false,
    mutationFn: async ({ content, attachmentIds, decisionId }: PanelMessage) => {
      let sessionId = conversation.data;
      if (sessionId == null) throw new Error("Missing workflow chat");
      if (!sessionId) {
        const raw = await api.createChatSession({
          agent_id: agentId,
          project_id: projectId,
          workflow_panel_reference_id: id,
          title: document.activeName ?? document.name,
        });
        const session = parseWithFallback<ChatSession | null>(raw, ChatSessionSchema, null, {
          endpoint: "POST /api/chat/sessions",
        });
        if (
          !session?.id ||
          session.agent_id !== agentId ||
          session.creator_id !== member ||
          session.workspace_id !== workspaceId ||
          (session.project_id ?? null) !== projectId
        ) {
          throw new Error("Invalid workflow chat");
        }
        sessionId = session.id;
        await qc.cancelQueries({ queryKey });
        qc.setQueryData(queryKey, sessionId);
      }
      try {
        return decisionId
          ? await api.sendChatMessage(sessionId, content, undefined, undefined, decisionId)
          : await api.sendChatMessage(sessionId, content, attachmentIds);
      } finally {
        for (const key of [
          chatKeys.sessions(workspaceId),
          chatKeys.messages(sessionId),
          chatKeys.messagesPage(sessionId),
          chatKeys.pendingTask(sessionId),
        ]) {
          void qc.invalidateQueries({ queryKey: key });
        }
      }
    },
    onError: () => {
      void conversation.refetch();
    },
  });
  return { conversation, send };
}

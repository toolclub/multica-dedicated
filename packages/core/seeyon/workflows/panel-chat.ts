import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, parseWithFallback } from "../../api";
import { ChatSessionSchema } from "../../api/schemas";
import { useAuthStore } from "../../auth";
import { chatKeys } from "../../chat/queries";
import type { ChatSession } from "../../types";
import { workflowApi } from "./api";
import { workflowKeys } from "./queries";
import type { WorkflowDocument } from "./schema";

export type PanelMessage = { content: string; attachmentIds?: string[]; decisionId?: string };

export type TemplatePanelOptions = {
  workspaceId: string;
  ensureTemplate: () => Promise<WorkflowDocument>;
};

export function usePanelConversation(
  document: WorkflowDocument | undefined,
  agentId: string,
  template?: TemplatePanelOptions,
) {
  const qc = useQueryClient();
  const member = useAuthStore((state) => state.user?.id);
  const workspaceId = template?.workspaceId ?? document?.workspaceId ?? "";
  const panelKey = (target?: WorkflowDocument) => [
    ...workflowKeys.panel(workspaceId, template ? "template" : "reference"),
    target?.id,
    target?.issueId,
    target?.projectId,
    member,
    agentId,
  ] as const;
  const conversation = useQuery({
    queryKey: panelKey(document),
    enabled: !!member && !!document && (document.kind === "template" || !!document.issueId),
    queryFn: () => document ? workflowApi.panelChat(document.id, agentId, document.kind) : "",
    // A blank template has no server identity until the first send.
    initialData: template && !document ? "" : undefined,
    // Keep the first message mounted while the newly saved draft receives its ID.
    placeholderData: (previous) => template && previous === "" ? "" : undefined,
    refetchOnMount: "always",
  });
  const send = useMutation({
    retry: false,
    mutationFn: async ({ content, attachmentIds, decisionId }: PanelMessage) => {
      let sessionId = conversation.data;
      if (sessionId == null) throw new Error("Missing workflow chat");
      const target = template ? await template.ensureTemplate() : document;
      if (!target || target.workspaceId !== workspaceId || (document && target.id !== document.id) ||
          (template && target.kind !== "template")) {
        throw new Error("Invalid workflow panel target");
      }
      const workspace = { workspaceId };
      if (!sessionId) {
        const queryKey = panelKey(target);
        const { id, projectId } = target;
        const raw = await api.createChatSession({
          agent_id: agentId,
          project_id: projectId,
          workflow_panel_reference_id: id,
          title: template ? target.name : target.activeName ?? target.name,
        }, workspace);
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
          ? await api.sendChatMessage(sessionId, content, undefined, { workspace }, decisionId)
          : await api.sendChatMessage(sessionId, content, attachmentIds, { workspace });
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
      if (document) void conversation.refetch();
    },
  });
  return { conversation, send };
}

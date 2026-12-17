import { useRef } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, parseWithFallback } from "../../api";
import { ChatSessionSchema } from "../../api/schemas";
import { chatKeys } from "../../chat/queries";
import type { ChatSession } from "../../types";
import { useAuthStore } from "../../auth";
import { findWorkflowMika } from "./mika";
import { workflowApi } from "./api";
import { workflowKeys } from "./queries";
import type { WorkflowAttachment } from "./schema";

export type WorkflowConversationInput = {
  attachment: WorkflowAttachment;
  content: string;
  attachmentIds?: string[];
  projectId?: string | null;
  userId?: string | null;
};
export type PendingWorkflowConversation = { sessionId: string; projectId: string; content: string };
export async function openWorkflowConversation(
  input: WorkflowConversationInput,
  pending: Map<string, PendingWorkflowConversation>,
) {
  const id = input.attachment.workflow_reference_id;
  const reference = await workflowApi.get(id);
  const workspace = { workspaceId: reference.workspaceId };
  const previous = pending.get(id);
  if (!reference.projectId || (input.projectId && input.projectId !== reference.projectId)) {
    throw new Error("workflow_project_mismatch");
  }
  // Capture binds the reference atomically with the accepted first message.
  // A lost response must not cause another conversation or duplicate send.
  if (reference.chatSessionId) {
    const session = await api.getChatSession(reference.chatSessionId);
    if (!session.id) throw new Error("Invalid workflow conversation response");
    return { session, keepDraft: !previous || previous.content !== input.content };
  }
  if (reference.activeRevision !== input.attachment.workflow_revision) throw new Error("workflow_plan_changed");
  let session = previous?.projectId === reference.projectId ? await api.getChatSession(previous.sessionId) : undefined;
  if (session && (!session.id || session.project_id !== reference.projectId)) throw new Error("workflow_project_mismatch");
  if (!session) {
    const [agents, members] = await Promise.all([api.listAgents({workspace_id: reference.workspaceId}), api.listMembers(reference.workspaceId)]);
    const role = members.find(member => member.user_id === input.userId)?.role ?? null;
    const mika = findWorkflowMika(agents, {userId: input.userId ?? null, role});
    if (!mika) throw new Error("workflow_coordinator_required");
    const created = parseWithFallback<ChatSession | null>(
      await api.createChatSession({agent_id:mika.id,title:reference.name,project_id:reference.projectId}, workspace),
      ChatSessionSchema, null, {endpoint:"POST /api/chat/sessions"},
    );
    if (!created?.id) throw new Error("Invalid workflow conversation response");
    session = created;
  }
  pending.set(id, {sessionId:session.id, projectId:reference.projectId, content:input.content});
  await api.sendChatMessage(session.id, input.content, input.attachmentIds, { ...input.attachment, workspace });
  return { session, keepDraft: false };
}
export function useWorkflowConversation(wsId: string) {
  const qc = useQueryClient();
  const userId = useAuthStore((state) => state.user?.id);
  const pending = useRef(new Map<string, PendingWorkflowConversation>());
  return useMutation({
    mutationFn: (input: WorkflowConversationInput) => openWorkflowConversation({...input,userId}, pending.current),
    retry: false,
    onSuccess: ({session}) => {
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (previous) =>
        previous && [session, ...previous.filter((row) => row.id !== session.id)],
      );
      void qc.invalidateQueries({queryKey:chatKeys.sessions(wsId)});
      void qc.invalidateQueries({queryKey:workflowKeys.all(wsId)});
    },
  });
}

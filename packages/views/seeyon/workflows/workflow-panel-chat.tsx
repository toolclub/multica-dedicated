"use client";

import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { GitBranch, Target as MousePointerClick, X } from "@multica/ui/icons";
import { toast } from "sonner";
import { useAuthStore } from "@multica/core/auth";
import { useChatStore } from "@multica/core/chat";
import { chatSessionsOptions, pendingChatTaskOptions } from "@multica/core/chat/queries";
import { useMarkChatSessionRead } from "@multica/core/chat/mutations";
import {
  matchesAppliedPlan,
  usePanelConversation,
  workflowKeys,
  type TemplatePanelOptions,
  type WorkflowDocument,
  type PanelMessage,
} from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { ChatInput } from "../../chat/components/chat-input";
import { ChatQueue } from "../../chat/components/chat-queue";
import { ChatWindowMessages } from "../../chat/components/chat-window-messages";
import { useChatDraftRestore } from "../../chat/components/use-chat-draft-restore";
import { useChatTaskActions } from "../../chat/components/use-chat-task-actions";
import { useAppForeground } from "../../common/use-app-foreground";
import { useT } from "../../i18n";

type Props = {
  agentId: string;
  document?: WorkflowDocument;
  template?: TemplatePanelOptions;
  target?: string;
  targetKey?: string;
  localEdits: boolean;
  active: boolean;
  clearTarget: () => void;
};

export default function WorkflowPanelChat({
  document,
  template,
  agentId,
  target,
  targetKey,
  active,
  localEdits,
  clearTarget,
}: Props) {
  const { t } = useT("workflowOrchestration");
  const { t: chat } = useT("chat");
  const qc = useQueryClient();
  const { conversation, send } = usePanelConversation(document, agentId, template);
  const session = conversation.data || null;
  const ws = template?.workspaceId ?? document?.workspaceId ?? "";
  const pending = useQuery({ ...pendingChatTaskOptions(session ?? ""), refetchOnMount: "always" });
  const taskId = pending.data?.task_id;
  const canQueue = pending.data?.supports_queue === true;
  const previous = useRef(taskId);
  const visible = useAppForeground() && active;
  const { restoreDraftRequest, enqueueLocalRestore, handleRestoreDraftApplied } = useChatDraftRestore(
    session,
    visible,
  );
  const actions = useChatTaskActions(session, enqueueLocalRestore);
  const { mutate: markRead } = useMarkChatSessionRead();
  const { data: unread } = useQuery({
    ...chatSessionsOptions(ws),
    enabled: !!session && visible,
    select: (rows) => rows.some((row) => row.id === session && row.has_unread),
  });
  useEffect(() => {
    if (session && visible && unread) markRead(session);
  }, [markRead, session, visible, unread]);
  useEffect(() => {
    if (previous.current && previous.current !== taskId) void qc.invalidateQueries({ queryKey: workflowKeys.all(ws) });
    previous.current = taskId;
  }, [qc, taskId, ws]);
  const lock = useRef(false);
  async function submit(message: PanelMessage) {
    if (lock.current || (taskId && !canQueue) || conversation.isError || conversation.isPending) return false;
    lock.current = true;
    try {
      const receipt = await send.mutateAsync(message);
      if ("decision_resolved" in receipt) {
        toast.info(chat(($) => $.message_list.decision_resolved));
        return false;
      }
      if (message.attachmentIds?.length && receipt.attachment_ids) {
        const bound = new Set(receipt.attachment_ids);
        if (message.attachmentIds.some((id) => !bound.has(id))) {
          toast.error(chat(($) => $.input.attachment_bind_failed_toast));
        }
      }
      return true;
    } catch {
      return false;
    } finally {
      lock.current = false;
    }
  }
  const member = useAuthStore((state) => state.user?.id);
  const [slot, setSlot] = useState(document?.id);
  const editor = ["workflow-panel", ws, member, slot ?? "new-template", agentId].join(":");
  // Let ChatInput commit the first send to its original slot. Then carry any
  // retained text and uploads (including failed sends) to the new document.
  useLayoutEffect(() => {
    if (!template || slot || !document?.id || send.isPending) return;
    const store = useChatStore.getState();
    const next = ["workflow-panel", ws, member, document.id, agentId].join(":");
    const keys = new Set([...Object.keys(store.inputDrafts), ...Object.keys(store.inputDraftAttachments)]);
    for (const key of keys) {
      if (!key.startsWith(editor + ":")) continue;
      const to = next + key.slice(editor.length);
      if (store.inputDrafts[key]) store.setInputDraft(to, store.inputDrafts[key]);
      const files = store.inputDraftAttachments[key];
      if (files?.length) store.setInputDraftAttachments(to, files);
      store.clearInputDraft(key);
    }
    setSlot(document.id);
  }, [agentId, document?.id, editor, member, send.isPending, slot, template, ws]);
  const draft = editor + ":" + (targetKey ?? "whole");
  const currentDraft = useRef(draft);
  useLayoutEffect(() => {
    currentDraft.current = draft;
  }, [draft]);
  // A cancelled turn carries its original visible target. If the selection has
  // changed, restore the full text in the workflow slot, never under a new step.
  const focus = template && targetKey && target
    ? [target, targetKey].map(value => value.replace(/[\r\n[\]]/g, " ")).join(" · ")
    : target;
  const prefix = focus ? `[${focus}]\n` : "";
  const restore = restoreDraftRequest?.sessionId === session && visible ? restoreDraftRequest : null;
  const differentTarget = !!restore && !!prefix && !restore.content.startsWith(prefix);
  useEffect(() => {
    if (differentTarget) clearTarget();
  }, [differentTarget, clearTarget]);
  const title = template ? t(($) => $.panel.templateTitle) : t(($) => $.panel.title);
  const published = template && !localEdits && document?.published && document.activeRevision && matchesAppliedPlan(document);
  const emptyTemplate = template && !document?.graph.nodes.length && !target;
  return (
    <section
      data-testid="workflow-panel-chat"
      aria-label={title}
      className="flex h-full min-h-0 min-w-0 flex-col overflow-hidden @container"
    >
      <header className="shrink-0 space-y-1 border-b border-surface-border px-4 py-3">
        <h3 className="flex items-center gap-2 text-body-sm font-semibold">
          <span aria-hidden="true">🦄</span>
          {title}
          <span className="ml-auto text-caption font-normal text-muted-foreground">
            {published ? `${t(($) => $.editor.published)} · v${document.activeRevision}`
              : template ? t(($) => $.editor.draft) : `v${document?.activeRevision}`}
          </span>
        </h3>
        <p className="text-caption text-muted-foreground">{template ? t(($) => $.panel.templateScope) : t(($) => $.panel.scope)}</p>
        {localEdits && (
          <p role="status" className="text-caption text-warning">
            {template ? t(($) => $.panel.templateSave) : t(($) => $.panel.draft)}
          </p>
        )}
      </header>
      {conversation.isError || pending.isError ? (
        <div className="flex flex-1 items-center justify-center gap-2 text-caption">
          <span role="alert">{t(($) => $.editor.unavailable)}</span>
          <Button
            size="xs"
            variant="outline"
            onClick={() => {
              void conversation.refetch();
              if (session) void pending.refetch();
            }}
          >
            {t(($) => $.editor.retry)}
          </Button>
        </div>
      ) : conversation.isPending ? (
        <p role="status" className="flex-1 p-4 text-caption">
          {t(($) => $.editor.loading)}
        </p>
      ) : (
        <>
          <ChatWindowMessages
            key={session ?? "new"}
            sessionId={session}
            pendingTask={pending.data}
            pendingTaskLoading={pending.isLoading}
            availability={undefined}
            quickActionsDisabled={!!taskId || send.isPending}
            quickActionsPendingMessageId={null}
            onQuickAction={(choice, decisionId) =>
              submit({ content: decisionId ? choice.label : (template ? prefix : "") + choice.prompt, decisionId })
            }
          >
            <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-2 overflow-auto break-words px-5 text-center">
              <MousePointerClick aria-hidden="true" className="size-5 shrink-0 text-brand" />
              <p className="line-clamp-2 max-w-full text-body-sm font-medium">{target ?? (emptyTemplate ? t(($) => $.panel.templateStart) : t(($) => $.panel.select))}</p>
              <p className="text-caption text-muted-foreground">{emptyTemplate ? t(($) => $.panel.templateExample) : t(($) => $.panel.example)}</p>
            </div>
          </ChatWindowMessages>
          {send.isError && (
            <p role="alert" className="px-4 py-1 text-caption text-destructive">
              {t(($) => $.panel.failure)}
            </p>
          )}
          <div
            className="flex shrink-0 items-center gap-1.5 px-4 py-1 text-caption text-muted-foreground"
            aria-live="polite"
          >
            <GitBranch className="size-3.5 shrink-0 text-brand" aria-hidden="true" />
            <span className="truncate" title={target}>
              {target ?? t(($) => $.panel.whole)}
            </span>
            {target && (
              <Button
                type="button"
                size="icon-xs"
                variant="ghost"
                aria-label={t(($) => $.panel.whole)}
                onClick={clearTarget}
              >
                <X aria-hidden="true" className="size-3.5" />
              </Button>
            )}
          </div>
          <ChatQueue
            tasks={pending.data?.queued_tasks ?? []}
            headStatus={pending.data?.status}
            onSendNow={actions.handleSendQueuedTaskNow}
            onEdit={actions.handleEditQueuedTask}
            onRemove={actions.handleRemoveQueuedTask}
            onClear={actions.handleClearQueuedTasks}
          />
          <ChatInput
            agentName="Mika"
            uploadEnabled
            draftKeyOverride={draft}
            editorKeyOverride={editor}
            restoreDraftRequest={
              restore && !differentTarget
                ? { ...restore, sessionId: draft, content: restore.content.slice(prefix.length) }
                : null
            }
            onRestoreDraftApplied={handleRestoreDraftApplied}
            onStop={() => {
              if (taskId && session)
                void actions.cancelChatTask(taskId, session, {
                  source: "active-input",
                  restoreDraftToInput: true,
                });
            }}
            isRunning={!!taskId}
            allowSubmitWhileRunning={canQueue}
            onSend={async (content, attachmentIds, commitInput) => {
              const sent = await submit({ content: prefix + content, attachmentIds });
              if (sent) commitInput({ clearEditor: currentDraft.current === draft });
              return sent;
            }}
          />
        </>
      )}
    </section>
  );
}

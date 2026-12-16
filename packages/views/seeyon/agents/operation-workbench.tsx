"use client";

import { useMemo } from "react";
import type { AgentRuntime } from "@multica/core/types";
import { OperationNavigation } from "./runtime-records";
import { RunMemoryContext } from "./run-memory-context";
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Loader2, RefreshCw, Send } from "@multica/ui/icons";
import {
  chatKeys,
  chatMessagesPageOptions,
  pendingChatTaskOptions,
  useTaskMessages,
} from "@multica/core/chat/queries";
import { upsertChatMessageToCaches } from "@multica/core/chat/message-cache";
import {
  plazaApi,
  plazaKeys,
  plazaConversationsOptions,
  selectedConversation,
  isBootstrapMessage,
  retainedTraceTaskIds,
  conversationDraftKey,
  usePlazaConversationDrafts,
  type PlazaOperation,
  type PlazaConversation,
} from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  ChatMessageList,
  ChatMessageSkeleton,
} from "../../chat/components/chat-message-list";
import { useT } from "../../i18n";
import { buildTimeline, redactSecrets } from "../../common/task-transcript";
import {
  traceEventCopyText,
  traceEventSummary,
} from "../../common/task-transcript/trace-event-presenter";

function RetainedExecutionTrace({ taskId }: { taskId: string }) {
  const { t } = useT("agents");
  const trace = useTaskMessages(taskId, false);
  const items = useMemo(() => buildTimeline(trace.data ?? []), [trace.data]);
  if (trace.error)
    return (
      <p role="alert" className="px-4 py-2 text-caption text-destructive">
        {t(($) => $.plaza.workbench.trace_failed)}
        <Button size="sm" variant="ghost" onClick={() => void trace.refetch()}>
          {t(($) => $.plaza.refresh)}
        </Button>
      </p>
    );
  if (!items.length) return null;
  return (
    <details className="shrink-0 border-t px-4 py-2" open>
      <summary className="cursor-pointer text-caption font-medium">
        {t(($) => $.plaza.workbench.retained_trace)}
      </summary>
      <p className="mt-1 text-caption text-muted-foreground">
        {t(($) => $.plaza.workbench.retained_trace_hint)}
      </p>
      <ol className="mt-2 max-h-56 space-y-1 overflow-auto">
        {items.map((item) => (
          <li key={item.seq}>
            <details className="rounded-sm border p-2 text-caption">
              <summary className="cursor-pointer break-words">
                {redactSecrets(
                  traceEventSummary(item, { formatText: redactSecrets }),
                ) ||
                  item.tool ||
                  item.type}
              </summary>
              <pre className="mt-2 whitespace-pre-wrap break-words font-mono">
                {redactSecrets(traceEventCopyText(item))}
              </pre>
              {item.output_truncated && (
                <p className="mt-1 text-muted-foreground">
                  {t(($) => $.plaza.workbench.trace_truncated)}
                </p>
              )}
            </details>
          </li>
        ))}
      </ol>
    </details>
  );
}

export function OperationWorkbench({
  operation,
  operations,
  runtimes = [],
  userId,
  selectedSessionId,
  onOperation,
  onSession,
}: {
  operation: PlazaOperation;
  operations: PlazaOperation[];
  runtimes?: AgentRuntime[];
  userId: string;
  selectedSessionId: string;
  onOperation: (id: string) => void;
  onSession: (id: string) => void;
}) {
  const { t } = useT("agents");
  const conversations = useQuery(
    plazaConversationsOptions(userId, operation.workspaceId, operation.id),
  );
  const current = selectedConversation(
    conversations.data?.items ?? [],
    selectedSessionId,
  );
  return (
    <section
      className="overflow-hidden rounded-xl border border-border"
      aria-label={t(($) => $.plaza.workbench.title)}
    >
      <header className="flex items-center justify-between gap-3 border-b px-4 py-3">
        <div>
          <h3 className="text-body font-semibold">
            {t(($) => $.plaza.workbench.title)}
          </h3>
        </div>
        <Button
          variant="ghost"
          size="sm"
          aria-label={t(($) => $.plaza.refresh)}
          onClick={() => void conversations.refetch()}
        >
          <RefreshCw className="size-4" />
        </Button>
      </header>
      <div className="grid min-h-[32rem] md:grid-cols-[13rem_minmax(0,1fr)]">
        <aside className="flex h-80 min-h-0 flex-col overflow-hidden border-b md:h-[38rem] md:border-r md:border-b-0">
          <nav
            aria-label={t(($) => $.plaza.operations)}
            className="min-h-0 flex-1 overflow-y-auto p-3"
          >
            <h4 className="mb-2 text-caption font-semibold text-muted-foreground">
              {t(($) => $.plaza.operations)}
            </h4>
            <OperationNavigation
              operations={operations}
              runtimes={runtimes}
              activeId={operation.id}
              onOperation={onOperation}
            />
          </nav>
          <section
            aria-label={t(($) => $.plaza.workbench.attempts)}
            className="h-40 shrink-0 overflow-y-auto border-t p-3"
          >
            <h4 className="mb-2 text-caption font-semibold text-muted-foreground">
              {t(($) => $.plaza.workbench.attempts)}
            </h4>
            {conversations.isPending && (
              <p className="text-caption">{t(($) => $.plaza.loading)}</p>
            )}
            {conversations.data?.items.map((item) => (
              <button
                key={item.sessionId}
                type="button"
                onClick={() => onSession(item.sessionId)}
                aria-current={
                  item.sessionId === current?.sessionId ? "true" : undefined
                }
                className={`mb-1 w-full rounded-lg px-2 py-2 text-left text-body ${item.sessionId === current?.sessionId ? "bg-muted font-semibold" : "hover:bg-muted/60"}`}
              >
                <span>
                  {t(($) => $.plaza.workbench.attempt, {
                    number: item.attempt,
                  })}
                </span>
                <span className="block text-caption font-normal text-muted-foreground">
                  {item.current
                    ? t(($) => $.plaza.workbench.current)
                    : t(($) => $.plaza.workbench.history)}
                </span>
              </button>
            ))}
          </section>
        </aside>
        <div className="min-w-0">
          {conversations.error && (
            <p role="alert" className="p-4 text-body text-destructive">
              {t(($) => $.plaza.workbench.load_failed)}
            </p>
          )}
          {!conversations.error && current ? (
            <ConversationPane
              key={current.sessionId}
              userId={userId}
              operation={operation}
              conversation={current}
            />
          ) : (
            !conversations.isPending &&
            !conversations.error && (
              <p className="p-5 text-body text-muted-foreground">
                {t(($) => $.plaza.workbench.no_conversation)}
              </p>
            )
          )}
        </div>
      </div>
    </section>
  );
}

function ConversationPane({
  userId,
  operation: op,
  conversation,
}: {
  userId: string;
  operation: PlazaOperation;
  conversation: PlazaConversation;
}) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const session = conversation.sessionId;
  const active = conversation.current;
  const messages = useInfiniteQuery({
    ...chatMessagesPageOptions(session),
    refetchOnMount: "always",
    refetchInterval: active ? 10_000 : false,
  });
  const pending = useQuery({
    ...pendingChatTaskOptions(session),
    refetchOnMount: "always",
    refetchInterval: active ? 3_000 : false,
  });
  useTaskMessages(
    pending.data?.task_id ?? conversation.taskId,
    active && !!pending.data?.task_id,
  );
  const allMessages = useMemo(
    () =>
      [...(messages.data?.pages ?? [])]
        .reverse()
        .flatMap((page) => page.messages),
    [messages.data],
  );
  const kickoff = allMessages.filter((message) =>
    isBootstrapMessage(message, op.id, conversation),
  );
  const visible = allMessages.filter(
    (message) => !isBootstrapMessage(message, op.id, conversation),
  );
  const retainedTraces =
    messages.isSuccess && pending.isSuccess
      ? retainedTraceTaskIds(allMessages, conversation.taskId, pending.data)
      : [];
  const key = conversationDraftKey(userId, op.workspaceId, op.id, session);
  const draft = usePlazaConversationDrafts((state) => state.drafts[key]);
  const write = usePlazaConversationDrafts((state) => state.write);
  const send = useMutation({
    mutationFn: (input: { content: string; requestKey: string }) =>
      plazaApi.sendConversation(
        op.workspaceId,
        op.id,
        session,
        input.content,
        input.requestKey,
      ),
    onSuccess: async (result, input) => {
      upsertChatMessageToCaches(client, result.sessionId, {
        id: result.messageId,
        chat_session_id: result.sessionId,
        role: "user",
        content: input.content,
        task_id: result.taskId,
        created_at: result.createdAt,
      });
      usePlazaConversationDrafts.getState().acknowledge(key, input.requestKey);
      await Promise.all([
        client.invalidateQueries({ queryKey: chatKeys.messagesPage(session) }),
        client.invalidateQueries({ queryKey: chatKeys.pendingTask(session) }),
        client.invalidateQueries({
          queryKey: plazaKeys.conversations(userId, op.workspaceId, op.id),
        }),
      ]);
    },
  });
  const canSend =
    conversation.current &&
    conversation.canSend &&
    messages.isSuccess &&
    pending.isSuccess &&
    !messages.error &&
    !pending.error;
  return (
    <div className="flex h-[38rem] min-h-0 flex-col @container">
      <div className="flex shrink-0 items-center justify-between gap-2 border-b px-3 py-2">
        <span className="text-caption text-muted-foreground">
          {t(($) => $.plaza.workbench.attempt, {
            number: conversation.attempt,
          })}
        </span>
        <Button
          size="sm"
          variant="ghost"
          onClick={() => {
            void messages.refetch();
            void pending.refetch();
          }}
        >
          {t(($) => $.plaza.refresh)}
        </Button>
      </div>
      {kickoff.map((message) => (
        <details key={message.id} className="shrink-0 border-b px-4 py-2">
          <summary className="cursor-pointer text-caption text-muted-foreground">
            {t(($) => $.plaza.workbench.bootstrap)}
          </summary>
          <pre className="mt-2 max-h-48 overflow-auto whitespace-pre-wrap break-words text-caption">
            {message.content}
          </pre>
        </details>
      ))}
      <RunMemoryContext taskId={pending.data?.task_id ?? conversation.taskId} active={active && !!pending.data?.task_id} wsId={op.workspaceId} userId={userId} />
      <div className="flex min-h-0 flex-1 flex-col">
        {messages.isPending ? (
          <ChatMessageSkeleton />
        ) : (
          <ChatMessageList
            messages={visible}
            pendingTask={pending.data}
            availability={undefined}
            firstItemIndex={Math.max(
              0,
              100_000 -
                (messages.data?.pages
                  .slice(1)
                  .reduce(
                    (sum, page) =>
                      sum +
                      page.messages.filter(
                        (message) =>
                          !isBootstrapMessage(message, op.id, conversation),
                      ).length,
                    0,
                  ) ?? 0),
            )}
            hasOlderMessages={messages.hasNextPage}
            isFetchingOlderMessages={messages.isFetchingNextPage}
            onLoadOlderMessages={() => void messages.fetchNextPage()}
            quickActionsDisabled
          />
        )}
      </div>
      {!!retainedTraces.length && (
        <div className="max-h-64 shrink-0 overflow-y-auto">
          {retainedTraces.map((taskId) => (
            <RetainedExecutionTrace key={taskId} taskId={taskId} />
          ))}
        </div>
      )}
      {(messages.error || pending.error) && (
        <p role="alert" className="px-4 py-2 text-caption text-destructive">
          {t(($) => $.plaza.workbench.load_failed)}
        </p>
      )}
      <form
        className="shrink-0 space-y-2 border-t p-3"
        onSubmit={(event) => {
          event.preventDefault();
          if (canSend && draft?.content.trim() && !send.isPending)
            send.mutate({
              content: draft.content.trim(),
              requestKey: draft.requestKey,
            });
        }}
      >
        <Textarea
          aria-label={t(($) => $.plaza.workbench.input)}
          placeholder={t(($) => $.plaza.workbench.placeholder)}
          value={draft?.content ?? ""}
          maxLength={16_000}
          onChange={(event) => write(key, event.target.value)}
          readOnly={!canSend}
          aria-disabled={!canSend}
          className="min-h-20 max-h-40"
        />
        {!canSend && (
          <p className="text-caption text-muted-foreground">
            {conversation.blockedReason === "runtime_unavailable"
              ? t(($) => $.plaza.workbench.runtime_unavailable)
              : t(($) => $.plaza.workbench.readonly)}
            {conversation.blockedReason
              ? ` (${conversation.blockedReason})`
              : ""}
          </p>
        )}
        {canSend && (
          <p className="text-caption text-muted-foreground">
            {conversation.responseOnly
              ? t(($) => $.plaza.workbench.response_only)
              : t(($) => $.plaza.workbench.queue_hint)}
          </p>
        )}
        {send.error && (
          <p role="alert" className="text-caption text-destructive">
            {t(($) => $.plaza.workbench.send_failed)}{" "}
            {send.error instanceof Error ? send.error.message : ""}
          </p>
        )}
        {!!pending.data?.queued_tasks?.length && (
          <p role="status" className="text-caption text-muted-foreground">
            {t(($) => $.plaza.workbench.queued_count, {
              count: pending.data.queued_tasks.length,
            })}
          </p>
        )}
        <div className="flex justify-end">
          <Button
            type="submit"
            disabled={!canSend || !draft?.content.trim() || send.isPending}
          >
            {send.isPending ? (
              <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
            ) : (
              <Send className="size-4" />
            )}
            {t(($) => $.plaza.workbench.send)}
          </Button>
        </div>
      </form>
    </div>
  );
}

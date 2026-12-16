"use client";

import { useEffect, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { Brain, ChevronRight } from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentMemoryApi, agentMemoryKeys } from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

export function AgentRunMemoryContext({
  taskId,
  active = false,
}: {
  taskId: string;
  active?: boolean;
}) {
  const wsId = useWorkspaceId();
  const userId = useAuthStore((state) => state.user?.id ?? "");
  return userId ? (
    <RunMemoryContext
      taskId={taskId}
      active={active}
      wsId={wsId}
      userId={userId}
    />
  ) : null;
}

export function RunMemoryContext({
  taskId,
  active = false,
  wsId,
  userId,
}: {
  taskId: string;
  active?: boolean;
  wsId: string;
  userId: string;
}) {
  const { t } = useT("agents");
  const result = useQuery({
    queryKey: [...agentMemoryKeys.all(userId, wsId), "run", taskId],
    queryFn: async () => {
      try {
        return await agentMemoryApi.run(wsId, taskId);
      } catch (error) {
        if (
          error instanceof Error &&
          "status" in error &&
          [403, 404].includes(Number(error.status))
        )
          return null;
        throw error;
      }
    },
    enabled: !!userId && !!wsId && !!taskId,
    retry: false,
    staleTime: 15_000,
    refetchOnMount: "always",
    refetchInterval: (query) =>
      active &&
      (query.state.data?.status === "pending" ||
        query.state.data?.status === "prepared")
        ? 5_000
        : false,
  });
  const previousRun = useRef({ userId, wsId, taskId, active });
  const { refetch } = result;
  useEffect(() => {
    const previous = previousRun.current;
    previousRun.current = { userId, wsId, taskId, active };
    if (
      previous.active &&
      !active &&
      userId &&
      wsId &&
      taskId &&
      previous.userId === userId &&
      previous.wsId === wsId &&
      previous.taskId === taskId
    ) {
      // Completion can arrive before the next polling interval.
      void refetch();
    }
  }, [active, userId, wsId, taskId, refetch]);
  if (!result.data && !result.error) return null;
  const memory = result.data;
  return (
    <details className="group/memory shrink-0 border-b border-border px-4 py-2">
      <summary className="flex cursor-pointer list-none items-center gap-2 text-caption text-muted-foreground">
        <ChevronRight className="size-3.5 transition-transform group-open/memory:rotate-90" />
        <Brain className="size-3.5" />
        <span>{t(($) => $.plaza.memory_manager.run_title)}</span>
        {memory && (
          <span className="ml-auto tabular-nums">
            {memory.entries.length} ·{" "}
            {memory.status === "delivered"
              ? t(($) => $.plaza.memory_manager.delivered)
              : memory.status === "prepared"
                ? t(($) => $.plaza.memory_manager.prepared)
                : memory.status === "pending"
                  ? t(($) => $.plaza.memory_manager.awaiting_preparation)
                  : memory.status === "unsupported"
                    ? t(($) => $.plaza.memory_manager.not_delivered)
                    : t(($) => $.plaza.memory_manager.unknown)}
          </span>
        )}
      </summary>
      {result.error ? (
        <div className="mt-2 flex items-center gap-2 text-caption">
          <span role="alert">
            {t(($) => $.plaza.memory_manager.load_failed)}
          </span>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => void result.refetch()}
          >
            {t(($) => $.plaza.memory_manager.retry)}
          </Button>
        </div>
      ) : (
        memory &&
        memory.status !== "pending" && (
          <div className="mt-3 max-h-52 space-y-3 overflow-auto">
            <p className="text-caption text-muted-foreground">
              {memory.status === "unsupported"
                ? t(($) => $.plaza.memory_manager.runtime_unsupported)
                : t(($) => $.plaza.memory_manager.delivery_hint)}
            </p>
            <ul className="space-y-2">
              {memory.entries.map((entry) => (
                <li
                  key={entry.id}
                  className="flex items-start justify-between gap-3 text-caption"
                >
                  <span className="min-w-0 break-words">{entry.title}</span>
                  <span className="shrink-0 text-muted-foreground">
                    {entry.selected
                      ? t(($) => $.plaza.memory_manager.context_selected)
                      : t(($) => $.plaza.memory_manager.on_demand)}
                  </span>
                </li>
              ))}
            </ul>
            {memory.deliveredAt && (
              <time
                className="block text-caption text-muted-foreground"
                dateTime={memory.deliveredAt}
              >
                {Number.isNaN(Date.parse(memory.deliveredAt))
                  ? "—"
                  : new Date(memory.deliveredAt).toLocaleString()}
              </time>
            )}
          </div>
        )
      )}
    </details>
  );
}

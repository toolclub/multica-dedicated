"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, History, Loader2 } from "@multica/ui/icons";
import {
  agentMemoryApi,
  agentMemoryKeys,
  type MemoryEvent,
  type MemoryScope,
} from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

export function MemoryChanges({
  userId,
  wsId,
  scope,
}: {
  userId: string;
  wsId: string;
  scope: MemoryScope;
}) {
  const { t } = useT("agents");
  const [open, setOpen] = useState(false);
  const history = useQuery({
    queryKey: [...agentMemoryKeys.scope(userId, wsId, scope), "events"],
    queryFn: () => agentMemoryApi.events(wsId, scope),
    enabled: open,
    staleTime: 15_000,
  });
  const changes = (history.data?.items ?? [])
    .toSorted(
      (a, b) =>
        (Date.parse(b.createdAt) || 0) - (Date.parse(a.createdAt) || 0) ||
        b.id.localeCompare(a.id),
    )
    .slice(0, 20);
  const actionLabel = (action: MemoryEvent["action"]) =>
    action === "created"
      ? t(($) => $.plaza.memory_manager.change_created)
      : action === "updated"
        ? t(($) => $.plaza.memory_manager.change_updated)
        : action === "deleted"
          ? t(($) => $.plaza.memory_manager.change_deleted)
          : t(($) => $.plaza.memory_manager.changes);
  return (
    <details
      className="group/changes rounded-lg border border-border"
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary className="flex cursor-pointer list-none items-center gap-2 px-4 py-3 text-body font-medium">
        <ChevronRight className="size-4 transition-transform group-open/changes:rotate-90" />
        <History className="size-4 text-muted-foreground" />
        {t(($) => $.plaza.memory_manager.changes)}
        <span className="ml-auto text-caption font-normal text-muted-foreground">
          {t(($) => $.plaza.memory_manager.changes_period)}
        </span>
      </summary>
      {open && (
        <div className="max-h-72 overflow-y-auto border-t border-border px-4 py-2">
          {history.isPending ? (
            <div role="status" className="py-4">
              <Loader2 className="size-4 animate-spin motion-reduce:animate-none text-muted-foreground" />
            </div>
          ) : history.error ? (
            <div
              role="alert"
              className="flex items-center gap-2 py-3 text-caption"
            >
              <span>{t(($) => $.plaza.memory_manager.changes_failed)}</span>
              <Button
                variant="ghost"
                size="sm"
                onClick={() => void history.refetch()}
              >
                {t(($) => $.plaza.memory_manager.retry)}
              </Button>
            </div>
          ) : changes.length ? (
            <ul className="divide-y divide-border/60">
              {changes.map((event) => (
                <li
                  key={event.id}
                  className="flex flex-wrap items-start justify-between gap-x-4 gap-y-1 py-3 text-caption"
                >
                  <div className="min-w-0 flex-1">
                    <p className="break-words text-body">{event.title}</p>
                    <p className="mt-1 text-muted-foreground">
                      {actionLabel(event.action)} ·{" "}
                      {event.actorId}
                      {scope.agentId && (
                        <>
                          {" "}
                          ·{" "}
                          {t(($) => $.plaza.memory_manager.private)}
                        </>
                      )}
                    </p>
                  </div>
                  <time
                    className="text-muted-foreground"
                    dateTime={event.createdAt}
                  >
                    {Number.isNaN(Date.parse(event.createdAt))
                      ? "—"
                      : new Date(event.createdAt).toLocaleString()}
                  </time>
                </li>
              ))}
            </ul>
          ) : (
            <p className="py-4 text-caption text-muted-foreground">
              {t(($) => $.plaza.memory_manager.changes_empty)}
            </p>
          )}
        </div>
      )}
    </details>
  );
}

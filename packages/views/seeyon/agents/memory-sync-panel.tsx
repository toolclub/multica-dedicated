"use client";

import { useEffect, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  CheckCircle2,
  Clock3,
  Loader2,
  RefreshCw,
  CircleAlert,
} from "@multica/ui/icons";
import {
  memorySyncApi,
  memorySyncOptions,
  memorySyncSnapshotOptions,
} from "@multica/core/seeyon/agents";
import { agentMemoryKeys } from "@multica/core/seeyon/agents";
import { createSafeId } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { RichContent } from "../../rich-content";
import { MemoryDetails } from "./memory-details";
import { useT } from "../../i18n";

export function MemorySyncPanel({
  userId,
  wsId,
  agentId,
  mode = "summary",
  onNavigate,
}: {
  userId: string;
  wsId: string;
  agentId: string;
  mode?: "summary" | "details" | "files";
  onNavigate: (node: string, memoryId?: string) => void;
}) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const query = useQuery(memorySyncOptions(userId, wsId, agentId));
  const requestId = useRef("");
  const previousDesired = useRef("");
  useEffect(() => {
    const checksum = query.data?.desiredChecksum ?? "";
    if (
      previousDesired.current &&
      checksum &&
      previousDesired.current !== checksum
    ) {
      void client.invalidateQueries({
        queryKey: agentMemoryKeys.scope(userId, wsId, { agentId }),
      });
    }
    previousDesired.current = checksum;
  }, [query.data?.desiredChecksum, client, userId, wsId, agentId]);
  const sync = useMutation({
    mutationFn: async () => {
      if (!requestId.current) requestId.current = createSafeId();
      const result = await memorySyncApi.start(
        wsId,
        agentId,
        requestId.current,
        query.data?.bindingKey,
      );
      if (result.agent_id !== agentId || result.id !== requestId.current)
        throw new Error("memory_sync_identity_mismatch");
      requestId.current = "";
      return result;
    },
    onError: (error) => {
      // Only ambiguous delivery keeps the idempotency key. A definitive rejection
      // requires a fresh user-initiated request after status reconciliation.
      const status = "status" in error ? error.status : undefined;
      if (typeof status === "number" && status >= 400 && status < 500 && status !== 408 && status !== 429)
        requestId.current = "";
    },
    onSettled: () =>
      client.invalidateQueries({ queryKey: agentMemoryKeys.all(userId, wsId) }),
  });
  const data = query.data?.agentId === agentId ? query.data : undefined;
  const snapshotOptions = memorySyncSnapshotOptions(
    userId,
    wsId,
    agentId,
    data,
  );
  const snapshot = useQuery({
    ...snapshotOptions,
    enabled: mode === "files" && snapshotOptions.enabled,
  });
  const uncertain = !!query.error || (!!query.data && !data);
  const status = uncertain ? "unconfirmed" : (data?.status ?? "unconfirmed");
  const unavailableHint =
    data?.reason === "workspace_compose_upgrade_required"
      ? t(($) => $.plaza.lifecycle.compose_upgrade_hint)
      : data?.reason === "workspace_binding_missing"
        ? t(($) => $.plaza.workspace_files.installation_required)
        : data?.reason === "runtime_offline"
          ? t(($) => $.plaza.runtime_offline)
          : t(($) => $.plaza.lifecycle.unsupported_hint);
  const busy = sync.isPending || status === "syncing";
  const synced = status === "synced";
  const Icon = busy
    ? Loader2
    : synced
      ? CheckCircle2
      : status === "failed" || uncertain
        ? CircleAlert
        : Clock3;
  const label = busy
    ? t(($) => $.plaza.lifecycle.syncing)
    : synced
      ? t(($) => $.plaza.lifecycle.synced)
      : status === "unsupported"
        ? t(($) => $.plaza.lifecycle.unsupported)
        : status === "failed"
          ? t(($) => $.plaza.lifecycle.sync_failed)
          : status === "unconfirmed"
            ? t(($) => $.plaza.lifecycle.unconfirmed)
            : t(($) => $.plaza.lifecycle.saved_pending);
  const badge = (
    <span
      role="status"
      className={`inline-flex items-center gap-2 text-body font-medium ${status === "failed" ? "text-destructive" : "text-foreground"}`}
    >
      <Icon className={`size-4 ${busy ? "animate-spin motion-reduce:animate-none" : ""}`} />
      {query.isPending ? t(($) => $.plaza.loading) : label}
    </span>
  );
  const confirmed =
    data?.confirmedAt && !Number.isNaN(Date.parse(data.confirmedAt))
      ? new Date(data.confirmedAt).toLocaleString()
      : "—";
  if (mode === "summary")
    return (
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-muted/20 px-5 py-4">
        <div className="space-y-1">
          {badge}
          <p className="text-caption text-muted-foreground">
            {synced
              ? `${t(($) => $.plaza.lifecycle.last_confirmed)} ${confirmed}`
              : status === "unsupported" || data?.reason === "runtime_offline"
                ? unavailableHint
                : t(($) => $.plaza.lifecycle.next_run)}
          </p>
        </div>
        <Button variant="outline" size="sm" onClick={() => onNavigate("sync")}>
          {t(($) => $.plaza.lifecycle.view_sync)}
        </Button>
      </div>
    );
  if (mode === "files")
    return (
      <section className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-title-sm font-semibold">
            {t(($) => $.plaza.lifecycle.local_memory)}
          </h3>
          <span className="rounded-md bg-muted px-2 py-1 text-caption">
            {t(($) => $.plaza.lifecycle.platform_managed)}
          </span>
        </div>
        <p className="text-body text-muted-foreground">
          {t(($) => $.plaza.lifecycle.local_hint)}
        </p>
        <code className="block break-all rounded-lg bg-muted/30 p-3 text-caption">
          {`${data?.localRoot || "…"}/.agents/multica/memory/${agentId}/library/`}
        </code>
        {!synced && (
          <p
            role="status"
            className="rounded-lg border border-border p-3 text-caption"
          >
            {t(($) => $.plaza.lifecycle.local_stale)}
          </p>
        )}
        {(query.error || snapshot.error) && (
          <p role="alert" className="text-body text-destructive">
            {t(($) => $.plaza.lifecycle.load_sync_failed)}
            <Button variant="ghost" onClick={() => { void query.refetch(); if (snapshotOptions.enabled) void snapshot.refetch(); }}>{t(($) => $.plaza.retry)}</Button>
          </p>
        )}
        {snapshot.data?.entries.length ? (
          snapshot.data.entries.map((entry) => (
            <MemoryDetails
              key={entry.id}
              className="rounded-lg border border-border px-4"
              summary={
                <summary className="cursor-pointer py-3 text-body font-medium">
                  {entry.title}
                </summary>
              }
            >
              <div className="min-w-0 space-y-3 pb-4">
                <RichContent
                  content={entry.content}
                  density="document"
                  phase="settled"
                />
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() =>
                    onNavigate(
                      entry.scope === "listing" || entry.scope === "public"
                        ? "memory-public"
                        : "memory-private",
                      entry.id,
                    )
                  }
                >
                  {entry.scope === "listing" || entry.scope === "public"
                    ? t(($) => $.plaza.lifecycle.view_public)
                    : t(($) => $.plaza.lifecycle.edit_original)}
                </Button>
              </div>
            </MemoryDetails>
          ))
        ) : (
          <p className="py-8 text-body text-muted-foreground">
            {query.isPending || (data?.confirmedChecksum && snapshot.isPending)
              ? t(($) => $.plaza.loading)
              : snapshot.error ? null : data?.confirmedChecksum && snapshot.data
                ? t(($) => $.plaza.lifecycle.empty_copy)
                : t(($) => $.plaza.lifecycle.no_receipt)}
          </p>
        )}
        <Button variant="outline" onClick={() => onNavigate("sync")}>
          {t(($) => $.plaza.lifecycle.view_sync)}
        </Button>
      </section>
    );
  return (
    <section className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h3 className="text-title-sm font-semibold">
          {t(($) => $.plaza.lifecycle.sync_title)}
        </h3>
        {badge}
      </div>
      <p className="break-all font-mono text-caption text-muted-foreground">
        {data?.localRoot}
      </p>
      {data?.localRoot && !data.confirmedChecksum && (
        <p className="text-body text-muted-foreground">
          {t(($) => $.plaza.lifecycle.initial_memory_hint)}
        </p>
      )}
      <ol className="space-y-5 rounded-xl border border-border p-5">
        {[
          t(($) => $.plaza.lifecycle.step_saved),
          t(($) => $.plaza.lifecycle.step_write),
          t(($) => $.plaza.lifecycle.step_receipt),
        ].map((step, index) => (
          <li key={step} className="flex items-start gap-3">
            <span
              className={`flex size-7 shrink-0 items-center justify-center rounded-full text-caption ${index === 0 || synced ? "bg-brand/10 text-brand" : "bg-muted text-muted-foreground"}`}
            >
              {index === 0 || synced ? "✓" : index + 1}
            </span>
            <span className="pt-1 text-body">{step}</span>
          </li>
        ))}
      </ol>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-5 gap-y-3 text-caption">
        <dt className="text-muted-foreground">
          {t(($) => $.plaza.lifecycle.last_confirmed)}
        </dt>
        <dd>{confirmed}</dd>
      </dl>
      {(query.error ||
        sync.error ||
        status === "failed" ||
        status === "unconfirmed" ||
        status === "unsupported" ||
        data?.reason === "runtime_offline") && (
        <div
          role="alert"
          className="space-y-2 rounded-lg border border-border p-4 text-body"
        >
          <p>
            {status === "unsupported" || data?.reason === "runtime_offline"
              ? unavailableHint
              : t(($) => $.plaza.lifecycle.sync_error_hint)}
          </p>
          {(data?.errorCode || data?.reason) && (
            <code className="block break-all text-caption text-muted-foreground">
              {data.errorCode || data.reason}
            </code>
          )}
        </div>
      )}
      <p className="rounded-lg bg-muted/30 p-4 text-body text-muted-foreground">
        {t(($) => $.plaza.lifecycle.delivery_boundary)}
      </p>
      <div className="flex flex-wrap justify-end gap-2">
        <Button
          variant="ghost"
          onClick={() => void query.refetch()}
          disabled={query.isFetching}
        >
          <RefreshCw className="size-4" />
          {t(($) => $.plaza.refresh)}
        </Button>
        <Button variant="outline" onClick={() => onNavigate("local-memory")}>
          {t(($) => $.plaza.lifecycle.local_memory)}
        </Button>
        <Button
          disabled={
            busy ||
            !data?.supported ||
            data.reason === "runtime_offline" ||
            uncertain ||
            query.isPending
          }
          aria-busy={busy}
          onClick={() => sync.mutate()}
        >
          {busy && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />}
          {sync.error || status === "failed"
            ? t(($) => $.plaza.lifecycle.retry_sync)
            : t(($) => $.plaza.lifecycle.sync_now)}
        </Button>
      </div>
    </section>
  );
}

"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { CheckCircle2, ChevronRight, Clock3, FileText, Loader2, Pencil, TriangleAlert, Upload } from "@multica/ui/icons";
import { agentMemoryApi, agentMemoryKeys, memoryUploadValidation, uploadGroupStatus, type AgentMemory, type MemoryUploadJob } from "@multica/core/seeyon/agents";
import { createSafeId } from "@multica/core/utils";
import { ApiError } from "@multica/core/api/client";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

type LocalFile = {
  id: string;
  file: File;
  error?: string;
  retryable?: boolean;
};
type UploadBatch = { controller: AbortController; queue: LocalFile[]; workers: number };
type Props = {
  userId: string;
  wsId: string;
  agentId: string;
  memories: AgentMemory[];
  onEdit: (entry: AgentMemory) => void;
};

function errorCode(error: unknown) {
  if (error instanceof ApiError && error.body && typeof error.body === "object") {
    if ("code" in error.body && typeof error.body.code === "string") return error.body.code;
    if ("error" in error.body && typeof error.body.error === "string") return error.body.error;
  }
  return "upload_error";
}

export function MemoryUploads({ userId, wsId, agentId, memories, onEdit }: Props) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const key = useMemo(() => ["seeyon-memory-uploads", wsId, userId, agentId], [wsId, userId, agentId]);
  const jobs = useQuery({
    queryKey: key,
    queryFn: async () => {
      const result = await agentMemoryApi.uploads(wsId, agentId);
      return result.items.filter((job) => job.agentId === agentId && job.ownerId === userId && job.workspaceId === wsId);
    },
    refetchInterval: (q) => q.state.data?.some((j) => j.status === "queued" || j.status === "running") ? 5000 : false,
    refetchIntervalInBackground: false, retry: false,
  });
  const [local, setLocal] = useState<LocalFile[]>([]);
  const [uploading, setUploading] = useState(false);
  const [updating, setUpdating] = useState<string[]>([]);
  const [actionError, setActionError] = useState<{ id: string; code: string }>();
  const [reusedRequests, setReusedRequests] = useState<string[]>([]);
  const [showAll, setShowAll] = useState(false);
  const pendingBatch = useRef<UploadBatch | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  useEffect(() => () => pendingBatch.current?.controller.abort(), []);
  const rows = jobs.data ?? [];
  const signature = rows
    .filter((job) => job.status === "completed" || job.resultIds.length > 0)
    .map((job) => `${job.id}:${job.status}:${[...job.resultIds].sort().join("+")}`)
    .sort()
    .join(",");
  useEffect(() => {
    if (signature) void client.invalidateQueries({ queryKey: agentMemoryKeys.scope(userId, wsId, { agentId }), exact: true });
  }, [signature, client, userId, wsId, agentId]);

  const entries = new Map(memories.filter((entry) => entry.scope === "agent" && entry.agentId === agentId).map((entry) => [entry.id, entry]));
  const groups = new Map<string, MemoryUploadJob[]>();
  for (const job of rows) {
    const group = groups.get(job.requestId);
    if (group) group.push(job);
    else groups.set(job.requestId, [job]);
  }
  const statusLabel = (status: string) => {
    switch (status) {
      case "queued": return t(($) => $.plaza.uploads.queued);
      case "running": return t(($) => $.plaza.uploads.running);
      case "completed": return t(($) => $.plaza.uploads.completed);
      case "failed": return t(($) => $.plaza.uploads.failed);
      case "superseded": return t(($) => $.plaza.uploads.superseded);
      default: return t(($) => $.plaza.uploads.unknown);
    }
  };
  const explain = (code: string) => {
    switch (code) {
      case "unsupported": case "memory_upload_unsupported": return t(($) => $.plaza.uploads.unsupported);
      case "too_large": case "memory_upload_too_large": return t(($) => $.plaza.uploads.too_large);
      case "memory_upload_too_many_files": return t(($) => $.plaza.uploads.too_many_files);
      case "memory_upload_entry_too_large": return t(($) => $.plaza.uploads.entry_too_large);
      case "memory_upload_uncompressed_too_large": return t(($) => $.plaza.uploads.uncompressed_too_large);
      case "empty": case "memory_upload_invalid": return t(($) => $.plaza.uploads.invalid);
      case "private_content_detected": return t(($) => $.plaza.memory_manager.private_content);
      case "manual_start": return t(($) => $.plaza.uploads.ready);
      case "runtime_offline": return t(($) => $.plaza.uploads.offline);
      case "runtime_idle": return t(($) => $.plaza.uploads.idle);
      case "runtime_required": case "memory_upload_runtime_required": case "runtime_changed": return t(($) => $.plaza.uploads.runtime);
      case "memory_upload_queue_full": case "memory_upload_busy": return t(($) => $.plaza.uploads.busy);
      case "incomplete_coverage": return t(($) => $.plaza.uploads.incomplete_coverage);
      case "partial_review": return t(($) => $.plaza.uploads.partial_review);
      case "unresolved_update": return t(($) => $.plaza.uploads.unresolved_update);
      case "no_experience": case "invalid_experience": return t(($) => $.plaza.uploads.no_experience);
      case "memory_active_limit_exceeded": return t(($) => $.plaza.memory_manager.active_limit);
      case "memory_library_limit_exceeded": return t(($) => $.plaza.memory_manager.library_limit);
      case "memory_limit_exceeded": return t(($) => $.plaza.memory_manager.limit);
      case "memory_storage_budget_exceeded": return t(($) => $.plaza.memory_manager.storage_budget);
      case "memory_upload_request_conflict": return t(($) => $.plaza.memory_import.request_conflict);
      case "memory_upload_removed": return t(($) => $.plaza.uploads.discarded);
      case "memory_upload_not_discardable": return t(($) => $.plaza.uploads.cannot_discard);
      case "model_failed": case "lease_expired": return t(($) => $.plaza.uploads.model_error);
      default: return t(($) => $.plaza.uploads.upload_error);
    }
  };
  const upload = (files: LocalFile[]) => {
    if (!files.length) return;
    if (!pendingBatch.current) setReusedRequests([]);
    const batch: UploadBatch = pendingBatch.current ?? { controller: new AbortController(), queue: [], workers: 0 };
    const { controller, queue } = batch;
    setLocal((old) => [...old.filter((row) => !files.some((file) => file.id === row.id)), ...files]);
    queue.push(...files.filter((row) => !row.error));
    if (!queue.length) return;
    pendingBatch.current = batch;
    setUploading(true);
    const worker = async () => {
      batch.workers++;
      try {
        while (!controller.signal.aborted) {
          const row = queue.shift();
          if (!row) return;
          try {
            let response;
            try {
              response = await agentMemoryApi.upload(wsId, agentId, row.file, row.id, controller.signal);
            } catch (error) {
              if (controller.signal.aborted || (error instanceof ApiError && error.status < 500 && error.status !== 408)) throw error;
              // A lost receipt may belong to an earlier canonical batch. Resolve
              // this submission ID before showing a retry or sending more data.
              response = await agentMemoryApi.uploads(wsId, agentId, row.id).catch(() => ({ items: [] }));
              if (!response.items.length) throw error;
            }
            if (controller.signal.aborted) return;
            const accepted = response.items.filter((job) => job.agentId === agentId && job.ownerId === userId && job.workspaceId === wsId);
            const canonicalRequest = accepted[0]?.requestId;
            if (!canonicalRequest || accepted.some((job) => job.requestId !== canonicalRequest)) {
              throw new Error("upload_receipt_invalid");
            }
            await client.cancelQueries({ queryKey: key, exact: true });
            if (controller.signal.aborted) return;
            if (canonicalRequest !== row.id) {
              setReusedRequests((old) => old.includes(canonicalRequest) ? old : [...old, canonicalRequest]);
            }
            client.setQueryData<MemoryUploadJob[]>(key, (old = []) => [
              ...accepted, ...old.filter((job) => job.requestId !== canonicalRequest),
            ]);
            setLocal((old) => old.filter((item) => item.id !== row.id));
          } catch (error) {
            const retryable = !(error instanceof ApiError) || error.status >= 500 || error.status === 408 || error.status === 429;
            if (!controller.signal.aborted) setLocal((old) => old.map((item) => item.id === row.id
              ? { ...item, error: errorCode(error), retryable } : item));
          }
        }
      } finally {
        batch.workers--;
        if (!batch.workers && pendingBatch.current === batch) {
          pendingBatch.current = null;
          if (!controller.signal.aborted) {
            setUploading(false);
            void jobs.refetch();
          }
        }
      }
    };
    while (!controller.signal.aborted && batch.workers < 3 && queue.length) void worker();
  };
  const selectFiles = (files: File[]) => void upload(files.map((file) => ({
    id: createSafeId(), file, error: memoryUploadValidation(file) ?? undefined,
  })));
  const updateJob = async (job: MemoryUploadJob, action: "retry" | "discard") => {
    setUpdating((old) => [...old, job.id]);
    setActionError(undefined);
    try {
      if (action === "discard") await agentMemoryApi.discardUpload(wsId, agentId, job.id);
      else await agentMemoryApi.retryUpload(wsId, agentId, job.id, job.updatedAt);
    } catch (error) {
      setActionError({ id: job.id, code: errorCode(error) });
    } finally {
      await jobs.refetch();
      setUpdating((old) => old.filter((id) => id !== job.id));
    }
  };
  return <section className="overflow-hidden rounded-xl border border-border" aria-label={t(($) => $.plaza.uploads.heading)}
    onDragOver={(event) => event.preventDefault()}
    onDrop={(event) => { event.preventDefault(); selectFiles(Array.from(event.dataTransfer.files)); }}>
    <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
      <div className="min-w-0 flex-1">
        <h4 className="text-body font-medium">{t(($) => $.plaza.uploads.heading)}</h4>
        <p className="mt-1 text-caption text-muted-foreground">{t(($) => $.plaza.uploads.hint)}</p>
      </div>
      <input ref={picker} className="hidden" type="file" multiple accept=".zip,.md,.markdown,.txt"
        aria-label={t(($) => $.plaza.uploads.choose)} onChange={(event) => {
          const files = Array.from(event.target.files ?? []);
          event.target.value = "";
          selectFiles(files);
        }} />
      <Button variant="outline" size="sm" disabled={uploading} onClick={() => picker.current?.click()}>
        {uploading ? <Loader2 className="size-4 animate-spin motion-reduce:animate-none" /> : <Upload className="size-4" />}
        {uploading ? t(($) => $.plaza.uploads.uploading) : t(($) => $.plaza.uploads.choose)}
      </Button>
    </div>
    {local.filter((row) => !groups.has(row.id)).map((row) => <div key={row.id} className="flex flex-wrap items-center gap-2 border-t border-border px-4 py-2 text-caption" role="status">
      <span className="break-all">{row.file.name}</span>
      <span className={row.error ? "text-destructive" : "text-muted-foreground"}>{row.error ? explain(row.error) : t(($) => $.plaza.uploads.uploading)}</span>
      {row.error && <div className="ml-auto flex gap-2">
        {row.retryable && <Button variant="ghost" size="sm" disabled={uploading} onClick={() => void upload([{ ...row, error: undefined }])}>{t(($) => $.plaza.retry)}</Button>}
        <Button variant="ghost" size="sm" onClick={() => setLocal((old) => old.filter((item) => item.id !== row.id))}>{t(($) => $.plaza.memory_import.remove_from_batch)}</Button>
      </div>}
    </div>)}
    {jobs.isError && <p className="border-t border-border px-4 py-2 text-caption" role="alert">
      {t(($) => $.plaza.uploads.list_error)} <Button size="sm" variant="ghost" onClick={() => void jobs.refetch()}>{t(($) => $.plaza.retry)}</Button>
    </p>}
    {Array.from(groups.values()).slice(0, showAll ? undefined : 5).map((group) => {
      const first = group[0]!;
      const status = group.every((job) => job.errorCode === "source_superseded") ? "superseded" : uploadGroupStatus(group);
      const done = group.filter((job) => job.status === "completed").length;
      const failures = group.filter((job) => job.status === "failed" && job.errorCode !== "source_superseded").length;
      const Icon = status === "failed" ? TriangleAlert : status === "running" ? Loader2 : status === "completed" ? CheckCircle2 : Clock3;
      return <details key={first.requestId} className="group/upload border-t border-border">
        <summary className="flex cursor-pointer items-center gap-2 px-4 py-3 text-caption">
          <ChevronRight className="size-3.5 shrink-0 transition-transform group-open/upload:rotate-90" />
          <span className="min-w-0 flex-1 truncate font-medium" title={first.filename}>{first.filename}</span>
          {reusedRequests.includes(first.requestId) && <span className="text-muted-foreground">{t(($) => $.plaza.uploads.reused)}</span>}
          {failures > 0 && status !== "failed" && <span className="text-destructive">{statusLabel("failed")} · {failures}</span>}
          {group.length > 1 && <span className="tabular-nums text-muted-foreground">{done}/{group.length}</span>}
          <span className={`inline-flex shrink-0 items-center gap-1.5 ${status === "failed" ? "text-destructive" : "text-muted-foreground"}`}>
            <Icon className={`size-3.5 ${status === "running" ? "animate-spin motion-reduce:animate-none" : ""}`} />{statusLabel(status)}
          </span>
        </summary>
        <ul className="space-y-3 px-4 pb-3 pl-9 text-caption">{group.map((job) => <li key={job.id}>
          <div className="flex flex-wrap items-center gap-2">
            <span className="break-all">{job.path || job.filename}</span>
            {group.length > 1 && <span className="text-muted-foreground">{statusLabel(job.status)}</span>}
            {job.errorCode !== "source_superseded" && (job.status === "failed" || job.status === "queued") && <Button size="sm" variant="outline" disabled={updating.includes(job.id)}
              onClick={() => void updateJob(job, "retry")}>{job.status === "failed" ? t(($) => $.plaza.uploads.retry) : t(($) => $.plaza.uploads.check_runtime)}</Button>}
            {(job.status === "failed" || job.status === "queued") && !job.resultIds.length && <Button size="sm" variant="ghost" disabled={updating.includes(job.id)}
              onClick={() => void updateJob(job, "discard")}>{t(($) => $.plaza.uploads.discard)}</Button>}
          </div>
          {job.status === "queued" && job.waitingReason && <p className="mt-1 text-muted-foreground">{explain(job.waitingReason)}</p>}
          {job.errorCode && job.errorCode !== "source_superseded" && <p className="mt-1 text-muted-foreground">{explain(job.errorCode)}</p>}
          {actionError?.id === job.id && <p role="alert" className="text-destructive">{explain(actionError.code)}</p>}
          {(job.coverage || job.status === "completed") && /\.zip$/i.test(job.filename) && (
            job.coverage ? (
              <dl className="mt-1 flex flex-wrap gap-x-3 gap-y-1 text-muted-foreground">
                <div className="inline-flex gap-1"><dt>{t(($) => $.plaza.uploads.reviewed_files)}</dt><dd>{job.coverage.reviewed}/{job.coverage.total}</dd></div>
                <div className="inline-flex gap-1"><dt>{t(($) => $.plaza.uploads.skipped_files)}</dt><dd>{job.coverage.skipped}</dd></div>
                <div className="inline-flex gap-1"><dt>{t(($) => $.plaza.uploads.files_with_results)}</dt><dd>{job.coverage.withResults}</dd></div>
              </dl>
            ) : <p className="mt-1 text-muted-foreground">{t(($) => $.plaza.uploads.legacy_coverage)}</p>
          )}
          {job.status === "completed" && job.deltaCounts && (
            <dl className="mt-1 flex flex-wrap gap-x-3 gap-y-1 text-muted-foreground">
              {(["inserted", "updated", "unchanged", "protected"] as const).map((key) => (
                <div key={key} className="inline-flex gap-1">
                  <dt>{t(($) => $.plaza.uploads.delta[key])}</dt>
                  <dd className="tabular-nums">{job.deltaCounts?.[key]}</dd>
                </div>
              ))}
              {!!job.deltaCounts.reviewRequired && (
                <div className="inline-flex gap-1"><dt>{t(($) => $.plaza.uploads.source_changed_review)}</dt><dd>{job.deltaCounts.reviewRequired}</dd></div>
              )}
              {!!job.deltaCounts.pendingActivation && (
                <div className="inline-flex gap-1"><dt>{t(($) => $.plaza.uploads.pending_new)}</dt><dd>{job.deltaCounts.pendingActivation}</dd></div>
              )}
            </dl>
          )}
          {job.resultIds.length > 0 && <ul className="mt-1">{job.resultIds.map((id) => {
            const entry = entries.get(id);
            return entry ? <li key={id}>
              <button type="button" className="flex w-full items-center gap-2 rounded-sm py-1 text-left enabled:hover:bg-muted/50"
                disabled={!entry.canEdit} onClick={() => onEdit(entry)}>
                <FileText className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
                <span className="min-w-0 flex-1 break-words">
                  <span className="block">{entry.title}</span>
                </span>
                {entry.status === "pending" && <span className="text-muted-foreground">{t(($) => $.plaza.uploads.pending_entry)}</span>}
                {entry.canEdit && <span className="inline-flex shrink-0 items-center gap-1 text-muted-foreground">
                  <Pencil className="size-3" aria-hidden />{t(($) => $.plaza.memory_manager.edit)}
                </span>}
              </button></li> : null;
          })}</ul>}
        </li>)}</ul>
      </details>;
    })}
    {groups.size > 5 && <Button size="sm" variant="ghost" className="m-2" onClick={() => setShowAll(!showAll)}>
      {showAll ? t(($) => $.plaza.uploads.less) : t(($) => $.plaza.uploads.more)}
    </Button>}
  </section>;
}

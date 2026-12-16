"use client";

import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { FileText, Loader2, Pencil, RefreshCw } from "@multica/ui/icons";
import { createSafeId } from "@multica/core/utils";
import { ApiError } from "@multica/core/api";
import {
  workspaceFileApi,
  workspaceFileKeys,
  workspaceFileOptions,
  workspaceFilePending,
  type WorkspaceFileOptions,
  type WorkspaceFileRequest,
  type WorkspaceFileResult,
} from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";

type Props = {
  userId: string;
  wsId: string;
  agentId: string;
  path?: string;
  onDirtyChange?: (dirty: boolean) => void;
  onBusyChange?: (busy: boolean) => void;
};
function rejected(error: unknown) {
  return (
    error instanceof ApiError &&
    [400, 401, 403, 404, 409, 413, 422].includes(error.status)
  );
}

function withdrawnSnapshotMessage(code: string) {
  switch (code) {
    case "workspace_file_missing": return "missing";
    case "workspace_file_sensitive": return "sensitive";
    case "workspace_file_root_invalid": return "invalid_root";
    case "workspace_file_root_changed":
    case "workspace_file_root_unavailable": return "unverified_root";
    case "workspace_file_invalid_text":
    case "workspace_file_not_regular":
    case "workspace_file_too_large": return "invalid_file";
    default: return undefined;
  }
}

export function WorkspaceFileEditor(props: Props) {
  return (
    <FileEditor
      key={`${props.userId}:${props.wsId}:${props.agentId}:${props.path ?? "AGENTS.md"}`}
      {...props}
    />
  );
}

function FileEditor({
  userId,
  wsId,
  agentId,
  path = "AGENTS.md",
  onDirtyChange,
  onBusyChange,
}: Props) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const options = useQuery(workspaceFileOptions(userId, wsId, agentId));
  const [operationId, setOperationId] = useState("");
  const [file, setFile] = useState<WorkspaceFileResult | null>(null);
  const [readBinding, setReadBinding] = useState("");
  const [draft, setDraft] = useState<string | null>(null);
  const [compare, setCompare] = useState(false);
  const [discard, setDiscard] = useState(false);
  const [conflict, setConflict] = useState(false);
  const [unconfirmed, setUnconfirmed] = useState(false);
  const [message, setMessage] = useState("");
  const [pendingRequest, setPendingRequest] =
    useState<WorkspaceFileRequest | null>(null);
  const handled = useRef("");
  const mounted = useRef(true);
  const submittedBinding = useRef("");
  const preserveDraft = useRef(false);
  const dirtyCallback = useRef(onDirtyChange);
  dirtyCallback.current = onDirtyChange;
  const busyCallback = useRef(onBusyChange);
  busyCallback.current = onBusyChange;
  const operation = useQuery({
    queryKey: workspaceFileKeys.operation(userId, wsId, agentId, operationId),
    queryFn: () => workspaceFileApi.operation(wsId, operationId),
    enabled: Boolean(operationId && userId && wsId),
    retry: false,
    gcTime: 0,
    refetchInterval: (query) =>
      !query.state.error &&
      (!query.state.data || workspaceFilePending(query.state.data.status))
        ? 1500
        : false,
  });
  const start = useMutation({
    mutationFn: (input: WorkspaceFileRequest) =>
      workspaceFileApi.start(wsId, input),
    retry: false,
    onSuccess: (op) => {
      if (!mounted.current) return;
      setOperationId(op.id);
      setPendingRequest(null);
    },
    onError: (error) => {
      if (mounted.current && rejected(error)) setPendingRequest(null);
    },
  });
  const operationDenied = operation.isError && rejected(operation.error);
  const busy =
    start.isPending ||
    Boolean(
      operationId &&
        !operationDenied &&
        (!operation.data || workspaceFilePending(operation.data.status)),
    );
  const uncertain = Boolean(pendingRequest && start.isError);
  const dirty =
    (draft !== null && draft !== file?.content) ||
    busy ||
    uncertain ||
    unconfirmed;
  useEffect(() => {
    busyCallback.current?.(busy || uncertain);
  }, [busy, uncertain]);
  useEffect(() => {
    dirtyCallback.current?.(dirty);
    const beforeUnload = (event: BeforeUnloadEvent) => {
      if (dirty) {
        event.preventDefault();
        event.returnValue = "";
      }
    };
    window.addEventListener("beforeunload", beforeUnload);
    return () => window.removeEventListener("beforeunload", beforeUnload);
  }, [dirty]);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      dirtyCallback.current?.(false);
      busyCallback.current?.(false);
    };
  }, []);
  const binding = options.data?.bindingKey || `${options.data?.runtimeId ?? ""}:${options.data?.localRoot ?? ""}`;
  const supported =
    !options.isError &&
    !operationDenied &&
    options.data?.supported === true &&
    options.data.paths.some((item) => item.path === path);

  useEffect(() => {
    const op = operation.data;
    if (!op || workspaceFilePending(op.status)) return;
    const key = `${op.id}:${op.status}`;
    if (handled.current === key) return;
    handled.current = key;
    const matches =
      op.agentId === agentId &&
      op.path === path &&
      op.runtimeId === options.data?.runtimeId &&
      binding === submittedBinding.current;
    if (!matches) {
      setMessage(t(($) => $.plaza.workspace_files.identity_error));
      return;
    }
    const withdrawn = withdrawnSnapshotMessage(op.errorCode);
    if (op.status === "completed" && op.result && op.result.path === path) {
      void client.invalidateQueries({queryKey: workspaceFileKeys.options(userId, wsId, agentId)});
      setFile(op.result);
      setReadBinding(binding);
      setConflict(false);
      setUnconfirmed(false);
      if (!preserveDraft.current) setDraft(null);
      else setCompare(true);
      setMessage(
        op.action === "write"
          ? t(($) => $.plaza.workspace_files.saved)
          : t(($) => $.plaza.workspace_files.loaded),
      );
      preserveDraft.current = false;
    } else if (withdrawn || op.errorCode === "workspace_file_unreadable") {
      setFile(null);
      setConflict(draft !== null);
      setCompare(false);
      setUnconfirmed(false);
      preserveDraft.current = false;
      const key = workspaceFileKeys.options(userId, wsId, agentId);
      if (withdrawn) {
        client.setQueryData<WorkspaceFileOptions>(key, (prev) =>
          prev ? { ...prev, snapshot: null } : prev,
        );
      }
      void client.invalidateQueries({ queryKey: key });
      const detail = t(($) => $.plaza.binding[withdrawn ?? "unreadable"]);
      setMessage(
        withdrawn && options.data?.bindingSource === "manual"
          ? detail + " " + t(($) => $.plaza.binding.rules_withdrawn)
          : detail,
      );
    } else {
      const isConflict =
        op.errorCode.includes("conflict") ||
        op.errorCode.includes("checksum_mismatch");
      const unknownResult =
        op.status === "expired" ||
        op.errorCode.includes("unconfirmed") ||
        !["failed", "completed"].includes(op.status);
      setConflict(isConflict || op.action === "write");
      setUnconfirmed(unknownResult);
      setMessage(
        unknownResult
          ? t(($) => $.plaza.workspace_files.uncertain)
          : isConflict
            ? t(($) => $.plaza.workspace_files.conflict)
            : t(($) => $.plaza.workspace_files.failed),
      );
    }
  }, [operation.data, agentId, path, options.data?.runtimeId, options.data?.bindingSource, binding, client, draft, userId, wsId, t]);

  function submit(action: "read" | "write", keepDraft = false) {
    if (busy || uncertain || !supported) return;
    if (
      action === "write" &&
      (!file?.writable ||
        draft === null ||
        conflict ||
        unconfirmed ||
        readBinding !== binding)
    )
      return;
    submittedBinding.current = binding;
    preserveDraft.current = keepDraft;
    setMessage("");
    setDiscard(false);
    setOperationId("");
    const common = { agentId, path, requestId: createSafeId(), expectedBindingKey: options.data?.bindingKey };
    const request: WorkspaceFileRequest =
      action === "read"
        ? { ...common, action }
        : {
            ...common,
            action,
            expectedChecksum: file!.checksum,
            content: draft!,
          };
    setPendingRequest(request);
    start.mutate(request);
  }
  const unavailableHint = options.isError
    ? t(($) => $.plaza.workspace_files.access_failed)
    : options.data?.reason === "runtime_offline"
      ? t(($) => $.plaza.runtime_offline)
      : options.data?.reason === "runtime_upgrade_required"
        ? t(($) => $.plaza.workspace_files.runtime_upgrade)
        : options.data?.reason === "workspace_binding_missing"
          ? t(($) => $.plaza.workspace_files.installation_required)
          : t(($) => $.plaza.workspace_files.unsupported);
  const tooLarge =
    draft !== null && new TextEncoder().encode(draft).length > 64 * 1024;
  const snapshot = !options.isError && options.data?.snapshot?.path === path ? options.data.snapshot : null;
  return (
    <section
      className="min-w-0 space-y-4"
      aria-label={t(($) => $.plaza.workspace_files.title)}
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h3 className="flex items-center gap-2 text-title-sm font-semibold">
            <FileText className="size-4" />
            {path}
          </h3>
          {options.data?.localRoot && (
            <p className="mt-1 break-all font-mono text-caption text-muted-foreground">
              {options.data.localRoot}
            </p>
          )}
        </div>
        <span className="text-caption text-muted-foreground">
          {file
            ? t(($) => $.plaza.workspace_files.current_file)
            : t(($) => $.plaza.workspace_files.not_read)}
        </span>
      </div>
      {options.isPending ? (
        <Loader2
          className="size-4 animate-spin motion-reduce:animate-none"
          aria-label={t(($) => $.plaza.loading)}
        />
      ) : !supported && !operationDenied ? (
        <div
          role={options.isError ? "alert" : "status"}
          className="space-y-2 text-body text-muted-foreground"
        >
          <p>{unavailableHint}</p>
          <Button
            size="sm"
            variant="outline"
            onClick={() => void options.refetch()}
          >
            {t(($) => $.plaza.refresh)}
          </Button>
        </div>
      ) : null}
      {!file && snapshot && (
        <details className="rounded-lg border p-3 text-caption">
          <summary className="cursor-pointer">{t(($) => $.plaza.binding.snapshot)} · {new Date(snapshot.readAt).toLocaleString()}</summary>
          <pre className="mt-3 max-h-72 overflow-auto whitespace-pre-wrap break-words">{snapshot.content}</pre>
        </details>
      )}
      {options.data?.bindingSource === "manual" && (
        <p className="text-caption text-muted-foreground">{snapshot && !snapshot.hasRules ? t(($) => $.plaza.binding.no_rules) : t(($) => $.plaza.binding.rules_hint)}</p>
      )}
      {file && readBinding !== binding && (
        <p role="alert" className="text-body text-destructive">
          {t(($) => $.plaza.workspace_files.binding_changed)}
        </p>
      )}
      {file && draft === null && (
        <>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.plaza.workspace_files.read_at)} {file.readAt}
          </p>
          <pre className="max-h-[32rem] overflow-auto whitespace-pre-wrap break-words rounded-lg bg-muted/40 p-4 font-mono text-caption leading-relaxed">
            {file.content}
          </pre>
          {!file.writable && (
            <p className="text-caption text-muted-foreground">
              {file.readonlyReason === "workspace_file_metadata_unsupported"
                ? t(($) => $.plaza.workspace_files.metadata_unsupported)
                : t(($) => $.plaza.workspace_files.readonly)}
            </p>
          )}
        </>
      )}
      {draft !== null && (
        <>
          <label className="block space-y-2 text-body">
            <span>{t(($) => $.plaza.workspace_files.content)}</span>
            <Textarea
              value={draft}
              onChange={(event) => setDraft(event.target.value)}
              disabled={busy || uncertain}
              className="min-h-72 font-mono text-caption leading-relaxed"
            />
          </label>
          {tooLarge && (
            <p role="alert" className="text-body text-destructive">
              {t(($) => $.plaza.workspace_files.too_large)}
            </p>
          )}
          {compare && (
            <div className="grid min-w-0 gap-3 xl:grid-cols-2">
              {[
                {
                  label: t(($) => $.plaza.workspace_files.before),
                  content: file?.content ?? "",
                },
                {
                  label: t(($) => $.plaza.workspace_files.after),
                  content: draft,
                },
              ].map((side) => (
                <div className="min-w-0" key={side.label}>
                  <h4 className="mb-2 text-caption text-muted-foreground">
                    {side.label}
                  </h4>
                  <pre className="max-h-72 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-muted/40 p-3 font-mono text-caption">
                    {side.content}
                  </pre>
                </div>
              ))}
            </div>
          )}
        </>
      )}
      <p className="text-caption text-muted-foreground">
        {t(($) => $.plaza.workspace_files.impact)}
      </p>
      {message && (
        <div role="status" className="space-y-1 text-body">
          {operation.data?.errorCode && (
            <p className="font-medium">{t(($) => $.plaza.workspace_files.hint)}</p>
          )}
          <p>{message}</p>
        </div>
      )}
      {unconfirmed && !busy && (
        <Button
          size="sm"
          variant="outline"
          onClick={() => void operation.refetch()}
        >
          {t(($) => $.plaza.workspace_files.check_result)}
        </Button>
      )}
      {(start.isError || operation.isError) && (
        <div role="alert" className="space-y-2 text-body text-destructive">
          <p>
            {operationDenied
              ? t(($) => $.plaza.workspace_files.access_failed)
              : start.isError && rejected(start.error)
                ? t(($) => $.plaza.workspace_files.failed)
                : t(($) => $.plaza.workspace_files.uncertain)}
          </p>
          <Button
            size="sm"
            variant="outline"
            disabled={start.isPending}
            onClick={() => {
              if (pendingRequest) start.mutate(pendingRequest);
              else if (operationId) void operation.refetch();
              else {
                start.reset();
                void options.refetch();
              }
            }}
          >
            {t(($) => $.plaza.workspace_files.check_result)}
          </Button>
        </div>
      )}
      {busy && (
        <p role="status" className="flex items-center gap-2 text-body">
          <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
          {t(($) => $.plaza.workspace_files.waiting)}
        </p>
      )}
      {discard && (
        <div className="flex flex-wrap items-center gap-3 rounded-lg border p-3 text-body">
          <span>{t(($) => $.plaza.workspace_files.unsaved)}</span>
          <Button variant="outline" size="sm" onClick={() => setDiscard(false)}>
            {t(($) => $.plaza.workspace_files.keep_editing)}
          </Button>
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              setDraft(null);
              setDiscard(false);
              setConflict(false);
            }}
          >
            {t(($) => $.plaza.workspace_files.discard)}
          </Button>
        </div>
      )}
      <div className="flex flex-wrap gap-2">
        {draft === null ? (
          <>
            <Button
              variant={file ? "outline" : "default"}
              size="sm"
              disabled={!supported || busy || uncertain}
              onClick={() => submit("read")}
            >
              <RefreshCw className="size-3.5" />
              {file
                ? t(($) => $.plaza.workspace_files.reread)
                : t(($) => $.plaza.workspace_files.read)}
            </Button>
            {file?.writable && (
              <Button
                size="sm"
                variant="outline"
                disabled={!supported || busy || uncertain}
                onClick={() => {
                  setDraft(file.content);
                  setMessage("");
                  setCompare(false);
                }}
              >
                <Pencil className="size-3.5" />
                {t(($) => $.plaza.memory_manager.edit)}
              </Button>
            )}
          </>
        ) : (
          <>
            <Button
              variant="outline"
              size="sm"
              disabled={busy || uncertain}
              onClick={() => (dirty ? setDiscard(true) : setDraft(null))}
            >
              {t(($) => $.plaza.memory_manager.cancel)}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setCompare(!compare)}
            >
              {t(($) => $.plaza.workspace_files.compare)}
            </Button>
            {(conflict || readBinding !== binding) && (
              <Button
                size="sm"
                variant="outline"
                disabled={busy || uncertain}
                onClick={() => submit("read", true)}
              >
                {t(($) => $.plaza.workspace_files.reload_merge)}
              </Button>
            )}
            <Button
              size="sm"
              disabled={
                !supported ||
                busy ||
                uncertain ||
                conflict ||
                unconfirmed ||
                readBinding !== binding ||
                tooLarge ||
                !draft.trim()
              }
              onClick={() => submit("write")}
            >
              {t(($) => $.plaza.workspace_files.save)}
            </Button>
          </>
        )}
      </div>
    </section>
  );
}

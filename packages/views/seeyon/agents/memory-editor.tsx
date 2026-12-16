"use client";

import {
  cloneElement,
  isValidElement,
  useId,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronRight, Loader2, Trash2 } from "@multica/ui/icons";
import {
  agentMemoryApi,
  agentMemoryKeys,
  type AgentMemory,
  type MemoryInput,
  type MemoryScope,
} from "@multica/core/seeyon/agents";
import { createSafeId } from "@multica/core/utils";
import { projectListOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@multica/ui/components/ui/alert-dialog";
import { useT } from "../../i18n";

const selectClass =
  "h-9 w-full rounded-md border border-input bg-background px-3 text-body focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

function useMemoryLabels() {
  const { t } = useT("agents");
  return {
    kind: (v: string) =>
      v === "rule"
        ? t(($) => $.plaza.memory_manager.rule)
        : v === "experience"
          ? t(($) => $.plaza.memory_manager.experience)
          : t(($) => $.plaza.memory_manager.unknown),
    status: (v: string) =>
      v === "active" || v === "searchable"
        ? t(($) => $.plaza.memory_manager.active)
        : v === "disabled"
          ? t(($) => $.plaza.memory_manager.disabled)
          : v === "pending"
            ? t(($) => $.plaza.memory_manager.pending)
            : t(($) => $.plaza.memory_manager.unknown),
    loading: (v: string) =>
      v === "always"
        ? t(($) => $.plaza.memory_manager.always)
        : v === "matched"
          ? t(($) => $.plaza.memory_manager.matched)
          : v === "on_demand"
            ? t(($) => $.plaza.memory_manager.on_demand)
            : t(($) => $.plaza.memory_manager.unknown),
  };
}
function isConflict(error: unknown) {
  return (
    error instanceof Error &&
    (error.message.includes("memory_conflict") ||
      ("status" in error && error.status === 409))
  );
}
function isSourceUnavailable(error: unknown) {
  return (
    !!error &&
    typeof error === "object" &&
    "status" in error &&
    (error.status === 403 || error.status === 404)
  );
}
function useMemoryMutationError() {
  const { t } = useT("agents");
  return (error: Error, existing: boolean) => {
    if (isSourceUnavailable(error)) {
      return t(($) => $.plaza.lifecycle.source_unavailable);
    }
    if (isConflict(error)) {
      return existing
        ? t(($) => $.plaza.memory_manager.conflict)
        : t(($) => $.plaza.memory_manager.create_conflict);
    }
    if (error.message.includes("memory_context_budget_exceeded")) {
      return t(($) => $.plaza.memory_manager.context_budget);
    }
    if (error.message.includes("memory_storage_budget_exceeded")) {
      return t(($) => $.plaza.memory_manager.storage_budget);
    }
    if (error.message.includes("memory_rule_budget_exceeded")) {
      return t(($) => $.plaza.memory_manager.rule_budget);
    }
    if (error.message.includes("memory_active_limit_exceeded")) {
      return t(($) => $.plaza.memory_manager.active_limit);
    }
    if (error.message.includes("memory_library_limit_exceeded")) {
      return t(($) => $.plaza.memory_manager.library_limit);
    }
    if (error.message.includes("memory_limit_exceeded")) {
      return t(($) => $.plaza.memory_manager.limit);
    }
    if (error.message.includes("private_content_detected")) {
      return t(($) => $.plaza.memory_manager.private_content);
    }
    return t(($) => $.plaza.memory_manager.failed);
  };
}
function Field({ label, children }: { label: string; children: ReactNode }) {
  const id = useId();
  return (
    <div className="flex min-w-0 flex-col gap-1.5 text-body">
      <label htmlFor={id} className="font-medium">
        {label}
      </label>
      {isValidElement<{ id?: string }>(children)
        ? cloneElement(children, { id })
        : children}
    </div>
  );
}
type MemoryDraft = Omit<MemoryInput, "tags">;

function initialInput(entry?: AgentMemory): MemoryDraft {
  return {
    kind: entry?.kind === "rule" ? "rule" : "experience",
    title: entry?.title ?? "",
    summary: entry?.summary ?? "",
    content: entry?.content ?? "",
    category: entry?.category ?? "",
    projectId: entry?.projectId ?? "",
    taskType: entry?.taskType ?? "",
    loadMode:
      entry?.loadMode === "always"
        ? "always"
        : entry?.loadMode === "matched"
          ? "matched"
          : "on_demand",
    status:
      entry?.status === "disabled"
        ? "disabled"
        : entry?.status === "pending" || entry?.status === "searchable"
          ? entry.status
          : "active",
  };
}

function memoryInput(input: MemoryDraft, tagsText: string): MemoryInput {
  return {
    ...input,
    title: input.title.trim(),
    summary: input.summary.trim(),
    category: input.category.trim(),
    taskType: input.taskType.trim(),
    tags: [
      ...new Set(
        tagsText
          .split(/[,，]/)
          .map((tag) => tag.trim())
          .filter(Boolean),
      ),
    ],
  };
}

export function MemoryEditor({
  userId,
  wsId,
  scope,
  entry,
  onSaved,
  onClose,
  onDirtyChange,
  onBusyChange,
}: {
  userId: string;
  wsId: string;
  scope: MemoryScope;
  entry?: AgentMemory;
  onSaved: (id: string) => void;
  onClose: () => void;
  onDirtyChange?: (dirty: boolean) => void;
  onBusyChange?: (busy: boolean) => void;
}) {
  const { t } = useT("agents");
  const formatMutationError = useMemoryMutationError();
  const labels = useMemoryLabels();
  const fromUpload = entry?.sourceType === "upload";
  const client = useQueryClient();
  const [discardOpen, setDiscardOpen] = useState(false);
  const [input, setInput] = useState(() => initialInput(entry));
  const [baseline] = useState(() => JSON.stringify(initialInput(entry)));
  const [checksum] = useState(entry?.checksum ?? "");
  const [tagsText, setTagsText] = useState(entry?.tags.join(", ") ?? "");
  const createRequests = useRef(new Map<string, string>());
  const [invalid, setInvalid] = useState(false);
  const statuses: MemoryInput["status"][] = [
    input.status === "searchable" ? "searchable" : "active",
    "disabled",
    "pending",
  ];
  const value = memoryInput(input, tagsText);
  const contentTooLarge =
    new TextEncoder().encode(input.content).length > 32 * 1024;
  const metadataTooLong =
    [...value.title].length > 160 || [...value.summary].length > 600;
  const projects = useQuery({
    ...projectListOptions(wsId),
    enabled: !!wsId && !fromUpload,
  });
  const save = useMutation({
    mutationFn: ({ value, requestId }: { value: MemoryInput; requestId?: string }) =>
      entry
        ? agentMemoryApi.update(wsId, entry.id, checksum, value)
        : agentMemoryApi.create(wsId, scope, value, requestId),
    onSuccess: async (memory) => {
      createRequests.current.clear();
      await client.invalidateQueries({
        queryKey: agentMemoryKeys.all(userId, wsId),
      });
      onSaved(memory.id);
      onClose();
    },
  });
  const sourceUnavailable = isSourceUnavailable(save.error);
  const previousCreate = !entry && save.isError ? save.variables : undefined;
  const fingerprint = entry ? "" : JSON.stringify(value);
  const sameCreate = previousCreate &&
    JSON.stringify(previousCreate.value) === fingerprint;
  const conflict = isConflict(save.error);
  const outdatedCreateConflict = conflict && !entry && !sameCreate;
  const saveDisabled =
    save.isPending || sourceUnavailable || (conflict && !outdatedCreateConflict);
  const dirty =
    JSON.stringify(input) !== baseline ||
    tagsText !== (entry?.tags.join(", ") ?? "");
  useEffect(() => {
    onDirtyChange?.(dirty);
  }, [dirty, onDirtyChange]);
  useEffect(() => {
    onBusyChange?.(save.isPending);
  }, [save.isPending, onBusyChange]);
  useEffect(
    () => () => {
      onDirtyChange?.(false);
      onBusyChange?.(false);
    },
    [onDirtyChange, onBusyChange],
  );
  useEffect(() => {
    if (!dirty && !save.isPending) return;
    const preventUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", preventUnload);
    return () => window.removeEventListener("beforeunload", preventUnload);
  }, [dirty, save.isPending]);
  const close = () => {
    onClose();
    setDiscardOpen(false);
    if (isConflict(save.error))
      void client.invalidateQueries({
        queryKey: agentMemoryKeys.all(userId, wsId),
      });
  };
  const requestClose = () => {
    if (dirty) setDiscardOpen(true);
    else close();
  };
  const update = <K extends keyof MemoryDraft>(key: K, value: MemoryDraft[K]) =>
    setInput((old) => {
      const next = { ...old, [key]: value };
      if (next.status === "searchable" && next.loadMode !== "on_demand") next.status = "active";
      return next;
    });
  const form = (
    <form
      className="min-w-0 space-y-5"
      onSubmit={(event) => {
        event.preventDefault();
        if (saveDisabled) return;
        if (
          !value.title ||
          !value.content.trim() ||
          value.tags.length > 12 ||
          contentTooLarge ||
          metadataTooLong
        ) {
          setInvalid(true);
          return;
        }
        setInvalid(false);
        let requestId: string | undefined;
        if (!entry) {
          requestId = createRequests.current.get(fingerprint) ?? createSafeId();
          createRequests.current.set(fingerprint, requestId);
        }
        save.mutate({ value, requestId });
      }}
    >
      <header>
        <h3 className="text-title-sm font-semibold">
          {entry
            ? t(($) => $.plaza.memory_manager.edit_title)
            : t(($) => $.plaza.memory_manager.new_title)}
        </h3>
        <p className="mt-2 text-body text-muted-foreground">
          {scope.listingId
            ? t(($) => $.plaza.memory_manager.public_impact)
            : t(($) => $.plaza.memory_manager.private_impact)}
        </p>
      </header>
      <fieldset disabled={save.isPending} className="min-w-0 space-y-4">
        <Field label={t(($) => $.plaza.memory_manager.field_title)}>
          <Input
            value={input.title}
            required
            onChange={(e) => update("title", e.target.value)}
          />
        </Field>
        <Field label={t(($) => $.plaza.memory_manager.field_content)}>
          <Textarea
            className="min-h-64 resize-y font-mono text-caption leading-relaxed"
            value={input.content}
            required
            onChange={(e) => update("content", e.target.value)}
          />
        </Field>
        {!fromUpload && input.kind === "experience" && !input.content && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() =>
              update(
                "content",
                t(($) => $.plaza.memory_manager.template),
              )
            }
          >
            {t(($) => $.plaza.memory_manager.use_template)}
          </Button>
        )}
        {!fromUpload && <details className="group rounded-lg border border-border px-4 py-3">
          <summary className="flex cursor-pointer list-none items-center gap-2 text-body font-medium">
            <ChevronRight className="size-4 transition-transform group-open:rotate-90" />
            {t(($) => $.plaza.memory_import.more)}
          </summary>
          <div className="mt-4 grid gap-4 sm:grid-cols-2">
            <Field label={t(($) => $.plaza.memory_manager.field_kind)}>
              <select
                className={selectClass}
                value={input.kind}
                disabled={!!scope.agentId}
                onChange={(e) => {
                  const kind =
                    e.target.value === "rule" ? "rule" : "experience";
                  setInput((old) => ({
                    ...old,
                    kind,
                    ...(!entry
                      ? { loadMode: kind === "rule" ? "always" : "on_demand" }
                      : {}),
                  }));
                }}
              >
                <option value="experience">{labels.kind("experience")}</option>
                {(!scope.agentId || entry?.kind === "rule") && (
                  <option value="rule">{labels.kind("rule")}</option>
                )}
              </select>
            </Field>

            <Field label={t(($) => $.plaza.memory_manager.field_summary)}>
              <Input
                value={input.summary}
                onChange={(e) => update("summary", e.target.value)}
              />
            </Field>
            <Field label={t(($) => $.plaza.memory_manager.field_loading)}>
              <select
                className={selectClass}
                value={input.loadMode}
                onChange={(e) =>
                  update(
                    "loadMode",
                    e.target.value === "always"
                      ? "always"
                      : e.target.value === "matched"
                        ? "matched"
                        : "on_demand",
                  )
                }
              >
                {(["always", "matched", "on_demand"] as const).map((mode) => (
                  <option key={mode} value={mode}>
                    {labels.loading(mode)}
                  </option>
                ))}
              </select>
            </Field>
            <p className="text-caption text-muted-foreground">
              {input.loadMode === "always"
                ? t(($) => $.plaza.memory_manager.always_hint)
                : input.loadMode === "matched"
                  ? t(($) => $.plaza.memory_manager.matched_hint)
                  : t(($) => $.plaza.memory_manager.on_demand_hint)}
            </p>

            <Field label={t(($) => $.plaza.memory_manager.field_category)}>
              <Input
                value={input.category}
                maxLength={40}
                onChange={(e) => update("category", e.target.value)}
              />
            </Field>
            <Field label={t(($) => $.plaza.memory_manager.field_tags)}>
              <Input
                value={tagsText}
                placeholder={t(($) => $.plaza.memory_manager.tags_hint)}
                onChange={(e) => setTagsText(e.target.value)}
              />
            </Field>
            <Field label={t(($) => $.plaza.memory_manager.field_project)}>
              <select
                className={selectClass}
                value={input.projectId}
                onChange={(e) => update("projectId", e.target.value)}
              >
                <option value="">
                  {t(($) => $.plaza.memory_manager.all_projects)}
                </option>
                {input.projectId &&
                  !projects.data?.some((p) => p.id === input.projectId) && (
                    <option value={input.projectId}>{input.projectId}</option>
                  )}
                {projects.data?.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.title}
                  </option>
                ))}
              </select>
            </Field>
            <Field label={t(($) => $.plaza.memory_manager.field_task)}>
              <select
                className={selectClass}
                value={input.taskType}
                onChange={(e) => update("taskType", e.target.value)}
              >
                <option value="">
                  {t(($) => $.plaza.memory_manager.all_tasks)}
                </option>
                <option value="issue">
                  {t(($) => $.plaza.memory_manager.issue_task)}
                </option>
                <option value="chat">
                  {t(($) => $.plaza.memory_manager.chat_task)}
                </option>
                {input.taskType &&
                  !["issue", "chat"].includes(input.taskType) && (
                    <option value={input.taskType}>{input.taskType}</option>
                  )}
              </select>
            </Field>
            <Field label={t(($) => $.plaza.memory_manager.field_status)}>
              <select
                className={selectClass}
                value={input.status}
                onChange={(e) => {
                  const selected = statuses.find((status) => status === e.target.value);
                  if (selected) update("status", selected);
                }}
              >
                {statuses.map((status) => (
                  <option key={status} value={status}>
                    {status === "pending" && entry?.sourceType === "upload"
                      ? t(($) => $.plaza.uploads.pending_entry)
                      : labels.status(status)}
                  </option>
                ))}
              </select>
            </Field>
          </div>
        </details>}
      </fieldset>
      {invalid && (
        <p role="alert" className="text-caption text-destructive">
          {metadataTooLong
            ? t(($) => $.plaza.memory_manager.metadata_too_long)
            : contentTooLarge
              ? t(($) => $.plaza.memory_manager.too_large)
              : !input.title.trim() || !input.content.trim()
                ? t(($) => $.plaza.memory_manager.required)
                : t(($) => $.plaza.memory_manager.tags_hint)}
        </p>
      )}
      {save.error && !outdatedCreateConflict && (
        <p role="alert" className="text-caption text-destructive">
          {formatMutationError(save.error, !!entry)}
        </p>
      )}
      <div className="sticky bottom-0 flex justify-end gap-2 border-t border-border bg-background pt-4">
        <Button
          type="button"
          variant="outline"
          disabled={save.isPending}
          onClick={() => {
            requestClose();
          }}
        >
          {t(($) => $.plaza.memory_manager.cancel)}
        </Button>
        <Button
          type="submit"
          disabled={saveDisabled}
          aria-busy={save.isPending}
        >
          {save.isPending && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />}
          {t(($) => $.plaza.memory_manager.save)}
        </Button>
      </div>
    </form>
  );
  const confirmation = (
    <AlertDialog open={discardOpen} onOpenChange={setDiscardOpen}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {t(($) => $.plaza.memory_import.discard_title)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t(($) => $.plaza.memory_import.discard_hint)}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <Button variant="outline" onClick={() => setDiscardOpen(false)}>
            {t(($) => $.plaza.memory_import.keep_editing)}
          </Button>
          <Button onClick={close}>
            {t(($) => $.plaza.memory_import.discard)}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
  return (
    <>
      {form}
      {confirmation}
    </>
  );
}

export function DeleteMemory({
  entry,
  userId,
  wsId,
}: {
  entry: AgentMemory;
  userId: string;
  wsId: string;
}) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const [deleteChecksum, setDeleteChecksum] = useState(entry.checksum);
  const remove = useMutation({
    mutationFn: () => agentMemoryApi.remove(wsId, entry.id, deleteChecksum),
    onSuccess: async () => {
      await client.invalidateQueries({
        queryKey: agentMemoryKeys.all(userId, wsId),
      });
      setOpen(false);
    },
  });
  return (
    <AlertDialog
      open={open}
      onOpenChange={(v) => {
        if (!remove.isPending) {
          if (v) setDeleteChecksum(entry.checksum);
          else if (isConflict(remove.error))
            void client.invalidateQueries({
              queryKey: agentMemoryKeys.all(userId, wsId),
            });
          setOpen(v);
          remove.reset();
        }
      }}
    >
      <AlertDialogTrigger
        render={
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t(($) => $.plaza.memory_manager.delete)}
          />
        }
      >
        <Trash2 className="size-4" />
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {t(($) => $.plaza.memory_manager.delete_title)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t(($) => $.plaza.memory_manager.delete_hint)}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {remove.error && (
          <p role="alert" className="text-caption text-destructive">
            {isConflict(remove.error)
              ? t(($) => $.plaza.memory_manager.conflict)
              : t(($) => $.plaza.memory_manager.failed)}
          </p>
        )}
        <AlertDialogFooter>
          <Button
            variant="outline"
            disabled={remove.isPending}
            onClick={() => {
              setOpen(false);
              if (isConflict(remove.error))
                void client.invalidateQueries({
                  queryKey: agentMemoryKeys.all(userId, wsId),
                });
            }}
          >
            {t(($) => $.plaza.memory_manager.cancel)}
          </Button>
          <Button
            variant="destructive"
            disabled={remove.isPending || isConflict(remove.error)}
            aria-busy={remove.isPending}
            onClick={() => remove.mutate()}
          >
            {remove.isPending && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />}
            {t(($) => $.plaza.memory_manager.delete)}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

export function ToggleMemoryStatus({
  entry,
  userId,
  wsId,
}: {
  entry: AgentMemory;
  userId: string;
  wsId: string;
}) {
  const { t } = useT("agents");
  const formatMutationError = useMemoryMutationError();
  const client = useQueryClient();
  const enableTarget: "active" | "searchable" =
    entry.status === "disabled" &&
    entry.restoreStatus === "searchable" &&
    (entry.sourceType === "upload" || entry.sourceType === "auto_extracted") &&
    entry.kind === "experience" &&
    entry.loadMode === "on_demand"
      ? "searchable"
      : "active";
  const updateStatus = useMutation({
    mutationFn: (status: "active" | "disabled" | "searchable") =>
      agentMemoryApi.update(wsId, entry.id, entry.checksum, {
        ...initialInput(entry),
        tags: entry.tags,
        status,
      }),
    onSuccess: async () => {
      await client.invalidateQueries({
        queryKey: agentMemoryKeys.all(userId, wsId),
      });
    },
    onError: (error) => {
      if (isConflict(error)) {
        void client.invalidateQueries({
          queryKey: agentMemoryKeys.all(userId, wsId),
        });
      }
    },
  });
  const canDisable = entry.status === "active" || entry.status === "searchable";
  const canEnable = !canDisable;
  return (
    <>
      {canEnable && (
        <Button
          size="sm"
          variant="outline"
          disabled={updateStatus.isPending}
          aria-busy={
            updateStatus.isPending && updateStatus.variables === enableTarget
          }
          onClick={() => updateStatus.mutate(enableTarget)}
        >
          {updateStatus.isPending && updateStatus.variables === enableTarget && (
            <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
          )}
          {t(($) => $.plaza.memory_manager.enable)}
        </Button>
      )}
      {canDisable && (
        <Button
          size="sm"
          variant="outline"
          disabled={updateStatus.isPending}
          aria-busy={updateStatus.isPending && updateStatus.variables === "disabled"}
          onClick={() => updateStatus.mutate("disabled")}
        >
          {updateStatus.isPending && updateStatus.variables === "disabled" && (
            <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
          )}
          {t(($) => $.plaza.memory_manager.disable)}
        </Button>
      )}
      {updateStatus.error && (
        <p role="alert" className="w-full text-caption text-destructive">
          {formatMutationError(updateStatus.error, true)}
        </p>
      )}
    </>
  );
}

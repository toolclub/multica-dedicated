"use client";

import { useEffect, useState, type ComponentProps } from "react";
import { useQuery } from "@tanstack/react-query";
import { BookOpen, LockKeyhole, Search } from "@multica/ui/icons";
import {
  agentMemoryOptions,
  agentMemoryApi,
  type MemoryScope,
  type AgentMemory,
} from "@multica/core/seeyon/agents";
import { createSafeId } from "@multica/core/utils";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import { Input } from "@multica/ui/components/ui/input";
import { Button } from "@multica/ui/components/ui/button";
import { RichContent } from "../../rich-content";
import { useT } from "../../i18n";
import { MemoryEditor, DeleteMemory, ToggleMemoryStatus } from "./memory-editor";
import { MemoryDocumentImport } from "./memory-document-import";
import { MemoryUploads } from "./memory-uploads";
import { MemoryChanges } from "./memory-changes";
import { MemoryDetails } from "./memory-details";

export function MemoryNotebook(
  props: ComponentProps<typeof MemoryNotebookContents>,
) {
  return (
    <MemoryNotebookContents
      key={`${props.userId}:${props.wsId}:${props.scope.agentId ?? props.scope.listingId}:${props.origin}:${props.initialMemoryId ?? ""}`}
      {...props}
    />
  );
}

function MemoryNotebookContents({
  userId,
  wsId,
  scope,
  origin,
  initialMemoryId = "",
  onDirtyChange,
  onBusyChange,
}: {
  userId: string;
  wsId: string;
  scope: MemoryScope;
  origin: "public" | "personal";
  initialMemoryId?: string;
  onDirtyChange?: (dirty: boolean) => void;
  onBusyChange?: (busy: boolean) => void;
}) {
  const { t } = useT("agents");
  const paths = useWorkspacePaths();
  const memoryOptions = agentMemoryOptions(userId, wsId, scope);
  const memories = useQuery(memoryOptions);
  const [search, setSearch] = useState("");
  const [saved, setSaved] = useState(false);
  const [savedId, setSavedId] = useState(initialMemoryId);
  const [editing, setEditing] = useState<string | null>(
    origin === "personal" && initialMemoryId ? initialMemoryId : null,
  );
  const [editingSnapshot, setEditingSnapshot] = useState<AgentMemory>();
  const [editRequestId, setEditRequestId] = useState(createSafeId);
  const editRead = useQuery({
    queryFn: () => agentMemoryApi.list(wsId, scope),
    queryKey: [...memoryOptions.queryKey, "editor", editing, editRequestId],
    enabled: memoryOptions.enabled && editing !== null && editing !== "new",
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const items = (memories.data?.items ?? []).filter((item) =>
    origin === "public" ? item.scope === "listing" : item.scope === "agent",
  );
  const visible = items.filter((item) =>
    `${item.title} ${item.summary} ${item.category} ${item.tags.join(" ")}`
      .toLocaleLowerCase()
      .includes(search.trim().toLocaleLowerCase()),
  );
  const canManage =
    memories.data?.canManage === true &&
    (origin === "personal" || !!scope.listingId);
  const onSaved = (id: string) => {
    setSavedId(id);
    setSaved(true);
    setSearch("");
  };
  const freshEntry = editRead.data?.items.find(
    (item) =>
      item.id === editing &&
      (origin === "public" ? item.scope === "listing" : item.scope === "agent"),
  );
  useEffect(() => {
    // Freeze the freshly read source only when opening; later cache updates must
    // not replace a user's draft or its optimistic concurrency checksum.
    if (
      !editingSnapshot &&
      !editRead.isFetching &&
      !editRead.isError &&
      freshEntry?.canEdit &&
      editRead.data?.canManage &&
      (origin === "personal" || !!scope.listingId)
    )
      setEditingSnapshot(freshEntry);
  }, [
    editingSnapshot,
    freshEntry,
    editRead.isFetching,
    editRead.isError,
    editRead.data?.canManage,
    origin,
    scope.listingId,
  ]);
  const entry = editingSnapshot;
  const unsupported =
    memories.data?.runtimeSupported === false ? (
      <p
        role="status"
        className="rounded-lg border border-border bg-muted/30 p-4 text-body"
      >
        {t(($) => $.plaza.memory_manager.runtime_unsupported)}
      </p>
    ) : null;
  const openEditor = (value?: AgentMemory) => {
    setEditingSnapshot(undefined);
    setEditRequestId(createSafeId());
    setEditing(value?.id ?? "new");
  };
  if (editing !== null && editing !== "new" && !editingSnapshot)
    return (
      <section className="space-y-4">
        {editRead.isPending ? (
          <p role="status">{t(($) => $.plaza.loading)}</p>
        ) : (
          <p role="alert" className="text-body text-destructive">
            {t(($) => $.plaza.memory_manager.load_failed)}
          </p>
        )}
        <div className="flex gap-2">
          <Button variant="outline" onClick={() => setEditing(null)}>
            {t(($) => $.plaza.memory_manager.cancel)}
          </Button>
          {!editRead.isPending && (
            <Button
              onClick={() => void editRead.refetch()}
              disabled={editRead.isFetching}
            >
              {t(($) => $.plaza.retry)}
            </Button>
          )}
        </div>
      </section>
    );
  if (
    (canManage || !!editingSnapshot) &&
    editing !== null &&
    (editing === "new" || (entry && entry.canEdit))
  )
    return (
      <div className="space-y-4">
        {unsupported}
        <MemoryEditor
          key={editing}
          {...{
            userId,
            wsId,
            scope,
            entry,
            onSaved,
            onDirtyChange,
            onBusyChange,
          }}
          onClose={() => {
            setEditing(null);
            setEditingSnapshot(undefined);
          }}
        />
      </div>
    );
  return (
    <section className="min-w-0 space-y-5">
      {unsupported}
      <header className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h3 className="text-title-sm font-semibold">
            {origin === "public"
              ? t(($) => $.plaza.lifecycle.public_memory)
              : t(($) => $.plaza.lifecycle.personal_memory)}
          </h3>
          <span className="rounded-md bg-muted px-2 py-1 text-caption text-muted-foreground">
            {origin === "public" && !scope.listingId
              ? t(($) => $.plaza.maintenance.readonly)
              : scope.listingId
                ? t(($) => $.plaza.memory_manager.public)
                : t(($) => $.plaza.memory_manager.private)}
          </span>
        </div>
        {origin === "public" && memories.isSuccess && <p className="text-caption text-muted-foreground">
          {t(($) => $.plaza.publish_form.public_count, { count: items.filter(item => item.kind === "experience" && item.status === "active").length })}
        </p>}
        <p className="text-body text-muted-foreground">
          {origin === "public"
            ? t(($) => $.plaza.lifecycle.public_hint)
            : t(($) => $.plaza.lifecycle.personal_hint)}
        </p>
      </header>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <label className="relative min-w-40 flex-1">
          <Search className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            className="pl-9"
            aria-label={t(($) => $.plaza.memory_manager.search)}
            placeholder={t(($) => $.plaza.memory_manager.search)}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
          />
        </label>
        {canManage && (
          <div className="flex flex-wrap gap-2">
            <Button size="sm" onClick={() => openEditor()}>
              {t(($) => $.plaza.memory_manager.add)}
            </Button>
            {origin === "public" && <MemoryDocumentImport
              {...{ userId, wsId, scope }}
              existingTitles={items.map((item) => item.title)}
              onImported={onSaved}
            />}
          </div>
        )}
      </div>
      {canManage && origin === "personal" && scope.agentId && (
        <MemoryUploads {...{ userId, wsId }} agentId={scope.agentId} memories={items} onEdit={openEditor} />
      )}
      {saved && (
        <p
          role="status"
          className="rounded-lg border border-border bg-muted/30 px-3 py-2 text-caption"
        >
          {scope.agentId
            ? t(($) => $.plaza.lifecycle.saved_source)
            : t(($) => $.plaza.lifecycle.public_saved)}
        </p>
      )}
      {memories.isPending ? (
        <p role="status">{t(($) => $.plaza.loading)}</p>
      ) : memories.error ? (
        <p role="alert" className="text-body text-destructive">
          {t(($) => $.plaza.memory_manager.load_failed)}
          <Button variant="ghost" onClick={() => void memories.refetch()}>
            {t(($) => $.plaza.retry)}
          </Button>
        </p>
      ) : (
        <div className="divide-y divide-border rounded-xl border border-border">
          {!visible.length && (
            <div className="flex flex-col items-center gap-3 px-5 py-12 text-center text-muted-foreground">
              <BookOpen className="size-7 stroke-1" />
              <p className="text-body">
                {search
                  ? t(($) => $.plaza.memory_manager.no_results)
                  : t(($) => $.plaza.memory_manager.empty)}
              </p>
            </div>
          )}
          {visible.map((entry) => (
            <MemoryDetails
              key={`${entry.id}:${savedId === entry.id}`}
              initiallyOpen={savedId === entry.id}
              className="group/note px-5"
              summary={
                <summary className="cursor-pointer py-4 text-body font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring">
                  {entry.title}
                  <span className="ml-3 text-caption font-normal text-muted-foreground">
                    {entry.kind === "rule"
                      ? t(($) => $.plaza.memory_manager.rule)
                      : t(($) => $.plaza.memory_manager.experience)}{" "}
                    ·{" "}
                    {entry.status === "active" || entry.status === "searchable"
                      ? t(($) => $.plaza.memory_manager.active)
                      : entry.status === "disabled"
                        ? t(($) => $.plaza.memory_manager.disabled)
                        : entry.sourceType === "upload"
                          ? t(($) => $.plaza.uploads.pending_entry)
                          : t(($) => $.plaza.memory_manager.pending)}
                  </span>
                </summary>
              }
            >
              <div className="min-w-0 space-y-4 pb-5">
                {entry.sourceType !== "upload" && entry.summary && (
                  <p className="text-body text-muted-foreground">
                    {entry.summary}
                  </p>
                )}
                <div className="overflow-x-auto rounded-lg bg-muted/20 p-4">
                  <RichContent
                    content={entry.content}
                    density="document"
                    phase="settled"
                  />
                </div>
                {entry.sourceType !== "upload" && entry.sourceFile && (
                  <details className="rounded-lg border border-border px-3 py-2 text-caption">
                    <summary className="cursor-pointer break-all text-muted-foreground">
                      {t(($) => $.plaza.uploads.source)} · {entry.sourceFile}
                      {entry.sourcePath && entry.sourcePath !== entry.sourceFile && ` / ${entry.sourcePath}`}
                    </summary>
                    {entry.sourceEvidence && <blockquote className="mt-2 whitespace-pre-wrap break-words border-l-2 border-border pl-3">{entry.sourceEvidence}</blockquote>}
                  </details>
                )}
                {entry.sourceType !== "upload" && <details className="text-caption text-muted-foreground">
                  <summary className="cursor-pointer">
                    {t(($) => $.plaza.lifecycle.attributes)}
                  </summary>
                  <dl className="mt-3 grid grid-cols-2 gap-3">
                    <div>
                      <dt>{t(($) => $.plaza.memory_manager.field_loading)}</dt>
                      <dd>
                        {entry.loadMode === "always"
                          ? t(($) => $.plaza.memory_manager.always)
                          : entry.loadMode === "matched"
                            ? t(($) => $.plaza.memory_manager.matched)
                            : t(($) => $.plaza.memory_manager.on_demand)}
                      </dd>
                    </div>
                    <div>
                      <dt>{t(($) => $.plaza.memory_manager.field_category)}</dt>
                      <dd>{entry.category || "—"}</dd>
                    </div>
                    <div>
                      <dt>{t(($) => $.plaza.memory_manager.field_project)}</dt>
                      <dd className="break-all">{entry.projectId || "—"}</dd>
                    </div>
                    <div>
                      <dt>{t(($) => $.plaza.memory_manager.field_task)}</dt>
                      <dd>{entry.taskType || "—"}</dd>
                    </div>
                    <div>
                      <dt>{t(($) => $.plaza.memory_manager.field_updated)}</dt>
                      <dd>
                        {entry.updatedAt &&
                        !Number.isNaN(Date.parse(entry.updatedAt))
                          ? new Date(entry.updatedAt).toLocaleString()
                          : "—"}
                      </dd>
                    </div>
                    <div>
                      <dt>{t(($) => $.plaza.memory_manager.field_tags)}</dt>
                      <dd>{entry.tags.join(", ") || "—"}</dd>
                    </div>
                  </dl>
                </details>}
                {canManage && entry.canEdit ? (
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => openEditor(entry)}
                    >
                      {t(($) => $.plaza.memory_manager.edit)}
                    </Button>
                    <ToggleMemoryStatus {...{ entry, userId, wsId }} />
                    <DeleteMemory {...{ entry, userId, wsId }} />
                  </div>
                ) : (
                  <p className="flex items-center gap-2 text-caption text-muted-foreground">
                    <LockKeyhole className="size-3.5" />
                    {t(($) => $.plaza.memory_manager.publisher_only)}
                  </p>
                )}
              </div>
            </MemoryDetails>
          ))}
        </div>
      )}
      {origin === "public" && scope.agentId && items[0]?.listingId && (
        <AppLink
          href={`${paths.agentPlaza()}?memory=${encodeURIComponent(items[0].listingId)}`}
          className="inline-flex text-caption underline underline-offset-4"
        >
          {t(($) => $.plaza.lifecycle.view_public)} ↗
        </AppLink>
      )}
      {canManage && (
        <MemoryChanges {...{ userId, wsId, scope }} />
      )}
    </section>
  );
}

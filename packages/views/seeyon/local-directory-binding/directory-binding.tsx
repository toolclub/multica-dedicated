"use client";

import { useId, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { FolderOpen, GitBranch, LoaderCircle, Monitor, Pencil, Trash2 } from "@multica/ui/icons";
import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { directoryMachines, isAbsoluteDirectoryPath, useRemoveDirectoryBinding } from "@multica/core/seeyon/local-directory-binding";
import { projectResourcesOptions, useCreateProjectResource, useUpdateProjectResource } from "@multica/core/projects";
import { runtimeListOptions } from "@multica/core/runtimes";
import type { LocalDirectoryResourceRef, ProjectResource } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@multica/ui/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@multica/ui/components/ui/select";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { useT } from "../../i18n";
import { useDirectoryBindingCopy } from "./copy";
import { buildRuntimeMachines } from "../../runtimes/components/runtime-machines";

type DirectoryResource = ProjectResource & { resource_ref: LocalDirectoryResourceRef };

/** Web entry point; the desktop keeps its native folder picker. */
export function LocalDirectoryBindingControl({ projectId, resource }: {
  projectId: string;
  resource?: DirectoryResource;
}) {
  const c = useDirectoryBindingCopy();
  const [open, setOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!saving) setOpen(next); }}>
      <DialogTrigger render={
        <Button
          variant="ghost"
          size={resource ? "icon-xs" : "sm"}
          className={resource ? "shrink-0" : "h-7 justify-start px-2 text-caption text-muted-foreground hover:text-foreground"}
          aria-label={resource ? `${c.edit}: ${resource.resource_ref.local_path}` : c.add}
          title={resource ? c.edit : undefined}
        />
      }>
        {resource ? <Pencil className="size-3" /> : <><FolderOpen className="size-3" />{c.add}</>}
      </DialogTrigger>
      {open && <DirectoryBindingForm projectId={projectId} resource={resource} onSavingChange={setSaving} onClose={() => setOpen(false)} />}
    </Dialog>
  );
}

function DirectoryBindingForm({ projectId, resource, onSavingChange, onClose }: {
  projectId: string;
  resource?: DirectoryResource;
  onSavingChange: (saving: boolean) => void;
  onClose: () => void;
}) {
  const c = useDirectoryBindingCopy();
  const wsId = useWorkspaceId();
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const id = useId();
  const [path, setPath] = useState(resource?.resource_ref.local_path ?? "");
  const [daemonId, setDaemonId] = useState(resource?.resource_ref.daemon_id ?? "");
  const [submitted, setSubmitted] = useState(false);
  const [error, setError] = useState("");
  const savingRef = useRef(false);
  const runtimeQuery = useQuery(runtimeListOptions(wsId));
  const resourceQuery = useQuery(projectResourcesOptions(wsId, projectId));
  const create = useCreateProjectResource(wsId, projectId);
  const update = useUpdateProjectResource(wsId, projectId);
  const machines = directoryMachines(buildRuntimeMachines(runtimeQuery.data ?? [], { now: Date.now(), currentUserId: userId }), resourceQuery.data ?? [], userId);
  const machine = machines.find((m) => m.daemonId === daemonId);
  const invalidPath = !isAbsoluteDirectoryPath(path);
  const invalidMachine = !resource && (!machine || machine.attached || !machine.usable);
  const saving = create.isPending || update.isPending;
  const loading = runtimeQuery.isPending || resourceQuery.isPending;
  const loadFailed = resourceQuery.isError || (!resource && runtimeQuery.isError);
  const mode = resource?.resource_ref.execution_mode === "worktree" ? c.parallel : c.direct;

  async function save(event: React.FormEvent) {
    event.preventDefault();
    setSubmitted(true);
    setError("");
    if (savingRef.current || invalidPath || invalidMachine || loadFailed || (!resource && loading)) return;
    savingRef.current = true;
    onSavingChange(true);
    try {
      if (resource) {
        // Read the current query row so a refreshed mode/label is preserved.
        const current = resourceQuery.data?.find((r) => r.id === resource.id);
        if (!current) throw new Error(c.missingResource);
        await update.mutateAsync({
          resourceId: resource.id,
          data: { resource_ref: { ...current.resource_ref, local_path: path.trim() } },
        });
      } else {
        await create.mutateAsync({
          resource_type: "local_directory",
          resource_ref: { local_path: path.trim(), daemon_id: daemonId, execution_mode: "in_place" },
        });
      }
      toast.success(c.saved);
      onClose();
    } catch (err) {
      setError(err instanceof ApiError && err.status === 409 ? c.conflict : err instanceof Error ? err.message : c.failed);
    } finally {
      savingRef.current = false;
      onSavingChange(false);
    }
  }

  return (
    <DialogContent className="sm:max-w-lg" showCloseButton={!saving}>
      <DialogHeader>
        <DialogTitle>{resource ? c.edit : c.add}</DialogTitle>
        <DialogDescription>{resource ? c.editDescription : c.description}</DialogDescription>
      </DialogHeader>
      <form id={id} onSubmit={(event) => void save(event)} className="space-y-4" noValidate>
        <div className="space-y-1.5">
          <Label htmlFor={`${id}-machine`}>{c.machine}</Label>
          {resource ? (
            <div className="flex items-center gap-2 text-caption" id={`${id}-machine`}>
              <Monitor className="size-4 shrink-0 text-muted-foreground" />
              <span className="break-all">{machine?.name ?? c.unknownMachine}</span>
              {machine && <span className="text-muted-foreground">{machine.online ? c.online : c.offline}</span>}
            </div>
          ) : (
            <Select
              items={machines.map((m) => ({ value: m.daemonId, label: `${m.name} · ${m.online ? c.online : c.offline}` }))}
              value={daemonId || null}
              onValueChange={(value) => { setDaemonId(value ?? ""); setError(""); }}
              disabled={saving || loading || loadFailed}
            >
              <SelectTrigger id={`${id}-machine`} className="w-full min-w-0" aria-invalid={submitted && invalidMachine} aria-describedby={submitted && invalidMachine ? `${id}-machine-error` : undefined}>
                <SelectValue placeholder={c.chooseMachine} />
              </SelectTrigger>
              <SelectContent>
                {machines.map((m) => (
                  <SelectItem key={m.daemonId} value={m.daemonId} disabled={m.attached || !m.usable}>
                    <span className="flex min-w-0 flex-col">
                      <span className="truncate">{m.name}{" · "}{m.online ? c.online : c.offline}</span>
                      {(m.attached || !m.usable) && <span className="text-micro text-muted-foreground">{m.attached ? c.attached : c.private}</span>}
                    </span>
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          {submitted && invalidMachine && <p role="alert" id={`${id}-machine-error`} className="text-caption text-destructive">{machine?.attached ? c.conflict : c.requiredMachine}</p>}
          {!resource && !loading && !loadFailed && machines.length === 0 && <p className="text-caption text-muted-foreground">{c.empty}</p>}
          {!resource && loading && <p role="status" className="text-caption text-muted-foreground">{c.loading}</p>}
        </div>
        <div className="space-y-1.5">
          <Label htmlFor={`${id}-path`}>{c.path}</Label>
          <Input id={`${id}-path`} value={path} placeholder={c.pathPlaceholder} onChange={(event) => { setPath(event.target.value); setError(""); }} disabled={saving} autoComplete="off" spellCheck={false} aria-invalid={submitted && invalidPath} aria-describedby={submitted && invalidPath ? `${id}-path-error` : undefined} />
          {submitted && invalidPath && <p role="alert" id={`${id}-path-error`} className="text-caption text-destructive">{c.invalidPath}</p>}
        </div>
        <div className="space-y-1 text-caption">
          <p className="flex items-center gap-2"><FolderOpen className="size-4 text-muted-foreground" />{mode}</p>
          {!resource && <p className="text-muted-foreground">{c.runtimeHint}</p>}
          {resource && <p className="text-muted-foreground">{c.description}</p>}
        </div>
        {loadFailed && <div role="alert" className="text-caption text-destructive">
          {c.loadFailed}
          <Button type="button" variant="link" size="sm" onClick={() => { void runtimeQuery.refetch(); void resourceQuery.refetch(); }}>{c.retry}</Button>
        </div>}
        {error && !(invalidMachine && machine?.attached && error === c.conflict) && <p role="alert" className="break-words text-caption text-destructive">{error}</p>}
      </form>
      <DialogFooter>
        <Button variant="outline" onClick={onClose} disabled={saving}>{c.cancel}</Button>
        <Button type="submit" form={id} disabled={saving || loadFailed || resourceQuery.isPending || (!resource && (loading || machines.every((m) => m.attached || !m.usable)))} aria-busy={saving}>
          {saving && <LoaderCircle className="size-4 animate-spin motion-reduce:animate-none" />}
          {saving ? c.saving : resource ? c.save : c.add}
        </Button>
      </DialogFooter>
    </DialogContent>
  );
}

/** Keeps web resources legible even though the browser has no local daemon. */
export function LocalDirectoryBindingRow({ projectId, resource, onEditMode }: {
  projectId: string;
  resource: DirectoryResource;
  onEditMode: (resource: DirectoryResource) => void;
}) {
  const c = useDirectoryBindingCopy();
  const { t } = useT("projects");
  const wsId = useWorkspaceId();
  const remove = useRemoveDirectoryBinding(wsId, projectId);
  const removingRef = useRef(false);
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const { data: runtimes = [] } = useQuery(runtimeListOptions(wsId));
  const machine = directoryMachines(buildRuntimeMachines(runtimes, { now: Date.now(), currentUserId: userId }), [], userId).find((m) => m.daemonId === resource.resource_ref.daemon_id);
  const ref = resource.resource_ref;
  const title = resource.label || ref.label || ref.local_path.split(/[\\/]/).filter(Boolean).at(-1) || ref.local_path;
  return (
    <div className="space-y-1 text-caption" data-testid="local-directory-binding-row">
      <div className="flex items-center gap-2">
        <FolderOpen className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate" title={title}>{title}</span>
        <LocalDirectoryBindingControl projectId={projectId} resource={resource} />
        <Button variant="ghost" size="icon-xs" onClick={() => onEditMode(resource)} aria-label={t(($) => $.resources.mode_edit_tooltip)} title={t(($) => $.resources.mode_edit_tooltip)}><GitBranch className="size-3" /></Button>
        <Button variant="ghost" size="icon-xs" disabled={remove.isPending} aria-busy={remove.isPending} onClick={async () => {
          if (removingRef.current) return;
          removingRef.current = true;
          try {
            await remove.mutateAsync(resource.id);
            toast.success(t(($) => $.resources.toast_removed));
          } catch (err) {
            toast.error(err instanceof Error ? err.message : t(($) => $.resources.toast_remove_failed));
          } finally {
            removingRef.current = false;
          }
        }} aria-label={t(($) => $.resources.remove_tooltip)} title={c.removeHint}>
          {remove.isPending ? <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" /> : <Trash2 className="size-3" />}
        </Button>
      </div>
      <Tooltip>
        <TooltipTrigger render={<div className="min-w-0 pl-5 text-micro text-muted-foreground" tabIndex={0} />}>
          <p className="truncate">{machine?.name ?? c.unknownMachine}{machine ? ` · ${machine.online ? c.online : c.offline}` : ""}</p>
          <p className="truncate font-mono">{ref.local_path}</p>
        </TooltipTrigger>
        <TooltipContent className="max-w-sm break-all">{ref.local_path}</TooltipContent>
      </Tooltip>
      <p className="pl-5 text-micro text-muted-foreground">{ref.execution_mode === "worktree" ? c.parallel : c.direct}</p>
    </div>
  );
}

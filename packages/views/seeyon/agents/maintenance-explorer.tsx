"use client";

import { useCallback, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, Folder, FileText } from "@multica/ui/icons";
import type { Agent } from "@multica/core/types";
import {
  workspaceFileOptions,
  plazaCapabilitiesOptions,
  plazaOperationOptions,
  type PlazaInstallation,
  type PlazaListing,
} from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { useT } from "../../i18n";
import { WorkspaceMemoryImport } from "./workspace-memory-import";
import { WorkspaceBindingForm } from "./workspace-binding-form";
import { WorkspaceFileEditor } from "./workspace-file-editor";
import { MemoryNotebook } from "./memory-notebook";
import { MemorySyncPanel } from "./memory-sync-panel";
import { PlatformCapabilitiesPreview } from "./platform-capabilities-preview";

type Props = {
  userId: string;
  wsId: string;
} & (
  | {
      listing: Pick<PlazaListing, "id" | "releaseId" | "version">;
      agent?: never;
      installation?: never;
      onDirtyChange?: never;
      onBusyChange?: never;
    }
  | {
      listing?: never;
      agent: Agent;
      installation?: PlazaInstallation;
      onDirtyChange?: (dirty: boolean) => void;
      onBusyChange?: (busy: boolean) => void;
    }
);

function Property({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid gap-1 sm:grid-cols-[100px_minmax(0,1fr)] sm:gap-4">
      <dt className="text-caption text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-words text-body">{children || "—"}</dd>
    </div>
  );
}

export function MaintenanceExplorer({
  agent,
  listing,
  installation,
  userId,
  wsId,
  onDirtyChange,
  onBusyChange,
}: Props) {
  const { t } = useT("agents");
  const [node, setNode] = useState(agent ? "memory-private" : "workspace");
  const [memoryId, setMemoryId] = useState("");
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState(false);
  const [editorEpoch, setEditorEpoch] = useState(0);
  const [pending, setPending] = useState<{
    node: string;
    memoryId: string;
  } | null>(null);
  const handleDirty = useCallback(
    (value: boolean) => {
      setDirty(value);
      onDirtyChange?.(value);
    },
    [onDirtyChange],
  );
  const handleBusy = useCallback(
    (value: boolean) => {
      setBusy(value);
      onBusyChange?.(value);
    },
    [onBusyChange],
  );
  const binding = useQuery(workspaceFileOptions(userId, wsId, agent?.id ?? ""));
  const manualWorkspace = !!agent && !installation && binding.data?.bindingSource !== "installation";
  const needsDirectory = manualWorkspace && binding.data?.bindingSource === "none" && !binding.data.localRoot;
  const capabilities = useQuery(plazaCapabilitiesOptions(userId, wsId, listing?.id ?? "", listing?.releaseId ?? ""));
  const operation = useQuery(
    plazaOperationOptions(userId, installation?.operationId ?? "", wsId),
  );
  const snapshot = operation.data?.snapshot;
  const contents = capabilities.data;
  const composeVersion = agent
    ? operation.data?.composeVersion
    : contents?.requirements.composeVersion;
  const repositories = snapshot?.repositories.filter((repo) => repo.status !== "source-unavailable") ?? [];
  const indexedRepositories = repositories
    .map((repo, index) => ({ repo, index }))
    .filter(({ repo }) => repo.status === "remote-index" || repo.index === "present-not-executed");
  const releaseFiles = contents?.files ?? [];
  const skillNames = [
    ...new Set(
      releaseFiles
        .filter((file) => file.kind === "skill")
        .map((file) => file.path.split("/")[1])
        .filter((name): name is string => !!name),
    ),
  ];
  const editable =
    !!agent &&
    agent.owner_id === userId &&
    agent.workspace_id === wsId &&
    !agent.archived_at;
  const select = (id: string, selectedMemoryId = "") => {
    if (busy) return;
    if (id === node && (!selectedMemoryId || selectedMemoryId === memoryId))
      return;
    if (dirty) {
      setPending({ node: id, memoryId: selectedMemoryId });
      return;
    }
    setNode(id);
    setMemoryId(selectedMemoryId);
  };
  const leaf = (id: string, label: string) => (
    <button
      key={id}
      type="button"
      aria-pressed={node === id}
      onClick={() => select(id)}
      className={`flex w-full min-w-0 items-center gap-2 rounded-md px-2 py-2 text-left text-caption outline-none focus-visible:ring-2 focus-visible:ring-ring ${node === id ? "bg-background font-medium text-foreground shadow-surface ring-1 ring-border hover:bg-background" : "text-muted-foreground hover:bg-accent/50"}`}
    >
      <FileText className="size-3 shrink-0" />
      <span className="break-words">{label}</span>
    </button>
  );
  const branch = (label: string, children: ReactNode, open = false) => (
    <details open={open} className="group/branch">
      <summary className="flex cursor-pointer list-none items-center gap-1.5 py-2 text-caption font-medium [&::-webkit-details-marker]:hidden">
        <ChevronRight className="size-3 shrink-0 transition-transform group-open/branch:rotate-90" />
        <Folder className="size-3.5 shrink-0 text-muted-foreground" />
        {label}
      </summary>
      <div className="ml-2 space-y-0.5 border-l border-border pl-3">
        {children}
      </div>
    </details>
  );
  const missing = (
    <p className="text-body text-muted-foreground">
      {t(($) => $.plaza.catalog.not_collected)}
    </p>
  );
  const selectedRepository = node.startsWith("repo:")
    ? repositories[Number(node.slice(5))]
    : undefined;
  const selectedIndex = node.startsWith("index:")
    ? repositories[Number(node.slice(6))]
    : undefined;
  const selectedSkill = node.startsWith("skill:")
    ? skillNames[Number(node.slice("skill:".length))]
    : undefined;
  const file = node.startsWith("file:")
    ? releaseFiles[Number(node.slice(5))]
    : undefined;
  const heading =
    node === "workspace"
        ? t(($) => $.plaza.catalog.workspace)
        : node === "skills"
          ? "Skills"
          : node === "guidance"
            ? t(($) => $.plaza.instructions)
            : node === "platform" ? t(($) => $.plaza.platform.title)
            : node === "runtime"
              ? t(($) => $.plaza.catalog.runtime)
              : node === "verification"
                ? t(($) => $.plaza.catalog.verification)
                : node === "clients"
                  ? t(($) => $.plaza.catalog.clients)
                  : node === "tools"
                    ? t(($) => $.plaza.maintenance.tools)
                    : node === "agents-file"
                      ? "AGENTS.md"
                      : (selectedRepository?.path ??
                        selectedIndex?.path ??
                        selectedSkill ??
                        file?.path ??
                        "");
  return (
    <div className="min-w-0 space-y-4">
      {listing && (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.plaza.catalog.declared_hint)}
        </p>
      )}
      {(capabilities.error || operation.error) && (
        <div
          role="alert"
          className="flex items-center gap-2 text-body text-destructive"
        >
          {t(($) => $.plaza.catalog.load_failed)}
          <Button
            variant="ghost"
            onClick={() => {
              if (listing) void capabilities.refetch();
              if (installation) void operation.refetch();
            }}
          >
            {t(($) => $.plaza.retry)}
          </Button>
        </div>
      )}
      <div className="grid overflow-hidden rounded-xl border border-border bg-background md:grid-cols-[170px_minmax(0,1fr)] xl:grid-cols-[210px_minmax(0,1fr)]">
        <nav
          aria-label={t(($) => $.plaza.catalog.registration)}
          className="max-h-[36rem] space-y-2 overflow-y-auto border-b bg-muted/30 p-3 md:border-b-0 md:border-r xl:p-4"
        >
          {listing && ((contents?.agent.skills?.length ?? 0) > 0 || Object.keys(contents?.agent.mcpServers ?? {}).length > 0) && leaf("platform", t(($) => $.plaza.platform.title))}
          {listing &&
            branch(
              "Skills",
              skillNames.length > 0
                ? skillNames.map((name, index) => leaf(`skill:${index}`, name))
                : leaf("skills", t(($) => $.plaza.catalog.skills)),
              true,
            )}
          {branch(
            t(($) => $.plaza.catalog.workspace),
            <>
              {leaf(
                "workspace",
                t(($) => $.plaza.maintenance.directory),
              )}
              {repositories.length > 0 &&
                branch(
                  t(($) => $.plaza.catalog.repositories),
                  repositories.map((repo, index) =>
                    leaf(`repo:${index}`, repo.path),
                  ),
                )}
              {indexedRepositories.length > 0 &&
                branch(
                  "CodeGraph",
                  indexedRepositories.map(({ repo, index }) =>
                    leaf(`index:${index}`, repo.path),
                  ),
                )}
              {agent && (!manualWorkspace || binding.data?.localRoot) && leaf("agents-file", "AGENTS.md")}
              {listing &&
                branch(
                  t(($) => $.plaza.maintenance.entries),
                  <>
                    {leaf(
                      "clients",
                      t(($) => $.plaza.catalog.clients),
                    )}
                    {releaseFiles
                      .filter((f) => f.kind !== "skill")
                      .map((f) =>
                        leaf(`file:${releaseFiles.indexOf(f)}`, f.path),
                      )}
                  </>,
                  true,
                )}
              {agent && (!manualWorkspace || binding.data?.localRoot) &&
                leaf(
                  "local-memory",
                  t(($) => $.plaza.lifecycle.memory_files),
                )}
              {!manualWorkspace && leaf(
                "tools",
                t(($) => $.plaza.maintenance.tools),
              )}
            </>,
            true,
          )}
          {branch(
            t(($) => $.plaza.memory_manager.title),
            <>
              {agent ? (
                <>
                  {!manualWorkspace && leaf(
                    "memory-public",
                    t(($) => $.plaza.lifecycle.public_memory),
                  )}
                  {leaf(
                    "memory-private",
                    t(($) => $.plaza.lifecycle.personal_memory),
                  )}
                </>
              ) : (
                leaf(
                  "guidance",
                  t(($) => $.plaza.instructions),
                )
              )}
            </>,
            true,
          )}
          {listing &&
            branch(
              t(($) => $.plaza.maintenance.environment),
              <>
                {leaf(
                  "runtime",
                  t(($) => $.plaza.catalog.runtime),
                )}
                {leaf(
                  "verification",
                  t(($) => $.plaza.catalog.verification),
                )}
              </>,
            )}
        </nav>
        <section className="min-w-0 space-y-5 p-5 sm:p-6" aria-label={heading}>
          {node === "platform" && contents && <PlatformCapabilitiesPreview skills={contents.agent.skills} mcpServers={contents.agent.mcpServers} />}
          {node !== "agents-file" &&
            node !== "skills" &&
            ![
              "memory-public",
              "memory-private",
              "local-memory",
              "sync",
            ].includes(node) && (
              <h3 className="break-words text-title-sm font-semibold">
                {heading}
              </h3>
            )}
          {node === "skills" && missing}
          {node === "memory-private" && needsDirectory && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border p-3">
              <span className="text-body text-muted-foreground">{t(($) => $.plaza.binding.no_directory)}</span>
              <Button size="sm" variant="outline" onClick={() => select("workspace")}>{t(($) => $.plaza.binding.setup)}</Button>
            </div>
          )}
          {agent && node === "memory-private" && binding.data?.localRoot && (
            <WorkspaceMemoryImport key={JSON.stringify([agent.id, binding.data.runtimeId, binding.data.localRoot, binding.data.bindingKey])} options={binding.data} userId={userId} wsId={wsId} disabled={busy || dirty} />
          )}
          {agent &&
            (node === "memory-public" || node === "memory-private") && (
              <MemoryNotebook
                key={`${node}:${memoryId}:${editorEpoch}`}
                initialMemoryId={memoryId}
                onDirtyChange={handleDirty}
                onBusyChange={handleBusy}
                userId={userId}
                wsId={wsId}
                scope={{ agentId: agent.id }}
                origin={node === "memory-public" ? "public" : "personal"}
              />
            )}
          {agent &&
            (node === "sync" || node === "local-memory") && (
              <MemorySyncPanel
                userId={userId}
                wsId={wsId}
                agentId={agent.id}
                mode={node === "sync" ? "details" : "files"}
                onNavigate={select}
              />
            )}
          {agent &&
            ["workspace", "clients", "tools", "verification"].includes(node) &&
            snapshot && (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.plaza.catalog.snapshot)} ·{" "}
                {new Date(snapshot.capturedAt).toLocaleString()}
              </p>
            )}
          {node === "workspace" && manualWorkspace && (
            binding.isError ? (
              <div role="alert" className="text-body">{t(($) => $.plaza.workspace_files.access_failed)} <Button variant="ghost" onClick={() => void binding.refetch()}>{t(($) => $.plaza.retry)}</Button></div>
            ) : binding.data ? (
              <WorkspaceBindingForm key={JSON.stringify([binding.data.runtimeId, binding.data.localRoot, binding.data.bindingKey, binding.data.suggestedRoot])} options={binding.data} wsId={wsId} userId={userId} disabled={dirty || busy} />
            ) : <p role="status">{t(($) => $.plaza.loading)}</p>
          )}
          {node === "workspace" && !manualWorkspace && (
            <>
              <dl className="space-y-4">
                <Property label={t(($) => $.plaza.root)}>
                  {agent
                    ? installation?.localRoot ||
                      (typeof agent.runtime_config?.workdir === "string"
                        ? agent.runtime_config.workdir
                        : "")
                    : t(($) => $.plaza.maintenance.installer_directory)}
                </Property>
                <Property label={t(($) => $.plaza.catalog.compose)}>
                  {composeVersion}
                </Property>
              </dl>
              {agent && (
                <div className="flex flex-wrap gap-2">
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => select("clients")}
                  >
                    {t(($) => $.plaza.catalog.clients)}
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => select("verification")}
                  >
                    {t(($) => $.plaza.catalog.verification)}
                  </Button>
                </div>
              )}
              {agent && !snapshot && !operation.isPending && missing}
              <div className="divide-y divide-border">
                {repositories.map((repo, index) => (
                  <button
                    key={repo.path}
                    type="button"
                    className="flex w-full min-w-0 items-center justify-between gap-3 py-4 text-left"
                    onClick={() => select(`repo:${index}`)}
                  >
                    <span className="min-w-0">
                      <span className="block break-words text-body font-medium">
                        {repo.path}
                      </span>
                      <span className="mt-1 block text-caption text-muted-foreground">
                        {repo.status === "remote-index"
                          ? t(($) => $.plaza.catalog.remote)
                          : repo.sourceAvailable
                            ? t(($) => $.plaza.catalog.source_ready)
                            : t(($) => $.plaza.catalog.unknown)}
                      </span>
                    </span>
                    <ChevronRight className="size-4 shrink-0" />
                  </button>
                ))}
              </div>
              {listing && (
                <p className="text-body">
                  {t(($) => $.plaza.catalog.workspace_declared)}
                </p>
              )}
              {agent && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => select("agents-file")}
                >
                  {"AGENTS.md"}
                  <ChevronRight className="size-4" />
                </Button>
              )}
            </>
          )}
          {selectedRepository && (
            <>
              <dl className="space-y-4">
                <Property label={t(($) => $.plaza.catalog.source)}>
                  {selectedRepository.sourceAvailable
                    ? t(($) => $.plaza.catalog.source_ready)
                    : selectedRepository.status === "remote-index"
                      ? t(($) => $.plaza.catalog.remote)
                      : t(($) => $.plaza.catalog.unknown)}
                </Property>
                <Property label={t(($) => $.plaza.catalog.branch)}>
                  {selectedRepository.branch}
                </Property>
                <Property label={t(($) => $.plaza.catalog.commit)}>
                  {selectedRepository.commit}
                </Property>
              </dl>
              {selectedRepository.status === "remote-index" && (
                <p className="rounded-lg bg-muted/50 p-3 text-caption">
                  {t(($) => $.plaza.catalog.remote_limit)}
                </p>
              )}
              {indexedRepositories.some(({ repo }) => repo === selectedRepository) && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() =>
                    select(`index:${repositories.indexOf(selectedRepository)}`)
                  }
                >
                  {"CodeGraph"}
                  <ChevronRight className="size-4" />
                </Button>
              )}
            </>
          )}
          {selectedIndex && (
            <>
              <dl className="space-y-4">
                <Property label={t(($) => $.plaza.catalog.repositories)}>
                  {selectedIndex.path}
                </Property>
                <Property label={t(($) => $.plaza.maintenance.index_state)}>
                  {selectedIndex.index}
                </Property>
                <Property label={t(($) => $.plaza.catalog.generation)}>
                  {selectedIndex.generation}
                </Property>
                <Property label={t(($) => $.plaza.catalog.source)}>
                  {selectedIndex.service ||
                    (selectedIndex.status === "remote-index"
                      ? t(($) => $.plaza.catalog.remote)
                      : "—")}
                </Property>
                <Property label={t(($) => $.plaza.catalog.hash)}>
                  {selectedIndex.sha256}
                </Property>
              </dl>
              {selectedIndex.status === "remote-index" && (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.plaza.catalog.remote_limit)}
                </p>
              )}
            </>
          )}
          {selectedSkill && (
            <>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.plaza.catalog.declared_hint)}
              </p>
              <ul className="space-y-3">
                {releaseFiles
                  .filter((file) =>
                    file.path.startsWith(`skills/${selectedSkill}/`),
                  )
                  .map((file) => (
                    <li className="break-all text-caption" key={file.path}>
                      {file.path}
                      <code className="mt-1 block text-muted-foreground">
                        {file.sha256}
                      </code>
                    </li>
                  ))}
              </ul>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.plaza.catalog.not_run)}
              </p>
            </>
          )}
          {agent && editable && (
            <div hidden={node !== "agents-file" && !(node === "workspace" && manualWorkspace && binding.data?.localRoot)}>
              <WorkspaceFileEditor
                key={JSON.stringify([wsId, agent.id, binding.data?.runtimeId, binding.data?.localRoot, editorEpoch])}
                agentId={agent.id}
                userId={userId}
                wsId={wsId}
                onDirtyChange={handleDirty}
                onBusyChange={handleBusy}
              />
            </div>
          )}
          {node === "agents-file" && !editable && (
            <p className="text-body text-muted-foreground">
              {t(($) => $.plaza.maintenance.readonly)}
            </p>
          )}

          {node === "guidance" && (
            <p className="whitespace-pre-wrap break-words text-body">
              {contents?.agent.instructions ||
                t(($) => $.plaza.catalog.no_files)}
            </p>
          )}
          {file && (
            <dl className="space-y-4">
              <Property label={t(($) => $.plaza.catalog.files)}>
                {file.path}
              </Property>
              <Property label={t(($) => $.plaza.catalog.hash)}>
                {file.sha256}
              </Property>
            </dl>
          )}
          {node === "clients" &&
            (agent ? (
              snapshot?.clients.length ? (
                <ul className="space-y-2 text-body">
                  {snapshot.clients.map((name) => (
                    <li key={name}>{name}</li>
                  ))}
                </ul>
              ) : (
                missing
              )
            ) : (
              <p className="text-body">
                {contents?.requirements.providers.join(", ") || "—"}
              </p>
            ))}
          {node === "tools" && (
            <>
              <span className="rounded-sm bg-muted px-2 py-1 text-caption">
                {t(($) => $.plaza.maintenance.readonly)}
              </span>
              <dl className="space-y-4">
                <Property label="workspace-compose">
                  {composeVersion}
                </Property>
              </dl>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.plaza.maintenance.tools_hint)}
              </p>
            </>
          )}
          {node === "runtime" && (
            <dl className="space-y-4">
              <Property label={t(($) => $.plaza.catalog.node)}>
                {contents ? `≥ ${contents.requirements.nodeMajor}` : "—"}
              </Property>
              <Property label={t(($) => $.plaza.catalog.providers)}>
                {contents?.requirements.providers.join(", ")}
              </Property>
              <Property label={t(($) => $.plaza.catalog.platforms)}>
                {contents?.requirements.platforms.join(", ")}
              </Property>
            </dl>
          )}
          {node === "verification" && (
            <>
              <dl className="space-y-4">
                <Property label={t(($) => $.plaza.catalog.compose)}>
                  {composeVersion}
                </Property>
                <Property label={t(($) => $.plaza.catalog.version)}>
                  {agent ? installation?.version : listing?.version}
                </Property>
                <Property label={t(($) => $.plaza.catalog.hash)}>
                  {agent ? installation?.packageSha256 : contents?.sha256}
                </Property>
              </dl>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.plaza.catalog.not_run)}
              </p>
              {agent &&
                (snapshot ? (
                  <ul className="divide-y divide-border">
                    {snapshot.checks.map((check) => (
                      <li
                        key={check.name}
                        className="flex justify-between gap-3 py-2 text-caption"
                      >
                        <span className="break-words">{check.name}</span>
                        <span>{check.status}</span>
                      </li>
                    ))}
                  </ul>
                ) : (
                  missing
                ))}
            </>
          )}
          {(capabilities.isFetching || operation.isFetching) && (
            <p role="status" className="text-caption text-muted-foreground">
              {t(($) => $.plaza.loading)}
            </p>
          )}
        </section>
      </div>
      {agent && node !== "sync" && !needsDirectory && (
        <MemorySyncPanel
          userId={userId}
          wsId={wsId}
          agentId={agent.id}
          onNavigate={select}
        />
      )}
      {busy && (
        <p role="status" className="text-caption text-muted-foreground">
          {t(($) => $.plaza.maintenance.file_busy)}
        </p>
      )}
      <AlertDialog
        open={!!pending}
        onOpenChange={(open) => {
          if (!open) setPending(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.plaza.maintenance.unsaved_title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.plaza.maintenance.unsaved_hint)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <Button variant="outline" onClick={() => setPending(null)}>
              {t(($) => $.plaza.maintenance.keep_editing)}
            </Button>
            <Button
              variant="destructive"
              disabled={busy}
              onClick={() => {
                if (!pending) return;
                setEditorEpoch((value) => value + 1);
                setPending(null);
                setDirty(false);
                onDirtyChange?.(false);
                setNode(pending.node);
                setMemoryId(pending.memoryId);
              }}
            >
              {t(($) => $.plaza.maintenance.discard)}
            </Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

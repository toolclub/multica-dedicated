"use client";

import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, RefreshCw, Loader2, ArrowLeft, AlertCircle } from "@multica/ui/icons";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { useAuthStore } from "@multica/core/auth";
import { createSafeId } from "@multica/core/utils";
import {
  agentListOptions,
  memberListOptions,
} from "@multica/core/workspace/queries";
import { projectListOptions } from "@multica/core/projects/queries";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import {
  plazaApi,
  publicationMemoryOptions,
  agentMemoryKeys,
  isWorkspaceExperienceFile,
  plazaKeys,
  plazaOperationsOptions,
  workspaceFileOptions,
  plazaInstallationsOptions,
  plazaCapabilitiesOptions,
  plazaRolesOptions,
  type PlazaInstallation,
  plazaOperationOptions,
  operationNavigationItems,
  productLines,
  operationAction,
  selectionError,
  normalizePlazaRole,
  plazaLocation,
  suggestAgentName,
  type CapabilityPackage,
  type GitLabIdentity,
  type PlazaListing,
  type PlazaOperation,
  type PlazaSelection,
  type ProductLine,
} from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { PlazaRuntimePicker } from "./plaza-runtime-picker";
import { ModelDropdown } from "../../agents/components/model-dropdown";
import { useT } from "../../i18n";
import { AppLink, useNavigation } from "../../navigation";
import { OperationWorkbench } from "./operation-workbench";
import { BootstrapManager } from "./bootstrap-manager";
import { PublicationMemoryPicker } from "./publication-memory-picker";
import { MemoryNotebook } from "./memory-notebook";
import { OperationStatusLabel, RuntimeRecords } from "./runtime-records";
import { PlazaCatalog } from "./plaza-catalog";
import { PackageFilePreview } from "./package-file-preview";
import { PlatformCapabilitiesPreview } from "./platform-capabilities-preview";
import { PlazaRolePicker } from "./plaza-role";

const selectClass =
  "h-9 w-full rounded-md border border-input bg-background px-3 text-body disabled:opacity-50";
const panelClass = "rounded-xl border border-border bg-background p-5";

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="flex min-w-0 flex-col gap-1.5 text-body">
      <span className="font-medium">{label}</span>
      {children}
    </label>
  );
}
function FormSection({
  title,
  hint,
  children,
}: {
  title: string;
  hint?: string;
  children: ReactNode;
}) {
  return (
    <section
      aria-label={title}
      className="min-w-0 space-y-4 rounded-xl border border-border bg-background p-4 sm:p-5"
    >
      <div className="flex flex-wrap items-center gap-2">
        <h4 className="text-body font-semibold">{title}</h4>
        {hint && (
          <span className="rounded-sm bg-muted px-2 py-0.5 text-caption text-muted-foreground">
            {hint}
          </span>
        )}
      </div>
      {children}
    </section>
  );
}
function Notice({ children }: { children: ReactNode }) {
  return (
    <p className="rounded-lg bg-muted px-3 py-2 text-caption text-muted-foreground">
      {children}
    </p>
  );
}
function ErrorNotice({ error }: { error: unknown }) {
  const { t } = useT("agents");
  if (!error) return null;
  const code = error instanceof Error ? error.message : "operation_failed";
  return (
    <div
      role="alert"
      className="flex items-start gap-2 rounded-lg border border-destructive/30 p-3 text-body text-destructive"
    >
      <AlertCircle className="mt-0.5 size-4 shrink-0" />
      <span>
        {code === "memory_selection_changed" || code === "memory_export_limit"
          ? t(($) => $.plaza.publish_form[code])
          : code === "memory_limit_exceeded" || code === "memory_storage_budget_exceeded"
          ? t(($) => $.plaza.publish_form.publication_budget)
          : code === "platform_skill_conflict" || code === "platform_mcp_conflict" ||
            code === "execution_failed_before_receipt" || code === "execution_cancelled_before_receipt" ||
            code === "execution_ended_without_receipt"
          ? t(($) => $.plaza.platform[code])
          : <>{t(($) => $.plaza.failed)} {t(($) => $.plaza.error_code, { code })}</>}
      </span>
    </div>
  );
}

// Password values stay in the DOM only, never in query keys, mutation variables or persisted drafts.
function GitLabFields({
  tokenRef,
  server,
  user,
  onServer,
  onUser,
}: {
  tokenRef: React.RefObject<HTMLInputElement | null>;
  server: string;
  user: string;
  onServer: (v: string) => void;
  onUser: (v: string) => void;
}) {
  const { t } = useT("agents");
  return (
    <fieldset className="space-y-3 rounded-lg border border-border p-4">
      <legend className="px-1 text-body font-medium">
        {t(($) => $.plaza.gitlab)}
      </legend>
      <p className="text-caption text-muted-foreground">
        {t(($) => $.plaza.gitlab_hint)}
      </p>
      <div className="grid gap-3 md:grid-cols-2">
        <Field label={t(($) => $.plaza.server)}>
          <Input
            autoComplete="off"
            value={server}
            onChange={(e) => onServer(e.target.value)}
          />
        </Field>
        <Field label={t(($) => $.plaza.user)}>
          <Input
            autoComplete="off"
            value={user}
            onChange={(e) => onUser(e.target.value)}
          />
        </Field>
      </div>
      <Field label={t(($) => $.plaza.token)}>
        <Input
          ref={tokenRef}
          type="password"
          autoComplete="new-password"
          placeholder={t(($) => $.plaza.token_hint)}
        />
      </Field>
    </fieldset>
  );
}

function readIdentity(
  server: string,
  user: string,
  tokenRef: React.RefObject<HTMLInputElement | null>,
): GitLabIdentity | undefined {
  const token = tokenRef.current?.value ?? "";
  if (!server.trim() && !user.trim() && !token) return undefined;
  return { server: server.trim(), user: user.trim(), token };
}
function clearToken(tokenRef: React.RefObject<HTMLInputElement | null>) {
  if (tokenRef.current) tokenRef.current.value = "";
}

export function AgentPlazaPage() {
  const wsId = useWorkspaceId();
  // Remount on workspace changes so local paths, private previews and credentials do not cross accounts/workspaces.
  const userId = useAuthStore((s) => s.user?.id ?? "");
  return (
    <PlazaWorkspace key={`${wsId}:${userId}`} wsId={wsId} userId={userId} />
  );
}

function PlazaWorkspace({ wsId, userId }: { wsId: string; userId: string }) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const operations = useQuery(plazaOperationsOptions(userId, wsId));
  const runtimes = useQuery(runtimeListOptions(wsId, "me"));
  const installations = useQuery(plazaInstallationsOptions(userId, wsId));
  const [updateAgentId, setUpdateAgentId] = useState("");
  const [publicationDirty, setPublicationDirty] = useState(false);
  const [publicationBusy, setPublicationBusy] = useState(false);
  const [mode, setMode] = useState<"browse" | "export" | "install">("browse");
  const [listing, setListing] = useState<PlazaListing | null>(null);
  const navigation = useNavigation();
  const publicMemoryId = navigation.searchParams.get("memory") ?? "";
  const urlOperation = navigation.searchParams.get("operation") ?? "";
  const urlSession = navigation.searchParams.get("session") ?? "";
  const [operationId, setOperationState] = useState(urlOperation);
  const [selectedSessionId, setSelectedSession] = useState(urlSession);
  useEffect(() => {
    setOperationState(urlOperation);
    setSelectedSession(urlSession);
  }, [urlOperation, urlSession]);
  function setOperationId(id: string) {
    setOperationState(id);
    setSelectedSession("");
    navigation.replace(
      plazaLocation(navigation.pathname, navigation.searchParams, id),
    );
  }
  function selectSession(id: string) {
    setSelectedSession(id);
    navigation.replace(
      plazaLocation(
        navigation.pathname,
        navigation.searchParams,
        operationId,
        id,
      ),
    );
  }
  const [withdrawId, setWithdrawId] = useState("");
  const withdraw = useMutation({
    mutationFn: (id: string) => plazaApi.withdraw(id, wsId),
    onSuccess: async () => {
      setWithdrawId("");
      await client.invalidateQueries({
        queryKey: plazaKeys.listings(userId, wsId),
      });
    },
  });
  const active = useQuery({
    ...plazaOperationOptions(userId, operationId, wsId),
    placeholderData: () =>
      operations.data?.items.find(
        (op) => op.id === operationId && op.workspaceId === wsId,
      ),
  });
  const navigationOperations = operationNavigationItems(
    (operations.data?.items ?? []).filter((op) => op.workspaceId === wsId),
    active.data,
  );
  useEffect(() => {
    if (active.data?.state === "completed")
      void client.invalidateQueries({
        queryKey: plazaKeys.installations(userId, wsId),
      });
  }, [active.data?.state, client, userId, wsId]);
  function started(op: PlazaOperation) {
    client.setQueryData(plazaKeys.operation(userId, op.id, wsId), op);
    void client.invalidateQueries({
      queryKey: plazaKeys.operations(userId, wsId),
    });
    setMode("browse");
    setOperationId(op.id);
  }
  const [section, setSection] = useState<
    "discover" | "operations" | "manage" | "installed"
  >("discover");
  return (
    <main className="h-full overflow-y-auto">
      <div className="mx-auto flex max-w-6xl flex-col gap-6 p-6">
        <header className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <h1 className="text-title-lg font-semibold">
              {t(($) => $.plaza.title)}
            </h1>
          </div>
          <div className="flex gap-2">
            <Button
              variant="outline"
              onClick={() => {
                void client.invalidateQueries({
                  queryKey: plazaKeys.listings(userId, wsId),
                });
                void operations.refetch();
                void installations.refetch();
                if (operationId) void active.refetch();
              }}
              aria-label={t(($) => $.plaza.refresh)}
            >
              <RefreshCw className="size-4" />
            </Button>
            <Button
              disabled={publicationDirty || publicationBusy}
              onClick={() => {
                setMode("export");
                setOperationId("");
                setListing(null);
                setUpdateAgentId("");
              }}
            >
              <Plus className="size-4" />
              {t(($) => $.plaza.publish)}
            </Button>
          </div>
        </header>
        <nav
          className="flex flex-wrap gap-1 border-b pb-3"
          aria-label={t(($) => $.plaza.title)}
        >
          <Button
            disabled={publicationDirty || publicationBusy}
            variant={section === "discover" ? "secondary" : "ghost"}
            onClick={() => {
              setSection("discover");
              setMode("browse");
              setOperationId("");
            }}
          >
            {t(($) => $.plaza.catalog.discover)}
          </Button>
          <Button
            disabled={publicationDirty || publicationBusy}
            variant={section === "installed" ? "secondary" : "ghost"}
            onClick={() => {
              setSection("installed");
              setMode("browse");
              setOperationId("");
            }}
          >
            {t(($) => $.plaza.lifecycle.installation_records)}
          </Button>
          <Button
            disabled={publicationDirty || publicationBusy}
            variant={section === "operations" ? "secondary" : "ghost"}
            onClick={() => {
              setSection("operations");
              setMode("browse");
              setOperationId("");
            }}
          >
            {t(($) => $.plaza.catalog.operations)}
          </Button>
          <Button
            disabled={publicationDirty || publicationBusy}
            variant={section === "manage" ? "secondary" : "ghost"}
            onClick={() => {
              setSection("manage");
              setMode("browse");
              setOperationId("");
            }}
          >
            {t(($) => $.plaza.catalog.manage)}
          </Button>
        </nav>
        {section === "manage" && (
          <BootstrapManager wsId={wsId} userId={userId} />
        )}
        {section === "installed" && !operationId && mode === "browse" && (
          installations.isError ? (
            <div className="flex flex-wrap items-center gap-2">
              <p role="alert" className="text-body text-destructive">
                {t(($) => $.plaza.records.installations_load_failed)}
              </p>
              <Button
                variant="outline"
                disabled={installations.isFetching}
                aria-busy={installations.isFetching}
                onClick={() => void installations.refetch()}
              >
                {installations.isFetching && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />}
                {t(($) => $.plaza.retry)}
              </Button>
            </div>
          ) : installations.isPending ? (
            <p role="status">{t(($) => $.plaza.loading)}</p>
          ) : (
            <RuntimeRecords
              mode="installed"
              userId={userId}
              wsId={wsId}
              installations={installations.data.items}
              runtimes={runtimes.data ?? []}
              operations={navigationOperations}
              onOperation={setOperationId}
            />
          )
        )}
        {mode !== "browse" && (
          <section className={panelClass}>
            <div className="mb-5 flex items-center gap-3">
              <Button variant="ghost" onClick={() => setMode("browse")}>
                <ArrowLeft className="size-4" />
                {t(($) => $.plaza.back)}
              </Button>
              <h2 className="text-title-sm font-semibold">
                {mode === "export" ? t(($) => $.plaza.publish) : listing?.name}
              </h2>
            </div>
            <SelectionForm
              key={`${mode}:${listing?.id}:${updateAgentId}`}
              wsId={wsId}
              userId={userId}
              kind={mode}
              listing={listing}
              installations={(installations.data?.items ?? []).filter(
                (item) => item.workspaceId === wsId,
              )}
              updateAgentId={updateAgentId}
              onStarted={started}
            />
          </section>
        )}
        {operationId && (
          <section className={panelClass}>
            <div className="mb-4 flex justify-between">
              <h2 className="text-title-sm font-semibold">
                {active.data?.selection.name ?? t(($) => $.plaza.operations)}
              </h2>
              <Button variant="ghost" onClick={() => setOperationId("")}>
                {t(($) => $.plaza.close)}
              </Button>
            </div>
            {active.isPending && <p>{t(($) => $.plaza.loading)}</p>}
            <ErrorNotice error={active.error} />
            {active.data && (
              <OperationWorkbench
                operation={active.data}
                operations={navigationOperations}
                userId={userId}
                runtimes={runtimes.data ?? []}
                selectedSessionId={selectedSessionId}
                onOperation={setOperationId}
                onSession={selectSession}
              />
            )}
            {active.data && (
              <OperationPanel
                key={active.data.id}
                operation={active.data}
                userId={userId}
                onRetryStarted={() => selectSession("")}
              />
            )}
          </section>
        )}
        {mode === "browse" &&
          !operationId &&
          section === "discover" &&
          publicMemoryId && (
            <section className={panelClass}>
              <Button
                variant="ghost"
                disabled={publicationDirty || publicationBusy}
                onClick={() => {
                  const params = new URLSearchParams(navigation.searchParams);
                  params.delete("memory");
                  navigation.replace(
                    `${navigation.pathname}${params.size ? `?${params}` : ""}`,
                  );
                }}
              >
                <ArrowLeft className="size-4" />
                {t(($) => $.plaza.catalog.back)}
              </Button>
              <MemoryNotebook
                onDirtyChange={setPublicationDirty}
                onBusyChange={setPublicationBusy}
                userId={userId}
                wsId={wsId}
                scope={{ listingId: publicMemoryId }}
                origin="public"
              />
            </section>
          )}
        {mode === "browse" &&
          !operationId &&
          section === "discover" &&
          !publicMemoryId && (
            <PlazaCatalog
              onDirtyChange={setPublicationDirty}
              onBusyChange={setPublicationBusy}
              wsId={wsId}
              userId={userId}
              installations={installations.data?.items ?? []}
              onInstall={(item, agentId) => {
                setListing(item);
                setUpdateAgentId(agentId ?? "");
                setMode("install");
                setOperationId("");
              }}
              onPublish={(item) => {
                setListing(item);
                setMode("export");
                setOperationId("");
              }}
              onWithdraw={(item) => setWithdrawId(item.id)}
            />
          )}
        {withdrawId && (
          <section className="space-y-3 rounded-xl border p-5">
            <p>{t(($) => $.plaza.withdraw_confirm)}</p>
            <Button
              variant="destructive"
              disabled={withdraw.isPending}
              onClick={() => withdraw.mutate(withdrawId)}
            >
              {t(($) => $.plaza.withdraw)}
            </Button>
            <Button variant="ghost" onClick={() => setWithdrawId("")}>
              {t(($) => $.plaza.close)}
            </Button>
            <ErrorNotice error={withdraw.error} />
          </section>
        )}
        {!operationId && section === "operations" && (
          <>
            <ErrorNotice error={operations.error} />
            {operations.isPending ? (
              <p role="status">{t(($) => $.plaza.loading)}</p>
            ) : (
              <RuntimeRecords
                key="operations"
                mode="operations"
                installations={installations.data?.items ?? []}
                operations={navigationOperations}
                runtimes={runtimes.data ?? []}
                userId={userId}
                wsId={wsId}
                onOperation={setOperationId}
              />
            )}
          </>
        )}
      </div>
    </main>
  );
}

function SelectionForm({
  wsId,
  userId,
  kind,
  listing,
  installations,
  updateAgentId,
  onStarted,
}: {
  wsId: string;
  userId: string;
  kind: "export" | "install";
  listing: PlazaListing | null;
  installations: PlazaInstallation[];
  updateAgentId: string;
  onStarted: (op: PlazaOperation) => void;
}) {
  const { t } = useT("agents");
  const agentsQuery = useQuery(agentListOptions(wsId));
  const capabilities = useQuery({
    ...plazaCapabilitiesOptions(userId, wsId, listing?.id ?? "", listing?.releaseId ?? ""),
    enabled: kind === "install" && !!listing?.releaseId,
  });
  const runtimesQuery = useQuery(runtimeListOptions(wsId, "me"));
  const members = useQuery(memberListOptions(wsId));
  const projects = useQuery(projectListOptions(wsId));
  const canChooseRole = kind === "export" && !listing;
  const roleOptions = useQuery({
    ...plazaRolesOptions(userId, wsId),
    enabled: !!userId && !!wsId && canChooseRole,
  });
  const matchingInstallations = installations.filter(
    (item) => item.listingId === listing?.id && item.workspaceId === wsId,
  );
  const initialInstallation = matchingInstallations.find(
    (item) => item.agentId === updateAgentId,
  );
  const [form, setForm] = useState<PlazaSelection>(() => ({
    workspaceId: wsId,
    listingId: kind === "export" ? listing?.id : undefined,
    targetAgentId: initialInstallation?.agentId,
    runtimeId: initialInstallation?.runtimeId ?? "",
    sourceAgentId: "",
    localRoot: initialInstallation?.localRoot ?? "",
    name: initialInstallation?.name ?? listing?.name ?? "",
    role: kind === "export" && listing
      ? ""
      : normalizePlazaRole(listing?.role ?? ""),
    productLine: productLines.includes(listing?.productLine as ProductLine)
      ? (listing!.productLine as ProductLine)
      : "",
    installMode: initialInstallation ? "existing" : "auto",
    personalSkills: true,
    ruleExtensions: true,
    memoryMode: "none",
    requestKey: createSafeId(),
  }));
  const [exportRootEdited, setExportRootEdited] = useState(false);
  const sourceBinding = useQuery(workspaceFileOptions(userId, wsId, kind === "export" ? form.sourceAgentId ?? "" : ""));
  const matchingSource = sourceBinding.data?.agentId === form.sourceAgentId && sourceBinding.data?.runtimeId === form.runtimeId;
  const localRoot = kind === "export" && !exportRootEdited && matchingSource
    ? sourceBinding.data?.localRoot || sourceBinding.data?.suggestedRoot || ""
    : form.localRoot;
  const newDraft = useRef<PlazaSelection>(
    initialInstallation
      ? {
          ...form,
          targetAgentId: undefined,
          runtimeId: "",
          localRoot: "",
          name: listing?.name ?? "",
          installMode: "auto",
          projectId: undefined,
          model: "",
        }
      : form,
  );
  const updateDraft = useRef<PlazaSelection | null>(
    initialInstallation ? form : null,
  );
  const [server, setServer] = useState("");
  const [user, setUser] = useState("");
  const tokenRef = useRef<HTMLInputElement>(null);
  const [validation, setValidation] = useState<string | null>(null);
  const runtimeList = (runtimesQuery.data ?? []).filter(
    (r) => r.owner_id === userId && r.runtime_mode === "local",
  );
  const ownedAgents = (agentsQuery.data ?? []).filter(
    (a) => a.owner_id === userId && a.workspace_id === wsId && !a.archived_at,
  );
  const helpers = ownedAgents.filter((a) => a.runtime_id === form.runtimeId);
  const runtime = runtimeList.find((r) => r.id === form.runtimeId);
  const change = <K extends keyof PlazaSelection>(
    key: K,
    value: PlazaSelection[K],
  ) =>
    setForm((current) => ({
      ...current,
      [key]: value,
      requestKey: createSafeId(),
    }));
  function selectInstallation(existing: PlazaInstallation) {
    setForm((current) => ({
      ...current,
      targetAgentId: existing.agentId,
      runtimeId: existing.runtimeId,
      localRoot: existing.localRoot,
      name: existing.name,
      installMode: "existing",
      helperAgentId: "",
      model: "",
      projectId: undefined,
      requestKey: createSafeId(),
    }));
  }
  function selectIntent(update: boolean) {
    if (update === !!form.targetAgentId) return;
    setValidation(null);
    submit.reset();
    if (update) {
      newDraft.current = form;
      if (updateDraft.current) {
        setForm({ ...updateDraft.current, requestKey: createSafeId() });
      } else if (matchingInstallations[0]) {
        selectInstallation(matchingInstallations[0]);
      }
    } else {
      updateDraft.current = form;
      setForm({ ...newDraft.current, requestKey: createSafeId() });
    }
  }
  const submit = useMutation({
    mutationFn: async (input: PlazaSelection) => {
      const identity =
        kind === "install" ? readIdentity(server, user, tokenRef) : undefined;
      clearToken(tokenRef);
      return kind === "export"
        ? plazaApi.prepare(input)
        : plazaApi.install(listing!.id, input, identity);
    },
    onSuccess: onStarted,
  });
  function start() {
    const input = {
      ...form,
      localRoot,
      helperAgentId: kind === "install" ? "" : form.helperAgentId,
      name:
        kind === "install" && !form.targetAgentId && form.name === listing?.name
          ? suggestAgentName(
              form.name,
              (agentsQuery.data ?? []).map((a) => a.name),
            )
          : form.name.trim(),
    };
    const error = selectionError(
      input,
      kind,
      kind === "install" ? readIdentity(server, user, tokenRef) : undefined,
    );
    setValidation(error);
    if (!error) submit.mutate(input);
  }
  return (
    <div className="space-y-5">
      {kind === "install" && matchingInstallations.length > 0 && (
        <FormSection title={t(($) => $.plaza.install_intent)}>
          <div
            role="group"
            aria-label={t(($) => $.plaza.install_intent)}
            className="flex flex-wrap gap-2"
          >
            <Button
              type="button"
              variant={!form.targetAgentId ? "brand" : "outline"}
              aria-pressed={!form.targetAgentId}
              disabled={submit.isPending}
              onClick={() => selectIntent(false)}
            >
              {t(($) => $.plaza.new_install)}
            </Button>
            <Button
              type="button"
              variant={form.targetAgentId ? "brand" : "outline"}
              aria-pressed={!!form.targetAgentId}
              disabled={submit.isPending}
              onClick={() => selectIntent(true)}
            >
              {t(($) => $.plaza.update_install)}
            </Button>
          </div>
          {form.targetAgentId ? (
            <>
              <Field label={t(($) => $.plaza.update_target)}>
                <select
                  className={selectClass}
                  value={form.targetAgentId}
                  disabled={submit.isPending}
                  onChange={(e) => {
                    const existing = matchingInstallations.find(
                      (i) => i.agentId === e.target.value,
                    );
                    if (existing) selectInstallation(existing);
                  }}
                >
                  {matchingInstallations.map((i) => (
                    <option key={i.agentId} value={i.agentId}>
                      {t(($) => $.plaza.installed_version, {
                        name: i.name,
                        version: i.version,
                      })}
                    </option>
                  ))}
                </select>
              </Field>
              <p className="text-caption font-medium">
                {t(($) => $.plaza.update_release, { version: listing?.version })}
              </p>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.plaza.update_hint)}
              </p>
              <ul className="list-disc space-y-1 pl-4 text-caption text-muted-foreground">
                <li>{t(($) => $.plaza.update_scope_hint)}</li>
                <li>{t(($) => $.plaza.update_files_hint)}</li>
              </ul>
            </>
          ) : (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.plaza.new_install_hint)}
            </p>
          )}
        </FormSection>
      )}
      <FormSection
        title={
          kind === "export"
            ? t(($) => $.plaza.publish_form.source_environment)
            : t(($) => $.plaza.publish_form.install_environment)
        }
      >
        <div className="grid gap-4 md:grid-cols-2">
          {kind === "export" && (
            <Field label={t(($) => $.plaza.source_agent)}>
              <select
                className={selectClass}
                value={form.sourceAgentId}
                onChange={(e) => {
                  setExportRootEdited(false);
                  const source = ownedAgents.find(
                    (a) => a.id === e.target.value,
                  );
                  setForm((current) => ({
                    ...current,
                    sourceAgentId: source?.id ?? "",
                    memoryEntries: undefined,
                    memoryMode: "none",
                    localRoot: "",
                    runtimeId: source?.runtime_id ?? "",
                    name: source?.name ?? "",
                    helperAgentId: "",
                    requestKey: createSafeId(),
                  }));
                }}
              >
                <option value="">{t(($) => $.plaza.choose_agent)}</option>
                {ownedAgents.map((a) => (
                  <option key={a.id} value={a.id}>
                    {a.name}
                  </option>
                ))}
              </select>
            </Field>
          )}
          <Field label={t(($) => $.plaza.name)}>
            <Input
              maxLength={64}
              value={form.name}
              disabled={!!form.targetAgentId}
              onChange={(e) => change("name", e.target.value)}
              onBlur={() => {
                if (
                  kind === "install" &&
                  !form.targetAgentId &&
                  form.name === listing?.name
                )
                  change(
                    "name",
                    suggestAgentName(
                      form.name,
                      (agentsQuery.data ?? []).map((a) => a.name),
                    ),
                  );
              }}
            />
          </Field>
          {canChooseRole && (
            <PlazaRolePicker
              value={form.role ?? "development"}
              roles={roleOptions.data ?? []}
              onChange={(value) => change("role", value)}
              disabled={submit.isPending}
            />
          )}
          {kind === "install" && !form.targetAgentId && (
            <Field label={t(($) => $.plaza.mode)}>
              <select
                className={selectClass}
                value={form.installMode}
                disabled={!!form.targetAgentId}
                onChange={(e) =>
                  change(
                    "installMode",
                    e.target.value as PlazaSelection["installMode"],
                  )
                }
              >
                <option value="auto">{t(($) => $.plaza.mode_auto)}</option>
                <option value="new">{t(($) => $.plaza.mode_new)}</option>
                <option value="existing">
                  {t(($) => $.plaza.mode_existing)}
                </option>
              </select>
            </Field>
          )}
        </div>
        <PlazaRuntimePicker
          installation={kind === "install"}
          runtimes={runtimeList}
          runtimesLoading={runtimesQuery.isPending}
          members={members.data ?? []}
          currentUserId={userId}
          selectedRuntimeId={form.runtimeId}
          onSelect={(id) => {
            if (kind === "export" && id !== form.runtimeId) setExportRootEdited(false);
            setForm((current) => ({
              ...current,
              runtimeId: id,
              localRoot: kind === "export" && current.runtimeId !== id ? "" : current.localRoot,
              helperAgentId: "",
              model: "",
              requestKey: createSafeId(),
            }));
          }}
          disabled={submit.isPending || !!form.targetAgentId}
        />
        <p className="text-caption text-muted-foreground">
          {t(($) => $.plaza.runtime_hint)}
        </p>
        <div className="grid gap-4 md:grid-cols-2">
          {kind === "export" && (
            <details className="col-span-full rounded-lg bg-muted/30 p-3">
              <summary className="cursor-pointer text-caption font-medium">
                {t(($) => $.plaza.publish_form.advanced)}
              </summary>
              <div className="mt-3 space-y-3">
                <Field label={t(($) => $.plaza.helper)}>
                  <select
                    className={selectClass}
                    value={form.helperAgentId ?? ""}
                    onChange={(e) => change("helperAgentId", e.target.value)}
                  >
                    <option value="">{t(($) => $.plaza.default_helper)}</option>
                    {helpers.map((a) => (
                      <option key={a.id} value={a.id}>
                        {a.name}
                      </option>
                    ))}
                  </select>
                </Field>
                <p className="text-caption text-muted-foreground">
                  {!form.helperAgentId && (
                    <>
                      <span className="mr-2 rounded-sm bg-muted px-1.5 py-0.5 font-medium">
                        {t(($) => $.plaza.system_badge)}
                      </span>
                      {t(($) => $.plaza.system_helper_hint)}{" "}
                    </>
                  )}
                  {t(($) => $.plaza.helper_hint)}
                </p>
              </div>
            </details>
          )}
          {kind === "install" && !form.targetAgentId && (
            <Field label={t(($) => $.plaza.project)}>
              <select
                className={selectClass}
                value={form.projectId ?? ""}
                onChange={(e) => change("projectId", e.target.value)}
              >
                <option value="">{t(($) => $.plaza.no_project)}</option>
                {projects.data?.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.title}
                  </option>
                ))}
              </select>
            </Field>
          )}
        </div>
        <Field label={t(($) => $.plaza.root)}>
          <Input
            value={localRoot}
            disabled={!!form.targetAgentId}
            onChange={(e) => {
              setExportRootEdited(true);
              change("localRoot", e.target.value);
            }}
            autoComplete="off"
          />
        </Field>
        <p className="text-caption text-muted-foreground">
          {t(($) => $.plaza.root_hint)}
        </p>
        {kind === "install" &&
          !form.targetAgentId &&
          form.installMode === "existing" && (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.plaza.reuse_directory_hint)}
            </p>
          )}
      </FormSection>
      {kind === "install" && (
        <>
          {capabilities.data && <PlatformCapabilitiesPreview skills={capabilities.data.agent.skills} mcpServers={capabilities.data.agent.mcpServers} />}
          {!form.targetAgentId && (
            <Field label={t(($) => $.plaza.model)}>
              <ModelDropdown
                runtimeId={form.runtimeId || null}
                runtimeOnline={runtime?.status === "online"}
                value={form.model ?? ""}
                onChange={(value) => change("model", value)}
                disabled={submit.isPending}
              />
            </Field>
          )}
          <GitLabFields
            tokenRef={tokenRef}
            server={server}
            user={user}
            onServer={setServer}
            onUser={setUser}
          />
        </>
      )}
      {kind === "export" && (
        <FormSection title={t(($) => $.plaza.publish_form.share_contents)}>
          <div className="flex flex-col gap-3">
            {(
              [
                ["personalSkills", "personal_skills"],
                ["ruleExtensions", "rule_extensions"],
              ] as const
            ).map(([field, key]) => (
              <label key={field} className="flex items-center gap-2 text-body">
                <Checkbox
                  checked={form[field]}
                  onCheckedChange={checked => change(field, checked)}
                />
                {t(($) => $.plaza[key])}
              </label>
            ))}
            <label className="flex items-center gap-2 text-body">
              <Checkbox
                checked={form.memoryMode === "entries"}
                onCheckedChange={checked =>
                  change("memoryMode", checked ? "entries" : "none")
                }
              />
              {t(($) => $.plaza.memory)}
            </label>
          </div>
          <p className="text-caption text-muted-foreground">{t(($) => $.plaza.memory_scope_hint)}</p>
          {form.sourceAgentId && <PublicationMemoryPicker key={form.sourceAgentId} wsId={wsId} userId={userId} agentId={form.sourceAgentId}
            selected={form.memoryEntries} republish={!!listing} onChange={value => change("memoryEntries", value)} />}
          <Notice>{t(($) => $.plaza.privacy)}</Notice>
        </FormSection>
      )}
      {kind === "install" && (
        <>
          <Notice>{t(($) => $.plaza.memory_manager.install_impact)}</Notice>
          <Notice>{t(($) => $.plaza.full_access)}</Notice>
        </>
      )}
      {validation && (
        <p role="alert" className="text-body text-destructive">
          {t(($) => $.plaza.errors[validation as keyof typeof $.plaza.errors])}
        </p>
      )}
      <ErrorNotice
        error={submit.error ?? runtimesQuery.error ?? agentsQuery.error}
      />
      {(runtimesQuery.isPending ||
        !runtime ||
        runtime.status !== "online" ||
        runtimesQuery.error) && (
        <div className="flex items-center gap-2">
          <p role="status" className="text-caption text-muted-foreground">
            {runtimesQuery.isPending
              ? t(($) => $.plaza.runtime_loading)
              : runtimesQuery.error
                ? t(($) => $.plaza.runtime_permission)
                : !runtime
                  ? t(($) => $.plaza.runtime_missing)
                  : t(($) => $.plaza.runtime_offline)}
          </p>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => void runtimesQuery.refetch()}
          >
            {t(($) => $.plaza.refresh)}
          </Button>
        </div>
      )}
      <Button
        disabled={submit.isPending || !runtime || runtime.status !== "online"}
        onClick={start}
      >
        {submit.isPending && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />}
        {submit.isPending
          ? t(($) => $.plaza.request_pending)
          : kind === "export"
            ? t(($) => $.plaza.begin_export)
            : form.targetAgentId
              ? t(($) => $.plaza.begin_update)
              : t(($) => $.plaza.begin_install)}
      </Button>
    </div>
  );
}

function OperationPanel({
  operation: op,
  userId,
  onRetryStarted,
}: {
  operation: PlazaOperation;
  userId: string;
  onRetryStarted: () => void;
}) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const paths = useWorkspacePaths();
  const [name, setName] = useState(op.selection.name);
  const [server, setServer] = useState("");
  const [user, setUser] = useState("");
  const tokenRef = useRef<HTMLInputElement>(null);
  const [validation, setValidation] = useState<string | null>(null);
  const action = operationAction(op.state);
  const mutation = useMutation({
    mutationFn: async (type: "retry" | "register" | "cancel") => {
      if (type === "retry") {
        const identity = readIdentity(server, user, tokenRef);
        clearToken(tokenRef);
        return plazaApi.retry(op.id, identity, op.workspaceId);
      }
      if (type === "register")
        return plazaApi.register(op.id, name.trim(), op.workspaceId);
      return plazaApi.cancel(op.id, op.workspaceId);
    },
    onSuccess: async (next, type) => {
      if (type === "retry") onRetryStarted();
      client.setQueryData(
        plazaKeys.operation(userId, next.id, op.workspaceId),
        next,
      );
      await Promise.all([
        client.invalidateQueries({
          queryKey: plazaKeys.operations(userId, op.workspaceId),
        }),
        client.invalidateQueries({
          queryKey: plazaKeys.installations(userId, op.workspaceId),
        }),
      ]);
    },
  });
  function retry() {
    const identity = readIdentity(server, user, tokenRef);
    if (identity && (!identity.server || !identity.user || !identity.token)) {
      setValidation(t(($) => $.plaza.errors.gitlab_identity_incomplete));
      return;
    }
    setValidation(null);
    mutation.mutate("retry");
  }
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-3">
        <span className="rounded-full bg-muted px-3 py-1 text-caption">
          <OperationStatusLabel state={op.state} />
        </span>
        {action === "wait" && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />}
        {op.stage && (
          <span className="text-caption text-muted-foreground">
            {t(($) => $.plaza.stage, { stage: op.stage })}
          </span>
        )}
      </div>
      <p className="break-all font-mono text-caption text-muted-foreground">
        {op.selection.localRoot}
      </p>
      {op.missingRepositories.length > 0 || op.workspaceConflicts.length > 0 ? (
        <div role="alert" className="space-y-2 rounded-lg border border-destructive/30 p-3 text-body text-destructive">
          {op.missingRepositories.length > 0 && (
            <>
              <p className="font-medium">{t(($) => $.plaza.missing_sources)}</p>
              <ul className="list-disc space-y-1 pl-5 font-mono text-caption">
                {op.missingRepositories.map((path) => (
                  <li key={path} className="break-all">{path}</li>
                ))}
              </ul>
              <p>{t(($) => $.plaza.missing_sources_hint)}</p>
            </>
          )}
          {op.workspaceConflicts.length > 0 && (
            <>
              <p className="font-medium">{t(($) => $.plaza.workspace_conflict.title)}</p>
              <ul className="space-y-2">
                {op.workspaceConflicts.map(({ path, reason }) => (
                  <li key={path}>
                    <p className="break-all font-mono text-caption">{path}</p>
                    <p>{t(($) => $.plaza.workspace_conflict[reason])}</p>
                  </li>
                ))}
              </ul>
            </>
          )}
        </div>
      ) : op.errorCode && (
        <ErrorNotice error={new Error(op.errorCode)} />
      )}
      {action === "review" && op.draft && (
        <DraftReview operation={op} userId={userId} />
      )}
      {action === "register" && (
        <>
          <h3 className="text-body font-semibold">
            {t(($) => $.plaza.registration)}
          </h3>
          <p className="text-body text-muted-foreground">
            {t(($) => $.plaza.registration_hint)}
          </p>
          <Field label={t(($) => $.plaza.name)}>
            <Input
              value={name}
              maxLength={64}
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          <Button
            disabled={mutation.isPending || !name.trim()}
            onClick={() => mutation.mutate("register")}
          >
            {t(($) => $.plaza.register)}
          </Button>
        </>
      )}
      {action === "retry" && (
        <>
          <Notice>{t(($) => $.plaza.retry_hint)}</Notice>
          {op.kind === "install" && (
            <GitLabFields
              tokenRef={tokenRef}
              server={server}
              user={user}
              onServer={setServer}
              onUser={setUser}
            />
          )}
          <Button disabled={mutation.isPending} onClick={retry}>
            {t(($) => $.plaza.retry)}
          </Button>
        </>
      )}
      {op.state === "completed" && op.agentId && (
        <div className="flex flex-wrap items-center gap-3">
          <p className="text-body font-medium">{t(($) => $.plaza.complete)}</p>
          <AppLink
            href={`${paths.agentDetail(op.agentId)}?view=inventory`}
            className="inline-flex items-center rounded-md bg-primary px-4 py-2 text-body font-medium text-primary-foreground hover:bg-primary/90"
          >
            {t(($) => $.plaza.open_agent)}
          </AppLink>
          <AppLink
            href={paths.chatWithAgent(op.agentId)}
            className="text-body text-primary underline"
          >
            {t(($) => $.plaza.open_chat)}
          </AppLink>
        </div>
      )}
      {validation && (
        <p role="alert" className="text-body text-destructive">
          {validation}
        </p>
      )}
      <ErrorNotice error={mutation.error} />
      <div className="flex flex-wrap gap-3">
        {["wait", "review", "retry", "register"].includes(action) && (
          <Button
            variant="ghost"
            disabled={mutation.isPending}
            onClick={() => mutation.mutate("cancel")}
          >
            {t(($) => $.plaza.cancel)}
          </Button>
        )}
      </div>
    </div>
  );
}

function DraftFile({ file, children }: { file: CapabilityPackage["files"][number]; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const local = isWorkspaceExperienceFile(file.path);
  const title = local
    ? file.content.match(/^#\s+(.+)$/m)?.[1]?.trim() || file.content.trim().split("\n")[0]?.slice(0, 160)
    : undefined;
  return (
    <details className="rounded-lg border border-border p-3" onToggle={event => setOpen(event.currentTarget.open)}>
      <summary className="cursor-pointer break-words text-body">{title || file.path}</summary>
      {(!local || open) && children}
    </details>
  );
}

function DraftReview({
  operation: op,
  userId,
}: {
  operation: PlazaOperation;
  userId: string;
}) {
  const { t } = useT("agents");
  const client = useQueryClient();
  const [draft, setDraft] = useState<CapabilityPackage>(() =>
    structuredClone(op.draft!),
  );
  const [name, setName] = useState(op.selection.name);
  const [approved, setApproved] = useState(false);
  const refs = op.selection.memoryEntries;
  const library = useQuery(publicationMemoryOptions(userId, op.workspaceId, refs?.length ? op.selection.sourceAgentId : ""));
  const owned = new Map(library.data?.items.filter(item => item.publishable && item.scope === "agent" && item.agent_id === op.selection.sourceAgentId).map(item => [item.id, item]));
  const staleSelection = refs?.some(ref => owned.get(ref.id)?.checksum !== ref.checksum);
  const localEntries = draft.files.filter(file => isWorkspaceExperienceFile(file.path));
  const publish = useMutation({
    mutationFn: () =>
      plazaApi.publish(op.id, name.trim(), draft, op.workspaceId),
    onSuccess: async (next) => {
      client.setQueryData(
        plazaKeys.operation(userId, next.id, op.workspaceId),
        next,
      );
      await Promise.all([
        client.invalidateQueries({
          queryKey: plazaKeys.operations(userId, op.workspaceId),
        }),
        client.invalidateQueries({ queryKey: agentMemoryKeys.all(userId, op.workspaceId) }),
        client.invalidateQueries({
          queryKey: plazaKeys.listings(userId, op.workspaceId),
        }),
      ]);
    },
  });
  return (
    <div className="space-y-4">
      <div>
        <h3 className="text-title-sm font-semibold">
          {t(($) => $.plaza.review_title)}
        </h3>
        <p className="text-body text-muted-foreground">
          {t(($) => $.plaza.review_hint)}
        </p>
      </div>
      <Notice>{t(($) => $.plaza.saved_preview)}</Notice>
      <PlatformCapabilitiesPreview
        skills={draft.agent.skills}
        mcpServers={draft.agent.mcp_servers}
        onRemoveMCP={(name) => {
          const servers = { ...draft.agent.mcp_servers };
          delete servers[name];
          setDraft({ ...draft, agent: { ...draft.agent, mcp_servers: servers } });
          setApproved(false);
        }}
      />
      {Array.from(draft.agent.description).length > 255 && (
        <p role="alert" className="text-caption text-destructive">
          {t(($) => $.plaza.description_too_long)}
        </p>
      )}
      <div className="grid items-start gap-5 xl:grid-cols-[minmax(0,1fr)_240px]">
        <div className="min-w-0 space-y-5">
          <FormSection
            title={t(($) => $.plaza.publish_form.agent_card)}
            hint={t(($) => $.plaza.publish_form.for_users)}
          >
            <Field label={t(($) => $.plaza.name)}>
              <Input
                placeholder={t(($) => $.plaza.publish_form.name_example)}
                value={name}
                onChange={(e) => {
                  setName(e.target.value);
                  setApproved(false);
                }}
                maxLength={64}
              />
            </Field>
            <Field label={t(($) => $.plaza.description)}>
              <Textarea
                placeholder={t(($) => $.plaza.publish_form.description_example)}
                rows={3}
                value={draft.agent.description}
                onChange={(e) => {
                  setDraft({
                    ...draft,
                    agent: { ...draft.agent, description: e.target.value },
                  });
                  setApproved(false);
                }}
              />
            </Field>
          </FormSection>
          <FormSection
            title={t(($) => $.plaza.publish_form.work_method)}
            hint={t(($) => $.plaza.publish_form.for_execution)}
          >
            <Field label={t(($) => $.plaza.instructions)}>
              <Textarea
                className="min-h-40"
                placeholder={t(
                  ($) => $.plaza.publish_form.instructions_example,
                )}
                value={draft.agent.instructions}
                onChange={(e) => {
                  setDraft({
                    ...draft,
                    agent: { ...draft.agent, instructions: e.target.value },
                  });
                  setApproved(false);
                }}
              />
            </Field>
          </FormSection>
          {draft.agent.conversation_starters.length > 0 && (
            <FormSection title={t(($) => $.plaza.publish_form.examples)}>
              {draft.agent.conversation_starters.map((starter, index) => (
                <div
                  key={index}
                  className="grid gap-3 rounded-lg border border-border p-3"
                >
                  <Field label={t(($) => $.plaza.starter_label)}>
                    <Input
                      value={starter.label}
                      onChange={(e) => {
                        setDraft({
                          ...draft,
                          agent: {
                            ...draft.agent,
                            conversation_starters:
                              draft.agent.conversation_starters.map(
                                (item, i) =>
                                  i === index
                                    ? { ...item, label: e.target.value }
                                    : item,
                              ),
                          },
                        });
                        setApproved(false);
                      }}
                    />
                  </Field>
                  <Field label={t(($) => $.plaza.starter_prompt)}>
                    <Textarea
                      value={starter.prompt}
                      onChange={(e) => {
                        setDraft({
                          ...draft,
                          agent: {
                            ...draft.agent,
                            conversation_starters:
                              draft.agent.conversation_starters.map(
                                (item, i) =>
                                  i === index
                                    ? { ...item, prompt: e.target.value }
                                    : item,
                              ),
                          },
                        });
                        setApproved(false);
                      }}
                    />
                  </Field>
                </div>
              ))}
            </FormSection>
          )}
          {refs !== undefined && <FormSection title={t(($) => $.plaza.publish_form.library)}>
            <details className="rounded-lg border border-border px-3 py-2 text-body">
              <summary className="cursor-pointer">{t(($) => $.plaza.publish_form.selected_count, { count: refs.length })}</summary>
              <ul className="mt-2 max-h-72 space-y-1 overflow-auto">
                {refs.map(ref => {
                  const item = owned.get(ref.id);
                  return item?.checksum === ref.checksum && <li key={ref.id}>{item.title}</li>;
                })}
              </ul>
            </details>
            {!!refs.length && (library.isError ? <Button size="sm" variant="outline" onClick={() => void library.refetch()}>{t(($) => $.plaza.retry)}</Button>
              : library.isPending ? <p role="status">{t(($) => $.plaza.loading)}</p>
              : staleSelection ? <p role="alert">{t(($) => $.plaza.publish_form.memory_selection_changed)}</p> : null)}
          </FormSection>}
          <FormSection title={t(($) => $.plaza.publish_form.share_files)}>
            {localEntries.length > 0 && <p className="text-body">{t(($) => $.plaza.publish_form.local_count, { count: localEntries.length })}</p>}
            {draft.files.map((file, index) => (
              <DraftFile key={file.path} file={file}>
                <PackageFilePreview
                  file={file}
                  onChange={(content) => {
                    setDraft({
                      ...draft,
                      files: draft.files.map((f, i) =>
                        i === index ? { ...f, content } : f,
                      ),
                    });
                    setApproved(false);
                  }}
                />
                <Button
                  variant="ghost"
                  onClick={() => {
                    const directory = file.path.split("/")[1];
                    const removingSkill = file.path === `skills/${directory}/SKILL.md`;
                    setDraft({
                      ...draft,
                      agent: {
                        ...draft.agent,
                        ...(removingSkill && draft.agent.skills ? { skills: draft.agent.skills.filter((skill) => skill.directory !== directory) } : {}),
                      },
                      files: draft.files.filter((f, i) => removingSkill ? !f.path.startsWith(`skills/${directory}/`) : i !== index),
                    });
                    setApproved(false);
                  }}
                >
                  {t(($) => $.plaza.remove)}
                </Button>
              </DraftFile>
            ))}
            {draft.files.length === 0 && (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.plaza.catalog.no_files)}
              </p>
            )}
          </FormSection>
          <FormSection
            title={t(($) => $.plaza.publish_form.runtime_requirements)}
          >
            <fieldset className="space-y-3 rounded-lg border border-border p-3">
              <legend className="px-1 text-body font-medium">
                {t(($) => $.plaza.compatibility)}
              </legend>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.plaza.compatibility_hint)}
              </p>
              <div className="flex flex-wrap gap-4">
                {["darwin", "linux", "win32"].map((platform) => (
                  <label
                    key={platform}
                    className="flex items-center gap-2 text-body"
                  >
                    <Checkbox
                      checked={draft.requirements.platforms.includes(platform)}
                      onCheckedChange={checked => {
                        setDraft({
                          ...draft,
                          requirements: {
                            ...draft.requirements,
                            platforms: checked
                              ? [...draft.requirements.platforms, platform]
                              : draft.requirements.platforms.filter(
                                  (v) => v !== platform,
                                ),
                          },
                        });
                        setApproved(false);
                      }}
                    />
                    {platform}
                  </label>
                ))}
              </div>
              <div className="flex flex-wrap gap-4">
                {Array.from(
                  new Set([
                    "codex",
                    "claude",
                    "opencode",
                    "cursor",
                    "pi",
                    "omp",
                    "dsh",
                    ...draft.requirements.providers,
                  ]),
                ).map((provider) => (
                  <label
                    key={provider}
                    className="flex items-center gap-2 text-body"
                  >
                    <Checkbox
                      checked={draft.requirements.providers.includes(provider)}
                      onCheckedChange={checked => {
                        setDraft({
                          ...draft,
                          requirements: {
                            ...draft.requirements,
                            providers: checked
                              ? [...draft.requirements.providers, provider]
                              : draft.requirements.providers.filter(
                                  (v) => v !== provider,
                                ),
                          },
                        });
                        setApproved(false);
                      }}
                    />
                    {provider}
                  </label>
                ))}
              </div>
            </fieldset>
            <details className="rounded-lg border border-border p-3">
              <summary className="cursor-pointer text-body font-medium">
                {t(($) => $.plaza.requirements)}
              </summary>
              <pre className="mt-3 overflow-x-auto whitespace-pre-wrap break-all text-caption">
                {JSON.stringify(
                  {
                    requirements: draft.requirements,
                    recommendedProvider: draft.agent.recommended_provider,
                    recommendedModel: draft.agent.recommended_model,
                  },
                  null,
                  2,
                )}
              </pre>
            </details>
          </FormSection>
        </div>
        <aside
          aria-label={t(($) => $.plaza.publish_form.preview)}
          className="hidden min-w-0 space-y-3 xl:block"
        >
          <p className="text-caption text-muted-foreground">
            {t(($) => $.plaza.publish_form.preview)}
          </p>
          <div className="space-y-3 rounded-xl border border-border bg-muted/20 p-5">
            <h4 className="break-words text-title-sm font-semibold">
              {name || t(($) => $.plaza.publish_form.name_example)}
            </h4>
            <p className="whitespace-pre-wrap break-words text-body text-muted-foreground">
              {draft.agent.description ||
                t(($) => $.plaza.publish_form.description_example)}
            </p>
          </div>
        </aside>
      </div>
      <label className="flex items-start gap-2 text-body">
        <Checkbox
          className="mt-1"
          checked={approved}
          onCheckedChange={checked => setApproved(checked)}
        />
        {t(($) => $.plaza.approve)}
      </label>
      <ErrorNotice error={publish.error} />
      <Button
        disabled={
          !approved ||
          (!!refs?.length && (library.isError || !!staleSelection)) ||
          Array.from(draft.agent.description).length > 255 ||
          !name.trim() ||
          !draft.requirements.platforms.length ||
          !draft.requirements.providers.length ||
          publish.isPending
        }
        onClick={() => publish.mutate()}
      >
        {publish.isPending && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />}
        {t(($) => $.plaza.publish_confirm)}
      </Button>
    </div>
  );
}

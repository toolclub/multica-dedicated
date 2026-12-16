"use client";

import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertCircle, ChevronDown, ExternalLink, Link2, Loader2, Plug, Plus, RefreshCw, Trash2 } from "@multica/ui/icons";
import type { Agent, AgentRuntime } from "@multica/core/types";
import { ApiError } from "@multica/core/api";
import {
  agentAppOptions, agentAppsApi, agentAppsKeys, appOperationOptions,
  appAccountMatchesContext, isAppOperationPending, isAppOperationExpiredError, isLoopbackCallback, safeAppLink, useAgentAppMutation,
  type AppDefinition,
} from "@multica/core/seeyon/agentapps";
import { runtimeDisplayLabel, providerDisplayName } from "@multica/core/runtimes";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Switch } from "@multica/ui/components/ui/switch";
import { DialogDescription } from "@multica/ui/components/ui/dialog";
import { cn } from "@multica/ui/lib/utils";
import { useT, useLocale } from "../../i18n";
import { AuthorizationProgress } from "./authorization-progress";
import { SkillRow } from "./application-skills";
import { useAppErrorText } from "./app-errors";
import { desktopAuthorization } from "./authorization";
import { openExternal } from "../../platform/open-external";
import { AppIcon } from "./app-icon";
import { AppLoading, AppStatusLabel } from "./app-status";

function appErrorCode(error: unknown) {
  if (!(error instanceof ApiError) || typeof error.body !== "object" || error.body === null || !("code" in error.body)) return "";
  return error.body.code;
}

export function ApplicationDetails({ definition, agent, runtime, wsId, canEdit, operationId, onOperationStarted, onBack }: {
  definition: AppDefinition; agent: Agent; runtime: AgentRuntime | null; wsId: string; canEdit: boolean; operationId: string; onOperationStarted: (id: string) => void; onBack: () => void;
}) {
  const { t } = useT("agents");
  const locale = useLocale();
  const errorText = useAppErrorText();
  const connectorDisplayName = (provider: string) => definition.connectors.find((c) => c.id === provider)?.name ?? providerDisplayName(provider);
  const connectorInstallCommands = Object.fromEntries(definition.connectors.filter((c) => c.managed).map((c) => [c.id, c.install[/Win/i.test(String(runtime?.metadata?.os ?? runtime?.device_info ?? "")) ? "windows" : "unix"] ?? ""]));
  const client = useQueryClient();
  const accountLabelId = useId();
  const callbackId = useId();
  const [addingAccount, setAddingAccount] = useState(false);
  const [label, setLabel] = useState("");
  const [callbackUrl, setCallbackUrl] = useState("");
  const [callbackTouched, setCallbackTouched] = useState(false);
  const [openedAuthorization, setOpenedAuthorization] = useState("");
  const [desktopCallbackOperation, setDesktopCallbackOperation] = useState("");
  const desktopCallbackAttempt = useRef<object | null>(null);
  const authorizationPopup = useRef<Window | null>(null);
  const openedPopup = useRef<Window | null>(null);
  const launchOperation = useRef("");
  const [authorizationExpired, setAuthorizationExpired] = useState(false);
  const completedOperation = useRef("");
  const [confirmRemoval, setConfirmRemoval] = useState(false);
 const [forgetAccount, setForgetAccount] = useState<string | null>(null);
  const detail = useQuery(agentAppOptions(wsId, agent.id, definition.id, runtime ? `${runtime.id}:${runtime.provider}` : ""));
  const app = detail.data;
  const selectedAccount = app?.accounts.find((account) => account.id === app.selectedAccountId);
  const connectionProvider = definition.authorizationProviders[runtime?.provider ?? ""] || definition.defaultAuthorizationProvider || runtime?.provider || "";
  const managedConnection = definition.connectors.some((c) => c.id === connectionProvider && c.managed);
  const requiredConnector = app && selectedAccount && appAccountMatchesContext(selectedAccount, { runtimeId: app.runtimeId, provider: app.provider, daemonId: app.daemonId, ownerId: agent.owner_id }) ? selectedAccount.authorizationProvider : connectionProvider;
  const canManage = canEdit && !agent.archived_at && app?.canEdit === true;
  const providerSupported = !definition.supportedProviders.length || !!runtime && definition.supportedProviders.includes(runtime.provider);
  const canConnect = canManage && providerSupported && !!runtime && runtime.status === "online" && app?.status !== "unsupported" && app?.status !== "unknown";
  const operationQuery = useQuery({ ...appOperationOptions(wsId, operationId), enabled: !!operationId && canManage });
  const operationGone = isAppOperationExpiredError(operationQuery.error);
  const operation = operationId && !operationGone ? operationQuery.data : undefined;
  const operationExpired = operationGone || operation?.status === "expired" || operation?.errorCode === "operation_expired";
  const selectedConnector = selectedAccount?.authorizationProvider || operation?.authorizationProvider;
  const connectionConfirmed = operation?.status === "connected";
  const pending = isAppOperationPending(operation) || connectionConfirmed;
  const connect = useAgentAppMutation(wsId, agent.id, async (input: { label?: string; accountId?: string }) => {
    const result = await agentAppsApi.connect(wsId, agent.id, definition.id, input);
    launchOperation.current = result.id;
    onOperationStarted(result.id);
    client.setQueryData(appOperationOptions(wsId, result.id).queryKey, result);
    return result;
  });
  const submitCallback = useMutation({
    mutationFn: ({ id, url }: { id: string; url: string }) => agentAppsApi.callback(wsId, id, url),
    gcTime: 0,
    retry: (failureCount, error) => failureCount < 1 && error instanceof ApiError && error.status === 503,
    retryDelay: 300,
    onSuccess: async (result) => {
      const { queryKey } = appOperationOptions(wsId, result.id);
      if (!isAppOperationPending(result)) {
        await client.cancelQueries({ queryKey, exact: true });
      }
      // The callback can arrive after a poll already confirmed the saved grant.
      client.setQueryData<typeof result>(queryKey, (current) =>
        current && !isAppOperationPending(current) ? current : result,
      );
    },
  });
  const update = useAgentAppMutation(wsId, agent.id, async (input:
    { kind: "enabled"; enabled: boolean } | { kind: "tools"; tools: string[] } |
    { kind: "forget"; accountId: string } | { kind: "account"; accountId: string } | { kind: "disconnect"; accountId: string } | { kind: "remove" } | { kind: "refresh" },
  ) => {
    switch (input.kind) {
 case "forget": await agentAppsApi.forget(wsId, agent.id, definition.id, input.accountId); setForgetAccount(null); if (!input.accountId) onBack(); return;
      case "enabled": return agentAppsApi.setEnabled(wsId, agent.id, definition.id, input.enabled);
      case "tools": return agentAppsApi.setTools(wsId, agent.id, definition.id, input.tools);
      case "refresh": return agentAppsApi.refresh(wsId, agent.id, definition.id);
      case "account": return agentAppsApi.selectAccount(wsId, agent.id, definition.id, input.accountId);
      case "disconnect": return agentAppsApi.disconnectAccount(wsId, agent.id, definition.id, input.accountId);
      case "remove": await agentAppsApi.remove(wsId, agent.id, definition.id); onBack(); return;
    }
  });
  const busy = connect.isPending || update.isPending || submitCallback.isPending;
  const mutationError = connect.error ?? update.error;
  const mutationCode = appErrorCode(mutationError);
  const missingConnector = operation?.errorCode === "authorizer_unavailable" ? operation.authorizationProvider : "";
  const installCommands = Object.entries(connectorInstallCommands).filter(([provider]) =>
    (mutationCode === "authorizer_install_required" || operation?.errorCode === "authorizer_install_required") || missingConnector === provider || missingConnector === "codex" && provider === "codex-managed",
  );
  const validCallback = isLoopbackCallback(callbackUrl.trim());
  const callbackInvalid = callbackTouched && !!callbackUrl.trim() && !validCallback;
  const callbackError = appErrorCode(submitCallback.error) === "invalid_callback";
  const authorizationLink = safeAppLink(operation?.authorizationUrl ?? "");
  const confirmingCallback = isAppOperationPending(operation) && (submitCallback.isPending || submitCallback.isSuccess);
  const preparingAuthorization = operation?.status === "pending" || (connect.isPending && !authorizationLink);
  const authorizationFailed = !operationExpired && !!operation && ["failed", "cancelled", "unknown"].includes(operation.status);
  const retryAuthorization = (authorizationExpired || operationExpired || authorizationFailed) && !installCommands.length;
  const website = safeAppLink(definition.website || definition.source);
  const categoryNames: Record<string, string> = { design: t(($) => $.agent_apps.design), productivity: t(($) => $.agent_apps.productivity), development: t(($) => $.agent_apps.development), communication: t(($) => $.agent_apps.communication) };
  const skillSummaries = app?.skills.length ? app.skills : definition.skillDetails.length ? definition.skillDetails : definition.skills.map((name) => ({ name, description: "" }));

  const resetConnect = connect.reset;
  const resetCallback = submitCallback.reset;
  const submitAuthorizationCallback = submitCallback.mutate;
  const authorizationStatus = operation?.status;
  const automaticCallback = operation?.automaticCallback;
  const receivesCallback = automaticCallback || (!!operationId && desktopCallbackOperation === operationId);

  useEffect(() => {
    if (!authorizationLink || authorizationStatus !== "awaiting_authorization" || launchOperation.current !== operationId) return;
    launchOperation.current = "";
    const authorize = desktopAuthorization(definition.id);
    if (authorize && !automaticCallback) {
      setOpenedAuthorization(authorizationLink);
      setDesktopCallbackOperation(operationId);
      const attempt = {};
      desktopCallbackAttempt.current = attempt;
      const recover = () => {
        if (desktopCallbackAttempt.current !== attempt) return;
        setOpenedAuthorization("");
        setDesktopCallbackOperation("");
      };
      void authorize(authorizationLink, locale).then((url) => {
        if (desktopCallbackAttempt.current !== attempt) return;
        if (!url) {
          recover();
          return;
        }
        if (typeof url !== "string") return;
        setCallbackUrl(url);
        submitAuthorizationCallback({ id: operationId, url });
      }).catch(recover);
      return;
    }
    const popup = authorizationPopup.current;
    authorizationPopup.current = null;
    if (automaticCallback && authorize) {
      void openExternal(authorizationLink);
      setOpenedAuthorization(authorizationLink);
    } else if (popup && !popup.closed) {
      popup.location.replace(authorizationLink);
      openedPopup.current = popup;
      setOpenedAuthorization(authorizationLink);
    }
  }, [authorizationLink, authorizationStatus, automaticCallback, definition.id, locale, operationId, submitAuthorizationCallback]);

  useEffect(() => {
    if (!connect.isError && (launchOperation.current !== operationId || !authorizationStatus || isAppOperationPending(operation))) return;
    authorizationPopup.current?.close();
    authorizationPopup.current = null;
    launchOperation.current = "";
  }, [connect.isError, authorizationStatus, operation, operationId]);

  useEffect(() => () => authorizationPopup.current?.close(), []);

  useEffect(() => {
    if (!operationExpired) return;
    desktopCallbackAttempt.current = null;
    authorizationPopup.current?.close();
    authorizationPopup.current = null;
    openedPopup.current?.close();
    openedPopup.current = null;
  }, [operationExpired]);

  useEffect(() => {
    if (!operationId || !operationGone) return;
    resetConnect();
    resetCallback();
    onOperationStarted("");
    setCallbackUrl("");
    setCallbackTouched(false);
    setAuthorizationExpired(true);
  }, [operationId, operationGone, resetConnect, resetCallback, onOperationStarted]);
  useEffect(() => {
    if (operation?.status !== "connected" || completedOperation.current === operation.id) return;
    completedOperation.current = operation.id;
    openedPopup.current?.close();
    openedPopup.current = null;
    setAddingAccount(false);
    setLabel("");
    setCallbackUrl("");
    setCallbackTouched(false);
    const filters = { queryKey: agentAppsKeys.agent(wsId, agent.id) };
    // Keep the confirmed status visible until both the detail and card refresh.
    void client.cancelQueries(filters).then(() => client.invalidateQueries(filters)).finally(() => {
      resetConnect();
      resetCallback();
      onOperationStarted("");
    });
  }, [operation?.status, operation?.id, client, wsId, agent.id, onOperationStarted, resetConnect, resetCallback]);

  const beginConnect = (accountId?: string, accountLabel?: string) => {
    setAuthorizationExpired(false);
    setOpenedAuthorization("");
    desktopCallbackAttempt.current = null;
    setDesktopCallbackOperation("");
    onOperationStarted("");
    const authorize = desktopAuthorization(definition.id);
    if (!authorize) {
      openedPopup.current?.close();
      openedPopup.current = null;
      const popup = window.open("", "_blank", "popup");
      if (popup) {
        popup.opener = null;
        popup.document.title = definition.name;
        popup.document.body.textContent = t(($) => $.agent_apps.authorization_pending);
      }
      authorizationPopup.current = popup;
    }
    setCallbackUrl("");
    setCallbackTouched(false);
    submitCallback.reset();
    update.reset();
    connect.mutate({ label: (accountLabel ?? label).trim() || undefined, accountId });
  };
  const toolToggle = (name: string, enabled: boolean) => {
    if (!app) return;
    const tools = new Set(app.tools.filter((tool) => tool.enabled).map((tool) => tool.name));
    if (enabled) tools.add(name); else tools.delete(name);
    update.mutate({ kind: "tools", tools: [...tools] });
  };

  return <div className="min-h-0 flex-1 overflow-y-auto p-5 sm:p-8">
    <div className="flex flex-wrap items-center gap-4">
      <AppIcon icon={definition.icon || definition.id} name={definition.name} className="size-20 rounded-3xl [&_svg]:h-12 [&_svg]:w-8" />
      <div className="min-w-0 flex-1"><div className="flex items-center gap-2"><h2 className="truncate text-title-lg font-semibold">{definition.name}</h2>{website && <a href={website} target="_blank" rel="noopener noreferrer" aria-label={`${definition.name} ${t(($) => $.agent_apps.website)}`} className="rounded-sm p-1 text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><Link2 aria-hidden="true" className="size-4" /></a>}</div>{app && <span role="status"><AppStatusLabel status={connectionConfirmed ? "connected" : app.status} reason={app.reason} /></span>}</div>
      {app?.installed && canManage && <Button variant="secondary" disabled={busy || pending} onClick={() => setConfirmRemoval(true)}><Trash2 aria-hidden="true" />{t(($) => $.agent_apps.remove)}</Button>}
    </div>
    <DialogDescription className="mt-5 text-body leading-relaxed text-muted-foreground">{definition.description || t(($) => $.agent_apps.scope)}</DialogDescription>
    {detail.isPending ? <AppLoading /> : detail.isError ? <div role="alert" className="mt-6 space-y-3"><p className="text-caption text-destructive">{t(($) => $.agent_apps.load_failed)}</p><Button variant="outline" size="sm" onClick={() => void detail.refetch()}>{t(($) => $.agent_apps.retry)}</Button></div> : app && <div className="mt-8 space-y-7">
      {!canManage && <p className="text-caption text-muted-foreground">{t(($) => $.agent_apps.read_only)}</p>}
      {(!runtime || ["runtime_changed", "unsupported", "runtime_offline", "shared_unavailable", "unknown"].includes(app.status)) && <div role="status" className="flex items-start gap-3 rounded-xl border border-surface-border bg-surface-hover p-4 text-caption">
        <AlertCircle aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
        <p>{app.status === "shared_unavailable" ? t(($) => $.agent_apps.shared_unavailable) : !runtime ? t(($) => $.agent_apps.no_runtime) : app.status === "runtime_changed" ? t(($) => $.agent_apps.reconnect_notice) : app.status === "unsupported" && app.reason === "daemon_update_required" ? t(($) => $.agent_apps.daemon_update_required) : app.status === "unsupported" && app.reason === "native_runtime_unavailable" ? t(($) => $.agent_apps.native_runtime_unavailable, { provider: connectorDisplayName(requiredConnector) }) : app.status === "unsupported" ? t(($) => $.agent_apps.unsupported_hint, { providers: definition.supportedProviders.map(providerDisplayName).join(", ") || t(($) => $.agent_apps.unknown) }) : t(($) => $.agent_apps[app.status])}</p>
      </div>}
      {confirmRemoval && <div role="alert" className="space-y-3 rounded-xl border border-destructive/30 p-4"><p className="text-body font-medium">{t(($) => $.agent_apps.remove_title, { app: definition.name })}</p><p className="text-caption text-muted-foreground">{t(($) => $.agent_apps.remove_description)}</p><div className="flex gap-2"><Button variant="destructive" size="sm" disabled={busy} onClick={() => update.mutate({ kind: "remove" })}>{t(($) => $.agent_apps.confirm_remove)}</Button><Button variant="outline" size="sm" disabled={busy} onClick={() => setConfirmRemoval(false)}>{t(($) => $.agent_apps.cancel)}</Button></div></div>}
      {installCommands.length > 0 && <div role="alert" className="space-y-2 rounded-xl border border-surface-border p-4 text-caption">
        <p>{t(($) => $.agent_apps.install_connector)}</p>
        {installCommands.map(([provider, command]) => <div key={provider} className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span>{connectorDisplayName(provider)}</span><code className="break-all rounded-sm bg-surface-hover px-2 py-1">{command}</code>
        </div>)}
      </div>}
      {canManage && app.installed && <div className="space-y-2">
 <Button variant="ghost" size="sm" disabled={busy || pending} onClick={() => setForgetAccount("")}>{t(($) => $.agent_apps.forget)}</Button>
 {forgetAccount !== null && <div role="alert" className="rounded-lg border border-surface-border p-4 space-y-3">
  <p className="text-caption">{t(($) => $.agent_apps.forget_notice)}</p>
  <div className="flex gap-2"><Button variant="destructive" disabled={busy} onClick={() => update.mutate({kind:"forget",accountId:forgetAccount})}>{t(($) => $.agent_apps.forget_confirm)}</Button><Button variant="ghost" disabled={busy} onClick={() => setForgetAccount(null)}>{t(($) => $.agent_apps.cancel)}</Button></div>
 </div>}
 </div>}
 {mutationError && installCommands.length === 0 && <p role="alert" className="text-caption text-destructive">{errorText(mutationCode)}</p>}
      <section aria-labelledby={`${accountLabelId}-heading`}>
        <div className="mb-3 flex items-center justify-between gap-3 px-1">
          <h3 id={`${accountLabelId}-heading`} className="text-body text-muted-foreground">{t(($) => $.agent_apps.accounts)}</h3>
          {canManage && app.installed && app.selectedAccountId && <Button variant="ghost" size="sm" disabled={!canConnect || busy || pending || app.status === "runtime_changed"} onClick={() => update.mutate({ kind: "refresh" })}>
            {update.isPending && update.variables?.kind === "refresh" ? <Loader2 aria-hidden="true" className="animate-spin motion-reduce:animate-none" /> : <RefreshCw aria-hidden="true" />}{t(($) => $.agent_apps.check_connection)}
          </Button>}
        </div>
        <div className="rounded-2xl border border-surface-border p-4 sm:p-5">
          {retryAuthorization && <div className="mb-4 flex flex-wrap items-center gap-3 rounded-xl border border-destructive/20 bg-destructive/5 px-4 py-3 text-destructive motion-safe:animate-in motion-safe:fade-in">
            <AlertCircle aria-hidden="true" className="size-4 shrink-0" />
            <p role="alert" className="flex-1 text-caption">
              {errorText(authorizationExpired || operationExpired ? "authorization_expired" : operation?.errorCode || "authorization_failed")}
            </p>
            {(authorizationExpired || operationExpired) && <Button variant="outline" size="sm" onClick={onBack}>{t(($) => $.agent_apps.back)}</Button>}
          </div>}
          <div className="space-y-4">{app.accounts.map((account) => {
            const current = account.id === app.selectedAccountId;
            const sameScope = appAccountMatchesContext(account, { runtimeId: app.runtimeId, provider: app.provider, daemonId: app.daemonId, ownerId: agent.owner_id });
            const eligible = sameScope && account.status === "connected";
            return <div key={account.id} className="flex flex-wrap items-center justify-between gap-3">
              <div className="min-w-0"><p className="flex items-center gap-2 break-words text-body font-medium">{account.label || account.id}{current && <span className="rounded-full bg-surface-hover px-2 py-0.5 text-micro font-normal text-muted-foreground">{t(($) => $.agent_apps.current_account)}</span>}</p><p className="mt-1 text-caption text-muted-foreground">{t(($) => $.agent_apps.authorization_connector, { provider: connectorDisplayName(account.authorizationProvider) })}</p><AppStatusLabel status={eligible ? "connected" : !sameScope && account.ownerId === (agent.owner_id ?? "") ? "runtime_changed" : account.status === "disconnected" ? "not_connected" : "needs_authorization"} /></div>
              {canManage && <div className="flex flex-wrap items-center gap-1">
                {eligible && !current && <Button variant="outline" size="sm" disabled={busy || pending} onClick={() => update.mutate({ kind: "account", accountId: account.id })}>{t(($) => $.agent_apps.use_account)}</Button>}
                <Button variant="outline" size="sm" disabled={!canConnect || busy || pending} onClick={() => beginConnect(sameScope ? account.id : undefined, account.label)}>{t(($) => $.agent_apps.reconnect)}</Button>
                <Button variant="ghost" size="sm" disabled={busy || pending} onClick={() => update.mutate({ kind: "disconnect", accountId: account.id })}>{t(($) => $.agent_apps.disconnect)}</Button>
 <Button variant="ghost" size="sm" disabled={busy || pending} onClick={() => setForgetAccount(account.id)}>{t(($) => $.agent_apps.forget)}</Button>
              </div>}
            </div>;
          })}</div>
          {canManage && !pending && !connect.isPending && (addingAccount || app.accounts.length === 0) && <form className={cn("space-y-3", app.accounts.length > 0 && "mt-5")} onSubmit={(event) => { event.preventDefault(); beginConnect(); }}>
            <label htmlFor={accountLabelId} className="block text-caption font-medium">{t(($) => $.agent_apps.account_label)}</label><Input id={accountLabelId} value={label} maxLength={120} onChange={(event) => setLabel(event.target.value)} placeholder={t(($) => $.agent_apps.account_label_placeholder)} autoComplete="off" className="max-w-sm" />
            {managedConnection && <p className="text-caption text-muted-foreground">{t(($) => $.agent_apps.managed_scope)}</p>}
            <p className="text-caption text-muted-foreground">{t(($) => $.agent_apps.scope_warning)}</p>
            <div className="flex gap-2"><Button type="submit" disabled={!canConnect || busy}>{retryAuthorization ? t(($) => $.agent_apps.reconnect) : t(($) => $.agent_apps.connect)}</Button>{addingAccount && <Button type="button" variant="ghost" onClick={() => setAddingAccount(false)}>{t(($) => $.agent_apps.cancel)}</Button>}</div>
          </form>}
          {canManage && app.accounts.length > 0 && !addingAccount && !pending && <Button variant="ghost" className="mt-4 px-0 text-muted-foreground" disabled={!canConnect || busy} onClick={() => setAddingAccount(true)}><Plus aria-hidden="true" />{t(($) => $.agent_apps.add_account)}</Button>}
          {canManage && !connectionConfirmed && (confirmingCallback || preparingAuthorization) &&
            <AuthorizationProgress message={confirmingCallback ? t(($) => $.agent_apps.authorization_confirming) : t(($) => $.agent_apps.authorization_pending)} />}
          {canManage && operation?.status === "awaiting_authorization" && authorizationLink && <form className="mt-4 space-y-3 rounded-xl bg-surface-hover p-4" onSubmit={(event) => { event.preventDefault(); if (!validCallback) return; submitAuthorizationCallback({ id: operationId, url: callbackUrl.trim() }); }}>
            <h4 className="text-body font-medium">{t(($) => $.agent_apps.authorization_title)}</h4>
            {operation.authorizationProvider && <p className="text-caption text-muted-foreground">{t(($) => $.agent_apps.authorization_connector, { provider: connectorDisplayName(operation.authorizationProvider) })}</p>}
            {openedAuthorization !== authorizationLink && <div className="flex flex-wrap items-center gap-2 text-caption">
              <p className="text-muted-foreground">{t(($) => $.agent_apps.authorization_window_unavailable)}</p>
              <Button size="sm" variant="outline" type="button" onClick={() => {
                if (desktopAuthorization(definition.id)) {
                  openExternal(authorizationLink);
                  setOpenedAuthorization(authorizationLink);
                  return;
                }
                const popup = window.open("", "_blank", "popup");
                if (!popup) return;
                popup.opener = null;
                popup.location.replace(authorizationLink);
                openedPopup.current = popup;
                setOpenedAuthorization(authorizationLink);
              }}>{t(($) => $.agent_apps.retry)}</Button>
            </div>}
            <p className="text-caption text-muted-foreground">{receivesCallback ? t(($) => $.agent_apps.authorization_automatic) : t(($) => $.agent_apps.authorization_manual)}</p>
            {(!receivesCallback || submitCallback.isError) && <div className="space-y-3">
              <label htmlFor={callbackId} className="block text-caption font-medium">{t(($) => $.agent_apps.callback_label)}</label>
              <Input id={callbackId} type="password" disabled={submitCallback.isPending} value={callbackUrl} maxLength={8192} onBlur={() => setCallbackTouched(true)} aria-invalid={callbackInvalid || callbackError} aria-describedby={callbackInvalid || callbackError ? `${callbackId}-help` : undefined} onChange={(event) => { setCallbackUrl(event.target.value); resetCallback(); }} autoComplete="off" spellCheck={false} placeholder={t(($) => $.agent_apps.callback_placeholder)} />
              {(callbackInvalid || callbackError) && <p id={`${callbackId}-help`} className="text-caption text-destructive">{callbackError ? t(($) => $.agent_apps.callback_mismatch) : t(($) => $.agent_apps.callback_invalid)}</p>}
              {submitCallback.isError && !callbackError && <p role="alert" className="text-caption text-destructive">{t(($) => $.agent_apps.action_failed)}</p>}
              <Button size="sm" type="submit" disabled={!validCallback || submitCallback.isPending}>{submitCallback.isError && !callbackError ? t(($) => $.agent_apps.retry) : t(($) => $.agent_apps.callback_submit)}</Button>
            </div>}
          </form>}
          {operationQuery.isError && !operationGone && <p role="alert" className="mt-3 text-caption text-destructive">{t(($) => $.agent_apps.load_failed)}</p>}
        </div>
      </section>
      <section>{app.status === "connected" && selectedAccount && selectedAccount.authorizationProvider !== app.provider && <p className="mb-3 px-1 text-caption text-muted-foreground">{t(($) => $.agent_apps.tools_connector, { provider: connectorDisplayName(selectedAccount.authorizationProvider) })}</p>}<div className="mb-3 flex items-center justify-between gap-3 px-1"><h3 className="text-body text-muted-foreground">{t(($) => $.agent_apps.tools)}</h3>{app.installed && canManage && <label className="flex items-center gap-2 text-caption"><span>{t(($) => $.agent_apps.enabled)}</span><Switch checked={app.enabled} disabled={busy || pending || (!app.enabled && app.status !== "disabled" && app.status !== "connected")} onCheckedChange={(enabled) => update.mutate({ kind: "enabled", enabled })} /></label>}</div>
        <details className="group rounded-2xl border border-surface-border"><summary className="flex cursor-pointer list-none items-center justify-between gap-4 rounded-2xl px-5 py-4 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden"><span className="text-body font-medium">{app.status === "shared_unavailable" ? t(($) => $.agent_apps.tools_available, { count: app.toolCount }) : t(($) => $.agent_apps.tools_count, { enabled: app.tools.filter((tool) => tool.enabled).length, total: app.tools.length })}</span><ChevronDown aria-hidden="true" className="size-4 text-muted-foreground transition-transform group-open:rotate-180" /></summary>
          <div className="max-h-80 overflow-y-auto px-5 pb-4">{canManage && app.tools.length > 0 && <div className="flex gap-2 pb-2"><Button variant="ghost" size="sm" disabled={busy || pending} onClick={() => update.mutate({kind:"tools",tools:app.tools.map((tool) => tool.name)})}>{t(($) => $.agent_apps.select_all)}</Button><Button variant="ghost" size="sm" disabled={busy || pending} onClick={() => update.mutate({kind:"tools",tools:[]})}>{t(($) => $.agent_apps.clear_all)}</Button></div>}{app.tools.length === 0 ? <p className="text-caption text-muted-foreground">{app.status === "shared_unavailable" ? t(($) => $.agent_apps.shared_unavailable) : t(($) => $.agent_apps.empty_tools)}</p> : app.tools.map((tool) => <div key={tool.name} className="flex items-start justify-between gap-4 py-3"><span className="min-w-0"><span className="block break-words text-caption font-medium">{tool.name}</span>{tool.description && <span className="mt-1 block break-words text-caption text-muted-foreground">{tool.description}</span>}</span><Switch aria-label={tool.name} checked={tool.enabled} disabled={!canManage || busy || pending} onCheckedChange={(enabled) => toolToggle(tool.name, enabled)} className="mt-1" /></div>)}</div>
        </details>
      </section>
      <section><h3 className="mb-3 px-1 text-body text-muted-foreground">{t(($) => $.agent_apps.connector)}</h3><div className="flex items-center gap-4 rounded-2xl border border-surface-border px-5 py-5"><Plug aria-hidden="true" className="size-5 text-muted-foreground" /><span className="min-w-0 flex-1 break-words text-body">{t(($) => $.agent_apps.connector_name, { name: definition.name })}{selectedConnector && <span className="mt-1 block text-caption text-muted-foreground">{t(($) => $.agent_apps.authorization_connector, { provider: connectorDisplayName(selectedConnector) })}</span>}</span><AppStatusLabel status={app.status} reason={app.reason} /></div></section>
      <section><h3 className="mb-3 px-1 text-body text-muted-foreground">{t(($) => $.agent_apps.skills)} <span className="ml-1 text-muted-foreground">{app.skillCount || skillSummaries.length}</span></h3><div className="rounded-2xl border border-surface-border p-1">{skillSummaries.map((skill) => <SkillRow key={skill.name} wsId={wsId} appId={definition.id} name={skill.name} description={skill.description} />)}</div></section>
      <section><h3 className="mb-3 px-1 text-body text-muted-foreground">{t(($) => $.agent_apps.information)}</h3><dl className="space-y-5 rounded-2xl border border-surface-border p-5 text-caption">
        {[{ label: t(($) => $.agent_apps.developer), value: definition.author }, { label: t(($) => $.agent_apps.version), value: definition.version || definition.sourceRevision.slice(0, 10) }, { label: t(($) => $.agent_apps.category), value: Object.hasOwn(categoryNames, definition.category) ? categoryNames[definition.category] : definition.category }, { label: t(($) => $.agent_apps.runtime), value: runtime ? runtimeDisplayLabel(runtime) : "" }].filter((item) => item.value).map((item) => <div key={item.label} className="flex flex-wrap justify-between gap-3"><dt className="font-medium">{item.label}</dt><dd className="break-words text-right text-muted-foreground">{item.value}</dd></div>)}
        {website && <div className="flex flex-wrap justify-between gap-3"><dt className="font-medium">{t(($) => $.agent_apps.website)}</dt><dd><a href={website} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1.5 break-all text-muted-foreground hover:text-foreground">{new URL(website).hostname}<ExternalLink aria-hidden="true" className="size-3" /></a></dd></div>}
      </dl></section>
      {canManage && app.installed && <p className="text-caption text-muted-foreground">{t(($) => $.agent_apps.future_effect)}</p>}
    </div>}
  </div>;
}

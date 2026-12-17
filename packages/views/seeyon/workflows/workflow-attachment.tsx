"use client";
import { useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import type { WorkflowFocus } from "./workflow-canvas";
import { useAuthStore } from "@multica/core/auth";
import { AlertCircle, GitBranch, Pencil, X } from "@multica/ui/icons";
import {
  workflowApi,
  workflowConfigOptions,
  workflowReferencesOptions,
  workflowExecutionOptions,
  workflowKeys,
  workflowLibraryHref,
  matchesAppliedPlan,
  useWorkflowDraftStore,
  validateGraph,
  restoreWorkflowDraft,
  workflowFailure,
  type WorkflowOwner,
  type WorkflowDocument,
  type WorkflowEditorDraft,
  type WorkflowAttachment,
  type CachedDraft,
} from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { AlertDialog, AlertDialogContent, AlertDialogHeader, AlertDialogTitle, AlertDialogDescription, AlertDialogFooter, AlertDialogCancel, AlertDialogAction } from "@multica/ui/components/ui/alert-dialog";
import { WorkflowRefreshNotice } from "./refresh-notice";
import { WorkflowDialog } from "./workflow-dialog";
import { ChildIssueWorkflowReference } from "./child-issue-workflow-reference";
import { IssueExecutionMap } from "./issue-execution-map";
import { ChatWorkflowDecisions } from "./chat-workflow-decisions";
import { WorkflowPlanPreview } from "./workflow-plan-preview";
import { WorkflowMark } from "./workflow-mark";
import { useWorkflowCopy } from "./copy";
import { useT } from "../../i18n";

export function useWorkflowAttachment(
  wsId: string,
  owner: WorkflowOwner,
  draftKey: string,
  enabled = true,
  compose?: { projectId: string; onWorkflowSaved: () => void; templateDraft?: WorkflowEditorDraft; templateLoading?: boolean; templateUnavailable?: boolean },
) {
  const userId = useAuthStore((s) => s.user?.id);
  const scopedDraftKey = `${wsId}:${userId ?? ""}:${draftKey}`;
  const c = useWorkflowCopy();
  const { t } = useT("workflowOrchestration");
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [focus, setFocus] = useState<WorkflowFocus>();
  const [confirming, setConfirming] = useState(false);
  const preparedDraft = useRef<{ referenceKey: string; editorScope: string; referenceId: string; workspaceId: string; version: number; editor?: CachedDraft } | undefined>(undefined);
  const [error, setError] = useState("");
  const editorScope = `${scopedDraftKey}:${owner.chatSessionId ?? owner.issueId ?? "new"}`;
  const cached = useWorkflowDraftStore((state) => userId ? state.editors[editorScope] : undefined);
  const localDraft = restoreWorkflowDraft(cached);
  const storageFailed = useWorkflowDraftStore((state) => state.storageFailed);
  const [removeConfirm, setRemoveConfirm] = useState(false);
  const closeEditor = () => {
    setFocus(undefined);
    setOpen(false);
  };
  const handleSendError = (err: unknown): boolean => {
    const code = workflowFailure(err).error;
    if (code !== "workflow_proposal_not_ready" && code !== "workflow_confirmation_stale") return false;
    setError(c.proposalNotReady);
    setOpen(true);
    void qc.invalidateQueries({ queryKey: workflowKeys.all(wsId) });
    return true;
  };
  const config = useQuery({
    ...workflowConfigOptions(wsId),
    enabled: enabled && !!wsId,
  });
  const referenceId = useWorkflowDraftStore((s) => userId ? s.references[scopedDraftKey] : undefined);
  const draftId = referenceId ?? localDraft?.documentId;
  const writeReference = useWorkflowDraftStore((s) => s.setReference);
  const setDraft = (key:string, id?:string) => userId ? writeReference(key,id) : false;
  const bound = !!(owner.chatSessionId || owner.issueId);
  const refs = useQuery({
    ...workflowReferencesOptions(wsId, owner),
    enabled: enabled && bound,
  });
  const draft = useQuery({
    queryKey: [...workflowKeys.all(wsId), "reference", draftId],
    queryFn: () => workflowApi.get(draftId!),
    enabled: enabled && !bound && !!draftId,
    refetchInterval: 5000,
  });
  const document = bound ? refs.data?.[0] : draft.data;
  const execution = useQuery({
    ...workflowExecutionOptions(wsId, document?.id ?? ""),
    enabled: enabled && document?.kind !== "template" && !!document?.activeRevision && !!owner.chatSessionId && (config.data?.enabled === true || !!document.issueId),
  });
  const canConfirm = execution.data?.state === "unconfirmed" &&
    (!execution.data.allowedActions || execution.data.allowedActions.includes("confirm"));
  const feedback = localDraft && (error === c.incomplete || error === c.unsavedReference)
    ? validateGraph(localDraft.graph).length ? c.incomplete : c.unsavedReference
    : error;
  const save = (d: WorkflowDocument) => {
    if (!bound) {
      setDraft(scopedDraftKey, d.id);
      qc.setQueryData([...workflowKeys.all(wsId), "reference", d.id], d);
    } else
      qc.setQueryData(workflowReferencesOptions(wsId, owner).queryKey, [d]);
    setError("");
  };
  const remove = useMutation({
    mutationFn: async () => {
      if (document && bound) await workflowApi.detach(document, owner);
      setDraft(scopedDraftKey);
      if (userId) useWorkflowDraftStore.getState().clearEditorDraft(editorScope);
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: workflowKeys.all(wsId) });
      setError("");
      setRemoveConfirm(false);
    },
    onError: () => setError(c.failed),
  });
  const templateDraft = !bound && !document && !draftId && !localDraft ? compose?.templateDraft : undefined;
  const prepare = async (confirmPlanHash?: string): Promise<WorkflowAttachment | undefined | false> => {
    preparedDraft.current = undefined;
    const editorBeforePrepare = useWorkflowDraftStore.getState().editors[editorScope];
    if (!enabled || document?.panelChat) return undefined;
    const editBuffer = restoreWorkflowDraft(useWorkflowDraftStore.getState().editors[editorScope]);
    // Sending immediately after navigation can precede the first query render.
    // Reuse the in-flight reads for this owner, never attach a failed draft.
    let selected = document;
    let settings = config.data;
    try {
      if (bound && refs.isLoading) {
        selected = (await qc.ensureQueryData(workflowReferencesOptions(wsId, owner)))[0];
      }
      if (selected?.panelChat) return undefined;
      if (config.isLoading && (selected || draftId || editBuffer)) {
        settings = await qc.ensureQueryData(workflowConfigOptions(wsId));
      }
    } catch {
      setError(c.unavailable);
      return false;
    }
    if ((selected || draftId || editBuffer) && config.isError) {
      setError(c.unavailable);
      return false;
    }
    if (!settings?.enabled) return undefined;
    const isDiscussion = !!owner.chatSessionId && !compose && confirmPlanHash === undefined;
    if (editBuffer?.dirty && isDiscussion && selected?.chatSessionId === owner.chatSessionId) {
      setError("");
      return undefined;
    }
    if (editBuffer?.dirty) {
      try {
        const latestConfig = await qc.fetchQuery({ ...workflowConfigOptions(wsId), staleTime: 0 });
        if (!latestConfig.enabled) return undefined;
        setError(validateGraph(editBuffer.graph).length ? c.incomplete : c.unsavedReference);
        setOpen(true);
      } catch { setError(c.unavailable); }
      return false;
    }
    // A pinned template is a starting graph, not a saved attachment. Keep
    // the user's message and take them directly to the missing assignments.
    if (templateDraft || (compose && !bound && !selected && !draftId && !compose.templateLoading && !compose.templateUnavailable)) {
      setOpen(true);
      return false;
    }
    if (!enabled || !selected) {
      if (
        enabled &&
        (draft.isLoading || refs.isError || draft.isError) &&
        (bound || draftId)
      ) {
        setError(c.unavailable);
        return false;
      }
      return undefined;
    }
    try {
      const currentConfig = await qc.fetchQuery({
        ...workflowConfigOptions(wsId),
        staleTime: 0,
      });
      if (!currentConfig.enabled) return undefined;
      const latest = await workflowApi.get(selected.id);
      save(latest);
      if (confirmPlanHash !== undefined) {
        const currentExecution = await workflowApi.execution(latest.id);
        if (currentExecution.planHash !== confirmPlanHash) {
          setError(c.proposalChanged); return false;
        }
      }
      if (compose && latest.projectId !== compose.projectId) {
        setError(c.projectMismatch);
        setOpen(true);
        return false;
      }
      const incomplete = validateGraph(latest.graph).length > 0;
      if (incomplete || !latest.activeRevision || !matchesAppliedPlan(latest)) {
        // The session already owns this reference. Mika can read and repair
        // its draft without attaching or confirming it as the current plan.
        if (isDiscussion && latest.chatSessionId === owner.chatSessionId) return undefined;
        setError(incomplete ? c.incomplete : c.unsavedReference);
        setOpen(true);
        return false;
      }
      preparedDraft.current = { referenceKey: scopedDraftKey, editorScope, referenceId: latest.id, workspaceId: wsId, version: latest.version, editor: editorBeforePrepare };
      return {
        workflow_reference_id: latest.id,
        workflow_revision: latest.activeRevision,
        ...(confirmPlanHash === undefined ? {} : { workflow_confirm_plan_hash: confirmPlanHash }),
      };
    } catch {
      setError(c.unavailable);
      return false;
    }
  };
  const clear = () => {
    const consumed = preparedDraft.current;
    preparedDraft.current = undefined;
    if (!consumed) return;
    const store = useWorkflowDraftStore.getState();
    const latestCached = qc.getQueryData<WorkflowDocument>([...workflowKeys.all(consumed.workspaceId), "reference", consumed.referenceId]);
    if (store.references[consumed.referenceKey] === consumed.referenceId && latestCached?.version === consumed.version) {
      store.setReference(consumed.referenceKey);
    }
    // Edits made while the prepared message was in flight were not attached.
    if (consumed.editor && store.editors[consumed.editorScope] === consumed.editor) {
      store.clearEditorDraft(consumed.editorScope);
    }
  };
  const refreshNotice = <WorkflowRefreshNotice failed={bound ? refs.isError : !!draftId && draft.isError} onRetry={() => {
    void (bound ? refs.refetch() : draft.refetch()).then((result) => {
      if (result.isSuccess && !config.isError) setError((current) => current === c.unavailable ? "" : current);
    });
  }} />;
  const preview = localDraft ?? document ?? templateDraft;
  const version = localDraft ? localDraft.templateRevision : document?.activeRevision ?? templateDraft?.templateRevision;
  const unassigned = preview?.graph.nodes.filter(node => !node.assignee?.id).length ?? 0;
  const pendingPlan = compose && preview && (templateDraft || localDraft?.dirty || !document?.activeRevision || unassigned > 0 ||
    !matchesAppliedPlan(document));
  const ui = document?.panelChat ? <PanelLink document={document} /> :
    enabled && (config.data?.enabled || document || localDraft) ? (
      <div className={compose ? "min-w-0" : "px-3 py-2"} data-testid="workflow-attachment">
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="outline"
            className={compose
              ? "max-w-full gap-1.5 rounded-md border-surface-border bg-surface px-2 text-caption text-foreground"
              : "h-auto max-w-full gap-3 rounded-xl border-brand/20 bg-surface px-3 py-2 text-left shadow-surface hover:border-brand/50 hover:bg-brand/5"}
            size={compose ? "xs" : "sm"}
            onClick={() => setOpen(true)}
            disabled={!document && !localDraft && (bound ? refs.isLoading || refs.isError : compose?.templateLoading || (!!draftId && (draft.isLoading || draft.isError)))}
          >
            {compose ? <GitBranch aria-hidden="true" className="size-3.5 shrink-0 text-brand" /> : <WorkflowMark />}
            <span className="min-w-0 truncate font-medium">{preview ? `${c.workflow}: ${preview.name}` : compose ? t($ => $.requirementStart.newPlan) : c.workflow}</span>
            {version ? ` · v${version}` : ""}
            {compose && preview && <Pencil aria-hidden="true" className="size-3 shrink-0 text-muted-foreground" />}
          </Button>
          {compose && preview && <WorkflowPlanPreview compact graph={preview.graph} />}
          {compose && preview && (pendingPlan ? <>
            <span className="text-caption text-muted-foreground">
              {t($ => $.requirementStart.notAttached)}
              {unassigned > 0 && <> · {t($ => $.requirementStart.assignBeforeAttach, { total: unassigned })}</>}
            </span>
            <Button type="button" size="xs" variant="secondary" onClick={() => setOpen(true)}>
              {t($ => $.requirementStart.completePlan)}
            </Button>
          </> : <span className="text-caption text-success">{t($ => $.requirementStart.ready)}</span>)}
          {localDraft && <span className="text-caption text-muted-foreground">{c.localDraft}</span>}
          {(document || localDraft) && (
            <>
              <span className="text-caption text-muted-foreground">
                {(localDraft?.graph ?? document!.graph).nodes.length} {c.nodeUnit}
                {document?.issueId ? ` · ${c.linkParent}` : ""}
              </span>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={c.remove}
                disabled={remove.isPending || !config.data?.enabled}
                onClick={() => setRemoveConfirm(true)}
              >
                <X className="size-3.5" />
              </Button>
            </>
          )}
        </div>
        {refreshNotice}
        {owner.issueId && document?.activeRevision && document.activeGraph && <IssueExecutionMap
          key={document.id} wsId={wsId} referenceId={document.id} graph={document.activeGraph}
          graphHash={document.activePlanHash} onRefreshGraph={() => {void refs.refetch();}}
          onEdit={config.data?.enabled ? (target) => { setFocus(target); setOpen(true); } : undefined}
          stale={refs.isError} allowConfirm={config.data?.enabled === true && !localDraft?.dirty && (document.activeName == null || document.activeName === document.name) && JSON.stringify(document.graph) === JSON.stringify(document.activeGraph)}/>}
        {storageFailed && <p role="alert" className="mt-2 text-caption text-destructive">{c.cacheFailed}</p>}
        {document && config.data?.enabled === false && (
          <p className="mt-2 text-caption text-muted-foreground">
            {c.disabledHint}
          </p>
        )}
        {feedback && (
          <p
            role="alert"
            className="mt-2 flex items-center gap-1 text-caption text-destructive"
          >
            <AlertCircle className="size-3.5" />
            {feedback}
            <Button variant="link" size="xs" onClick={() => setOpen(true)}>
              {c.edit}
            </Button>
          </p>
        )}
        {open && (
          <WorkflowDialog
            key={scopedDraftKey + (owner.chatSessionId ?? owner.issueId ?? "")}
            wsId={wsId}
            document={document}
            owner={owner}
            contextAddon={<div className="px-4">{refreshNotice}{feedback && <p role="alert" className="bg-destructive/10 py-2 text-caption text-destructive">{feedback}</p>}</div>}
            initialFocus={focus}
            draftScope={editorScope}
            initialDraft={templateDraft}
            composeProjectId={compose?.projectId}
            onClose={closeEditor}
            onSaved={(d) => {
              save(d);
              compose?.onWorkflowSaved();
            }}
            readOnly={!config.data?.enabled}
            executionReadOnly={false}
          />
        )}
        <AlertDialog open={removeConfirm} onOpenChange={setRemoveConfirm}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>{c.remove}</AlertDialogTitle>
              <AlertDialogDescription>{c.detachConfirm}</AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>{c.cancel}</AlertDialogCancel>
              <AlertDialogAction disabled={remove.isPending} onClick={async (event) => {
                event.preventDefault();
                try { await remove.mutateAsync(); } catch { /* Keep confirmation on failure. */ }
              }}>{c.remove}</AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </div>
    ) : null;
  const confirmation = (send: (text: string, planHash: string) => Promise<unknown>) =>
    document?.proposalReady && canConfirm && !localDraft && config.data?.enabled && owner.chatSessionId ? (
      <div className="flex flex-wrap items-center gap-2 px-3 pb-2">
        <Button size="sm" variant="secondary" disabled={confirming} onClick={async () => {
          setConfirming(true);
          try {
            const latest = await workflowApi.get(document.id);
            if (!latest.proposalReady) { setError(c.proposalChanged); return; }
            const execution = await workflowApi.execution(latest.id);
            // New servers expose the reviewed content hash; older responses
            // retain the existing revision fence instead of losing protection.
            if (document.activePlanHash ? execution.planHash !== document.activePlanHash : latest.version !== document.version) {
              setError(c.proposalChanged); return;
            }
            const allowed = execution.state === "unconfirmed" &&
              (!execution.allowedActions || execution.allowedActions.includes("confirm"));
            if (!allowed) { setError(c.proposalChanged); return; }
            const sent = await send(c.confirmPlanMessage, execution.planHash);
            if (sent === false) setError((current) => current || c.confirmationFailed);
          }
          catch { setError(c.confirmationFailed); }
          finally { setConfirming(false); void qc.invalidateQueries({queryKey:workflowKeys.all(wsId)}); }
        }}>{c.confirmPlan}</Button>
        <span className="text-caption text-muted-foreground">{c.adjustPlanHint}</span>
      </div>
    ) : document?.activeRevision && execution.data?.state === "unconfirmed" && config.data?.enabled && owner.chatSessionId && !document.issueId ? (
      <div className="flex flex-wrap items-center gap-2 px-3 pb-2">
        <Button type="button" variant="outline" size="sm" onClick={() => setOpen(true)}>{c.reviewPlan}</Button>
        <span className="text-caption text-muted-foreground">{c.reviewPlanHint}</span>
      </div>
    ) : null;
  const withConfirmation = (send: (text: string, planHash: string) => Promise<unknown>) => <>{ui}{confirmation(send)}</>;
  const decisions = enabled && owner.chatSessionId && document && execution.data
    ? <ChatWorkflowDecisions key={document.id} wsId={wsId} sessionId={owner.chatSessionId} document={document}
        execution={execution.data} stale={refs.isError || execution.isError}
        onRetry={() => {void refs.refetch(); void execution.refetch();}}/>
    : null;
  // Panel turns are bound on the server. An ordinary discussion of unsaved
  // changes has no attachment and can still join a running conversation.
  const resolvingChat = enabled && !!owner.chatSessionId && (refs.isPending || (!!document && config.isPending));
  const queueFollowUp = useMemo(() => {
    if (!enabled || !owner.chatSessionId || !document) return false;
    if (document.panelChat) return true;
    return !!config.data?.enabled && !localDraft?.dirty && !!document.activeRevision &&
      matchesAppliedPlan(document) && validateGraph(document.graph).length === 0;
  }, [enabled, owner.chatSessionId, document, config.data?.enabled, localDraft?.dirty]);
  return { ui, withConfirmation, prepare, clear, document, handleSendError, decisions, resolvingChat, queueFollowUp };
}
function PanelLink({ document }: { document: WorkflowDocument }) {
  const paths = useWorkspacePaths();
  const { t } = useT("workflowOrchestration");
  const template = document.kind === "template";
  const href = template
    ? workflowLibraryHref(paths.settings()) + "&workflowTemplate=" + encodeURIComponent(document.id)
    : document.issueId && paths.issueDetail(issueRouteRef({ id: document.issueId, identifier: null }));
  if (!href) return null;
  return (
    <AppLink className="block truncate px-3 py-2 text-caption text-brand hover:underline" href={href}>
      {template ? t(($) => $.panel.openTemplate) : t(($) => $.panel.parent)} · {document.name}
    </AppLink>
  );
}

export function IssueWorkflowReference({
  wsId,
  issueId,
  parentIssueId,
}: {
  wsId: string;
  issueId: string;
  parentIssueId?: string | null;
}) {
  if (parentIssueId)
    return (
      <ChildIssueWorkflowReference
        wsId={wsId}
        issueId={issueId}
        parentIssueId={parentIssueId}
      />
    );
  return <EditableIssueWorkflowReference wsId={wsId} issueId={issueId} />;
}
function EditableIssueWorkflowReference({
  wsId,
  issueId,
}: {
  wsId: string;
  issueId: string;
}) {
  const attachment = useWorkflowAttachment(
    wsId,
    { issueId },
    `issue:${issueId}`,
  );
  return attachment.ui;
}

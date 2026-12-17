"use client";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ChevronDown,
  GitBranch,
  History,
  FileText,
  Plus,
  AlertCircle,
} from "@multica/ui/icons";
import { ApiError } from "@multica/core/api";
import { createSafeId } from "@multica/core/utils";
import { useAuthStore } from "@multica/core/auth";
import { getCurrentWsId } from "@multica/core/platform";
import {
  workflowFailure,
  type WorkflowProblem,
  workflowApi,
  workflowKeys,
  workflowTemplatesOptions,
  workflowExecutionOptions,
  emptyGraph,
  validateGraph,
  useWorkflowDraftStore,
  restoreWorkflowDraft,
  restorePlanGraph,
  workflowDraftScope,
  type WorkflowEditorDraft,
  type WorkflowDocument,
  type WorkflowGraph,
  type WorkflowOwner,
  type WorkflowRevision,
} from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from "@multica/ui/components/ui/dialog";
import {
  AlertDialog, AlertDialogContent, AlertDialogHeader, AlertDialogTitle,
  AlertDialogDescription, AlertDialogFooter, AlertDialogCancel, AlertDialogAction,
} from "@multica/ui/components/ui/alert-dialog";
import { cn } from "@multica/ui/lib/utils";
import { ProjectPicker } from "../../projects/components/project-picker";
import { useT } from "../../i18n";
import { WorkflowVersionDiff } from "./workflow-version-diff";
import { WorkflowCanvas, type WorkflowFocus } from "./workflow-canvas";
import { handleWorkflowHistoryKey, useWorkflowEditHistory } from "./use-workflow-edit-history";
import { useWorkflowCopy } from "./copy";
import { WorkflowExecutionControls } from "./execution-controls";
import { useExecutionCopy } from "./execution-copy";
import { executionMessage } from "./error-message";

export type { WorkflowEditorDraft } from "@multica/core/seeyon/workflows";
type Props = {
  wsId: string;
  document?: WorkflowDocument;
  owner?: WorkflowOwner;
  template?: boolean;
  readOnly?: boolean;
  executionReadOnly?: boolean;
  initialSnapshot?: WorkflowRevision;
  requestedRevision?: number;
  onRevisionChange?: (revision?: number) => void;
  highlightIssueId?: string;
  initialFocus?: WorkflowFocus;
  nodeActionIssueId?: string;
  contextAddon?: ReactNode;
  initialDraft?: WorkflowEditorDraft;
  onDraftChange?: (draft: WorkflowEditorDraft) => void;
  draftScope?: string;
  composeProjectId?: string;
  onClose: () => void;
  onSaved: (d: WorkflowDocument) => void;
  onTemplateCreated?: (d: WorkflowDocument) => void;
};
export function WorkflowDialog({
  wsId,
  document: initial,
  owner = {},
  template = false,
  readOnly = false,
  executionReadOnly = readOnly,
  initialSnapshot,
  requestedRevision, onRevisionChange,
  highlightIssueId,
  initialFocus,
  nodeActionIssueId,
  contextAddon,
  initialDraft,
  onDraftChange,
  draftScope,
  composeProjectId,
  onClose,
  onSaved,
  onTemplateCreated,
}: Props) {
  const c = useWorkflowCopy();
  const { t: workflowT } = useT("workflowOrchestration");
  const executionCopy = useExecutionCopy();
  const qc = useQueryClient();
  const userId = useAuthStore((state) => state.user?.id);
  const scope = userId
    ? draftScope ?? workflowDraftScope(wsId, userId, `${template ? "template" : "reference"}:${initial?.id ?? owner.chatSessionId ?? owner.issueId ?? "new"}`)
    : undefined;
  // A first Mika send promotes the local template to an addressable draft
  // without remounting the editor. Subsequent edits belong to that draft.
  const lifetime = useMemo(() => ({
    session: scope ? useWorkflowDraftStore.getState().beginEditorSession(scope) : undefined,
    generation: 0,
  }), [scope]);
  const editorSession = lifetime.session;
  useEffect(() => {
    const generation = ++lifetime.generation;
    return () => queueMicrotask(() => {
      if (editorSession && lifetime.generation === generation) useWorkflowDraftStore.getState().endEditorSession(editorSession);
    });
  }, [editorSession, lifetime]);
  const storageFailed = useWorkflowDraftStore((state) => state.storageFailed);
  const [restoredDraft] = useState(() => initialDraft ?? (!readOnly && !initialSnapshot && scope ? restoreWorkflowDraft(useWorkflowDraftStore.getState().editors[scope]) : undefined));
  const [hasLocalCopy, setHasLocalCopy] = useState(!!restoredDraft?.dirty);
  const [doc, setDoc] = useState(
    initial && restoredDraft?.baseVersion != null
      ? { ...initial, version: restoredDraft.baseVersion }
      : initial,
  );
  const edits = useWorkflowEditHistory(() => ({
    name: restoredDraft?.name ?? initial?.name ?? c.unnamed,
    graph: restoredDraft?.graph ?? initial?.graph ?? emptyGraph(),
    projectId: restoredDraft?.projectId ?? initial?.projectId ?? "",
    templateId: restoredDraft?.templateId ?? initial?.sourceTemplateId,
    templateRevision: restoredDraft?.templateRevision ?? initial?.sourceTemplateRevision,
    dirty: restoredDraft?.dirty ?? false,
  }));
  const {name,graph,projectId:draftProjectId,templateId,templateRevision,dirty} = edits.content;
  const resetHistory = edits.reset;
  const [expanded, setExpanded] = useState(restoredDraft?.expanded ?? false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [serverProblems, setServerProblems] = useState<WorkflowProblem[]>([]);
  const [conflict, setConflict] = useState(false);
  const [discardRequested, setDiscardRequested] = useState(false);
  const [reloadRequested, setReloadRequested] = useState(false);
  const [replacement, setReplacement] = useState<{
    graph: WorkflowGraph;
    name: string;
    templateId?: string;
    templateRevision?: number;
  }>();
  const [picker, setPicker] = useState(
    restoredDraft?.picker ?? (!initial && !template),
  );
  const [history, setHistory] = useState<WorkflowRevision[] | null>(null);
  const [internalSnapshot, setInternalSnapshot] = useState<WorkflowRevision | undefined>(initialSnapshot);
  const revisionQuery = useQuery({
    queryKey: [...workflowKeys.all(wsId), "history", doc?.id],
    queryFn: () => workflowApi.revisions(doc!),
    enabled: !!(doc && requestedRevision),
  });
  const snapshot = onRevisionChange
    ? (requestedRevision ? (history ?? revisionQuery.data)?.find(row => row.revision === requestedRevision) : undefined)
    : internalSnapshot;
  const setSnapshot = (next: WorkflowRevision | undefined) => {
    if (onRevisionChange) onRevisionChange(next?.revision);
    else setInternalSnapshot(next);
  };
  const execution = useQuery({
    ...workflowExecutionOptions(wsId, doc?.id ?? ""),
    enabled: !!doc?.id && !!doc.activeRevision && !template && !snapshot,
  });
  const linkedIssueIds = [...new Set(graph.nodes.flatMap((node) => node.issueId ? [node.issueId] : []))].sort();
  const linkedIssues = useQuery({
    queryKey:[...workflowKeys.all(wsId), "issue-facts", linkedIssueIds],
    queryFn:() => workflowApi.issueFacts(linkedIssueIds),
    enabled:!template && !snapshot && !doc?.activeRevision && linkedIssueIds.length > 0,
    staleTime:30_000,
  });
  const issueFacts = doc?.activeRevision ? execution.data?.issueFacts : linkedIssues.data;
  const factsPending = doc?.activeRevision ? execution.isPending : linkedIssues.isPending && linkedIssueIds.length > 0;
  const factsFailed = doc?.activeRevision ? execution.isError : linkedIssues.isError;
  const refetchFacts = doc?.activeRevision ? execution.refetch : linkedIssues.refetch;
  const issueBatch = useMemo(() => template || snapshot ? undefined : {
    facts:issueFacts ?? [], factsById:new Map(issueFacts?.map((fact) => [fact.id,fact])),
    pending:factsPending,failed:factsFailed,retry:() => {void refetchFacts();},
  }, [template, snapshot, issueFacts, factsPending, factsFailed, refetchFacts]);
  const refreshingPlan = !!doc?.activePlanHash && !!execution.data?.planHash && doc.activePlanHash !== execution.data.planHash;
  const unappliedPlan = !!doc && (!doc.activeRevision ||
    JSON.stringify(doc.graph) !== JSON.stringify(doc.activeGraph ?? doc.graph) ||
    (doc.activeName != null && doc.name !== doc.activeName));
  const backups = useWorkflowDraftStore((state) => state.backups);
  const availableBackups = (scope ? backups[scope] ?? [] : []).filter((backup) => restoreWorkflowDraft(backup.draft));
  const [restoreTarget, setRestoreTarget] = useState<{ name: string; graph: WorkflowGraph; projectId?: string; source?: Pick<WorkflowEditorDraft,"templateId"|"templateRevision"> }>();
  const [backupError, setBackupError] = useState(false);
  const confirmRestore = () => {
    if (!restoreTarget || pending) return;
    if (!scope || !useWorkflowDraftStore.getState().backupEditorDraft(scope, {
      documentId: doc?.id, baseVersion: doc?.version, name, graph,
      dirty: true, picker: false, expanded, templateId, templateRevision, projectId,
    })) { setBackupError(true); return; }
    editContent({graph:restorePlanGraph(restoreTarget.graph, doc?.activeGraph ?? graph),name:restoreTarget.name,...restoreTarget.source,
      ...(!projectLocked && restoreTarget.projectId !== undefined ? {projectId:restoreTarget.projectId} : {})});
    setSnapshot(undefined);
    setText(false);
    setPicker(false);
    setRestoreTarget(undefined);
    setBackupError(false);
  };
  const projectLocked = !!(doc?.projectLocked || initial?.projectLocked || (!template && (execution.data?.version ?? 0) > 0));
  const projectId = composeProjectId ?? (projectLocked ? doc?.projectId ?? initial?.projectId : draftProjectId) ?? "";
  const projectRequired = !template && (!doc || doc.projectRequired);
  const projectMissing = projectRequired && !projectId;
  const [text, setText] = useState(false);
  const {
    data: templates = [],
    isLoading,
    isError,
    refetch,
  } = useQuery({ ...workflowTemplatesOptions(wsId), enabled: picker });
  const flushDraft = useRef<() => boolean>(() => true);
  const wasDirty = useRef(dirty);
  // Commit the edit buffer before paint; dismissing/reloading the surface is
  // independent of saving or applying the server document.
  useLayoutEffect(() => {
    const draft = {
      name,
      graph,
      dirty,
      picker,
      expanded,
      templateId,
      templateRevision,
      projectId,
      baseVersion: doc?.version ?? restoredDraft?.baseVersion,
      documentId: doc?.id ?? restoredDraft?.documentId,
    };
    if (!initialSnapshot && scope && dirty) {
      const {picker:_picker, expanded:_expanded, ...content} = draft;
      useWorkflowDraftStore.setState((state) => ({editors:{...state.editors,[scope]:{...content,updatedAt:Date.now()}}}));
    }
    if (wasDirty.current && !dirty && scope && !readOnly && !initialSnapshot && useWorkflowDraftStore.getState().editors[scope]) {
      useWorkflowDraftStore.getState().clearEditorDraft(scope, editorSession);
    }
    wasDirty.current = dirty;
    flushDraft.current = () => !!initialSnapshot || !dirty || (!!scope && useWorkflowDraftStore.getState().setEditorDraft(scope, draft, editorSession));
    const timer = setTimeout(() => { if (flushDraft.current()) setHasLocalCopy(true); }, 300);
    onDraftChange?.(draft);
    return () => clearTimeout(timer);
  }, [
    name,
    graph,
    dirty,
    picker,
    expanded,
    templateId,
    templateRevision,
    projectId,
    doc?.version,
    onDraftChange,
    scope,
    doc?.id,
    readOnly,
    initialSnapshot,
    restoredDraft?.documentId,
    restoredDraft?.baseVersion,
    editorSession,
  ]);
  useEffect(() => {
    const protect = (event: BeforeUnloadEvent) => {
      if (dirty && !flushDraft.current()) {
        event.preventDefault();
        event.returnValue = "";
      }
    };
    window.addEventListener("beforeunload", protect);
    return () => { window.removeEventListener("beforeunload", protect); flushDraft.current(); };
  }, [dirty]);
  useEffect(() => {
    if (
      !initial ||
      (doc && (initial.id !== doc.id || initial.version <= doc.version))
    )
      return;
    if (dirty) {
      if (!doc && initial.id === restoredDraft?.documentId) setDoc({ ...initial, version: restoredDraft.baseVersion ?? initial.version });
      setConflict(true);
      setError(c.conflict);
      return;
    }
    setDoc(initial);
    resetHistory({graph:initial.graph, name:initial.name, projectId:initial.projectId ?? "",
      templateId:initial.sourceTemplateId, templateRevision:initial.sourceTemplateRevision, dirty:false});
  }, [initial, doc, dirty, c.conflict, restoredDraft, resetHistory]);
  const editContent = (patch: Partial<typeof edits.content>, group?:string) => {
    if (pending || readOnly) return;
    edits.edit(patch,group);
    setError("");
    setServerProblems([]);
  };
  const changed = (graph: WorkflowGraph, group?: string) => editContent({graph},group);
  const moveInHistory = (direction:"undo"|"redo") => {
    if (readOnly || snapshot || pending) return;
    edits[direction]();
    setReplacement(undefined);
    setPicker(false);
    setServerProblems([]);
    if (!conflict) setError("");
  };
  const historyControls = {canUndo:edits.canUndo,canRedo:edits.canRedo,undo:()=>moveInHistory("undo"),redo:()=>moveInHistory("redo")};
  const replace = (next: {
    graph: WorkflowGraph;
    name: string;
    templateId?: string;
    templateRevision?: number;
  }) => {
    if (pending) return;
    const graph = structuredClone(next.graph);
    // Every template load requires fresh assignee choices for this plan.
    if (next.templateId) {
      for (const node of graph.nodes) {
        node.assignee = null;
        delete node.issueId;
      }
    }
    editContent({graph,name:next.name,templateId:next.templateId,templateRevision:next.templateRevision,
      dirty:!!(next.templateId || graph.nodes.length || doc)});
    setPicker(false);
    setReplacement(undefined);
  };
  const choose = (next: {
    graph: WorkflowGraph;
    name: string;
    templateId?: string;
    templateRevision?: number;
  }) => {
    if (pending) return;
    if (graph.nodes.length || dirty) setReplacement(next);
    else replace(next);
  };
  const close = () => {
    if (pending) return;
    if (!flushDraft.current()) { setError(c.cacheFailed); setDiscardRequested(true); return; }
    onClose();
  };
  const saved = (d: WorkflowDocument, keepLocalDraft = false) => {
    if (!keepLocalDraft) flushDraft.current = () => true;
    setDoc(d);
    resetHistory({name:d.name,graph:d.graph,projectId:d.projectId ?? "",
      templateId:d.sourceTemplateId ?? templateId,templateRevision:d.sourceTemplateRevision ?? templateRevision,dirty:keepLocalDraft});
    setConflict(false);
    if (scope && !keepLocalDraft) useWorkflowDraftStore.getState().clearEditorDraft(scope, editorSession);
    onSaved(d);
    void qc.invalidateQueries({ queryKey: workflowKeys.all(wsId) });
  };
  // A delayed first save must not navigate back to a closed editor.
  const templateCreated = useRef(onTemplateCreated);
  useLayoutEffect(() => {
    templateCreated.current = onTemplateCreated;
    return () => { templateCreated.current = undefined; };
  }, [onTemplateCreated]);
  const panelDraftKey = useRef<string | undefined>(undefined);
  const save = async (mode: "apply" | "copy" | "draft" | "panel") => {
    const apply = mode === "apply";
    const asCopy = mode === "copy";
    if (pending) return;
    if (!name.trim()) {
      setError(c.requiredTitle);
      return;
    }
    if (apply && projectMissing) {
      setError(c.projectRequired);
      return;
    }
    if (apply && validateGraph(graph, { requireAssignee: !template }).length) {
      setError(c.incomplete);
      return;
    }
    setPending(true);
    setError("");
    try {
      const target = doc ?? (restoredDraft?.documentId && restoredDraft.baseVersion ? { id: restoredDraft.documentId, version: restoredDraft.baseVersion, kind: template ? "template" : "reference" } : undefined);
      // Keep the same key when a template was created but the response was lost.
      if (mode === "panel" && !target) panelDraftKey.current ??= createSafeId();
      const d =
        target && !asCopy
          ? await workflowApi.save(target, name.trim(), graph, template ? undefined : projectId)
          : template
            ? await workflowApi.createTemplate(name.trim(), graph, asCopy ? undefined : panelDraftKey.current)
            : await workflowApi.createReference(
                name.trim(),
                graph,
                asCopy ? {} : owner,
                templateId,
                projectId,
                templateRevision,
              );
      saved(d, apply);
      if (mode === "panel") {
        if (!doc && getCurrentWsId() === wsId) templateCreated.current?.(d);
        return d;
      }
      if (apply) {
        const applied = await workflowApi.action(
          d,
          template ? "publish" : "apply",
        );
        saved(applied);
        onClose();
      } else if (template) onClose();
    } catch (err) {
      const failure = workflowFailure(err);
      const isConflict = err instanceof ApiError && err.status === 409 && failure.error === "workflow_version_conflict";
      setServerProblems(failure.problems);
      setConflict(isConflict);
      setError(
        isConflict
          ? c.conflict
          : failure.error === "published_template_not_found" ? workflowT($ => $.library.templateUnavailable)
          : failure.error === "workflow_project_required" ? c.projectRequired
          : failure.error === "workflow_project_locked" ? c.projectLocked
          : failure.error === "workflow_project_mismatch" ? c.projectMismatch
          : failure.error === "workflow_project_unavailable" ? c.projectUnavailable
          : failure.error === "workflow_disabled"
            ? c.disabledHint
            : failure.problems.length
              ? c.incomplete
              : executionMessage(failure.error ?? "", executionCopy) ?? c.failed,
      );
    } finally {
      setPending(false);
    }
    return undefined;
  };
  const ensureTemplate = async () => {
    if (doc && !dirty) return doc;
    const draft = await save("panel");
    if (!draft) throw new Error("Template draft could not be saved");
    return draft;
  };
  const loadHistory = async () => {
    if (!doc) return;
    try {
      setHistory(await workflowApi.revisions(doc));
    } catch {
      setError(c.unavailable);
    }
  };
  const closeView = () => {
    if (expanded) setExpanded(false);
    else close();
  };
  const currentGraph = snapshot?.graph ?? graph;
  const templatePanel = template && !snapshot && !readOnly ? { workspaceId: wsId, ensureTemplate } : undefined;
  const panel = !snapshot && !template && !readOnly && doc?.issueId && doc.issueId === owner.issueId &&
    doc.activeRevision && execution.data && ["active", "paused"].includes(execution.data.state) ? doc : undefined;
  if (requestedRevision && !snapshot) return <Dialog open onOpenChange={open=>{if(!open)onClose();}}>
    <DialogContent><DialogHeader><DialogTitle>{c.history}</DialogTitle><DialogDescription>
      {revisionQuery.isPending ? c.loading : c.unavailable}
    </DialogDescription></DialogHeader>
    {revisionQuery.isError && <Button variant="outline" onClick={()=>void revisionQuery.refetch()}>{c.retry}</Button>}
    <Button onClick={()=>setSnapshot(undefined)}>{c.close}</Button></DialogContent>
  </Dialog>;
  return (
    <>
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) closeView();
      }}
    >
      <DialogContent
        showCloseButton={false}
        onKeyDown={event => {
          if (!readOnly && !snapshot && !pending && !restoreTarget && !discardRequested && !reloadRequested && !replacement) handleWorkflowHistoryKey(event,historyControls);
        }}
        className={cn(
          "flex flex-col gap-0 overflow-y-auto p-0 md:overflow-hidden",
          expanded
            ? "!h-full !max-h-none !w-full !max-w-none !rounded-none !ring-0"
            : "!h-[94%] !w-[98%] !max-w-[100rem]",
        )}
      >
        <DialogHeader className="shrink-0 gap-1 px-4 py-2">
          <div className="flex items-center gap-2">
            <GitBranch className="size-5 text-brand" />
            <DialogTitle className="text-body-lg">
              {template ? c.templates : c.reference}
            </DialogTitle>
            <span className="ml-auto text-caption text-muted-foreground">
              {snapshot
                ? `${c.version} ${snapshot.revision}`
                : dirty
                  ? c.dirty
                  : doc
                    ? `${c.version} ${doc.version}`
                    : ""}
            </span>
            <Button variant="ghost" size="sm" onClick={closeView}>
              {c.close}
            </Button>
          </div>
          <DialogDescription className="text-caption">
            {template ? c.templateHint : !readOnly && doc?.issueId ? c.editPlanHint : c.plan}
          </DialogDescription>
        </DialogHeader>
        {contextAddon}
        {doc?.activeRevision && !template && !snapshot && <WorkflowExecutionControls wsId={wsId} referenceId={doc.id} execution={execution.data} isPending={execution.isPending} isError={execution.isError} onRetry={() => { void execution.refetch(); }} readOnly={executionReadOnly} allowRecovery={!executionReadOnly || !!nodeActionIssueId} nodeActionIssueId={nodeActionIssueId} dirty={pending || (!readOnly && (dirty || unappliedPlan))} allowConfirm={!readOnly && !!(doc.issueId || doc.chatSessionId)} />}
        {!snapshot && refreshingPlan && !nodeActionIssueId && !dirty &&
          <p role="status" className="px-4 py-1 text-caption text-muted-foreground">{workflowT($ => $.inbox.updating)}</p>}
        {!snapshot && ((dirty && (hasLocalCopy || !scope)) || storageFailed) && (
          <p role={storageFailed ? "alert" : "status"} className={cn("px-4 py-1 text-caption", storageFailed ? "bg-destructive/10 text-destructive" : "text-muted-foreground")}>
            {storageFailed || !scope ? c.cacheFailed : restoredDraft?.dirty ? c.cacheRestored : c.cacheSaved}
          </p>
        )}
        {reloadRequested && doc && (
          <div
            role="alert"
            className="flex items-center justify-between gap-3 border-y bg-warning/10 px-4 py-2 text-body-sm"
          >
            <span>{c.reloadConfirm}</span>
            <div className="flex gap-2">
              <Button
                size="sm"
                variant="outline"
                disabled={pending}
                onClick={() => setReloadRequested(false)}
              >
                {c.cancel}
              </Button>
              <Button size="sm" variant="destructive" disabled={pending} onClick={async () => {
                setPending(true);
                try {
                  flushDraft.current();
                  if (dirty && (!scope || !useWorkflowDraftStore.getState().backupEditorDraft(scope, {
                    documentId: doc.id, baseVersion: doc.version, name, graph,
                    dirty: true, picker, expanded, templateId, templateRevision, projectId,
                  }))) { setError(c.cacheFailed); return; }
                  const latest = await workflowApi.get(doc.id, doc.kind);
                  saved(latest);
                  setReloadRequested(false);
                  setError("");
                } catch { setError(c.unavailable); }
                finally { setPending(false); }
              }}>
                {c.reload}
              </Button>
            </div>
          </div>
        )}
        {error && (
          <div
            role="alert"
            className="flex flex-wrap items-center gap-2 bg-destructive/10 px-4 py-2 text-caption text-destructive"
          >
            <AlertCircle className="size-4" />
            <span className="flex-1">{error}</span>
            {conflict && doc && (
              <>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={pending}
                  onClick={() => setReloadRequested(true)}
                >
                  {c.reload}
                </Button>
                {(template || (!owner.chatSessionId && !owner.issueId)) && (
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={pending}
                    onClick={() => void save("copy")}
                  >
                    {c.saveCopy}
                  </Button>
                )}
              </>
            )}
          </div>
        )}
        <div className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1 px-4 py-1.5">
          <label className="flex min-w-40 flex-1 items-center gap-2 text-caption">
            <span className="shrink-0">{c.name}</span>
            <Input
              className="h-8"
              value={snapshot?.name ?? name}
              disabled={readOnly || !!snapshot || pending}
              onChange={e=>editContent({name:e.target.value},"workflow-name")}
            />
          </label>
          {!template && !snapshot && (
            <div className="flex items-center gap-2 text-caption">
              <span className={projectMissing ? "text-destructive" : undefined}>{c.project}{projectRequired ? " *" : ""}</span>
              <ProjectPicker projectId={projectId || null} disabled={readOnly || pending || projectLocked || composeProjectId !== undefined} onUpdate={(update) => {
                editContent({projectId:update.project_id ?? ""});
              }} />
              <span className="text-muted-foreground">{projectLocked ? (projectId ? c.projectLocked : c.projectLegacy) : !projectId ? c.projectHint : ""}</span>
            </div>
          )}
          {!template && !readOnly && !snapshot && (
            <Button
              variant="outline"
              size="sm"
              disabled={pending}
              onClick={() => setPicker((v) => !v)}
            >
              {c.selectTemplate}
            </Button>
          )}
          {!readOnly && !snapshot && !picker && graph.nodes.length > 0 && (
            <Button variant="ghost" size="sm" disabled={pending} onClick={() => choose({ name: c.unnamed, graph: emptyGraph() })}>{c.clearCanvas}</Button>
          )}
          {!readOnly && !snapshot && doc && dirty && !conflict && (
            <Button variant="ghost" size="sm" disabled={pending} onClick={() => setReloadRequested(true)}>{c.reload}</Button>
          )}
          {doc && (
            <Button
              variant="ghost"
              size="sm"
              disabled={pending}
              onClick={() => void loadHistory()}
            >
              <History className="size-4" />
              {c.history}
            </Button>
          )}
          {snapshot && (
            <Button
              variant="ghost"
              size="sm"
              onClick={() => setText((v) => !v)}
            >
              <FileText className="size-4" />
              {c.viewText}
            </Button>
          )}
          {snapshot && !readOnly && (
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setBackupError(false);
                setRestoreTarget({ name: snapshot.name, graph: snapshot.graph });
              }}
            >
              {c.restore}
            </Button>
          )}
          {snapshot && (
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setSnapshot(undefined);
                setText(false);
              }}
            >
              {c.returnEditor}
            </Button>
          )}
        </div>
        <details className="group shrink-0 border-t text-caption">
          <summary className="flex min-h-9 cursor-pointer list-none items-center gap-2 px-4 py-1.5 [&::-webkit-details-marker]:hidden">
            <ChevronDown className="size-3.5 shrink-0 text-muted-foreground transition-transform group-open:rotate-180" />
            <span className="shrink-0 font-medium">{c.workflowDetails}</span>
            <span className="min-w-0 flex-1 truncate text-muted-foreground">
              {currentGraph.description || c.workflowDetailsHint}
            </span>
          </summary>
          <div className="px-4 pb-2">
            <Textarea
              aria-label={c.workflowDetails}
              className="max-h-32 resize-none overflow-y-auto"
              value={currentGraph.description ?? ""}
              disabled={readOnly || !!snapshot || pending}
              maxLength={4000}
              rows={2}
              placeholder={c.workflowDetailsPlaceholder}
              onChange={(event) => changed({ ...graph, description: event.target.value },"workflow-description")}
            />
            <p className="mt-1 text-muted-foreground">{c.workflowDetailsHint}</p>
          </div>
        </details>
        {!snapshot &&
          doc?.activeRevision &&
          (name !== doc.activeName ||
            JSON.stringify(graph) !==
              JSON.stringify(doc.activeGraph ?? graph)) && (
            <p
              role="status"
              className="border-t bg-warning/10 px-4 py-2 text-caption"
            >
              {template ? workflowT($ => $.library.draftChanged) : c.changed}
            </p>
          )}
        {template && snapshot && <WorkflowVersionDiff old={snapshot.graph} oldName={snapshot.name} current={graph} name={name} />}
        {history && (
          <div className="flex shrink-0 flex-wrap items-center gap-2 border-t px-4 py-2 text-caption">
            <span>{c.chooseVersion}</span>
            {history.length ? (
              history.map((r) => (
                <Button
                  key={r.revision}
                  variant={
                    snapshot?.revision === r.revision ? "secondary" : "ghost"
                  }
                  size="xs"
                  onClick={() => {
                    setSnapshot(r);
                    setText(false);
                  }}
                >
                  {c.version} {r.revision}
                </Button>
              ))
            ) : (
              <span>{c.noHistory}</span>
            )}
            <Button size="xs" variant="ghost" onClick={() => setHistory(null)}>
              {c.close}
            </Button>
          </div>
        )}
        {!readOnly && availableBackups.length > 0 && (
          <details className="shrink-0 border-t px-4 py-2 text-caption">
            <summary className="cursor-pointer text-muted-foreground">{c.backups} ({availableBackups.length})</summary>
            <div className="mt-2 flex max-h-28 flex-wrap gap-2 overflow-y-auto">
              {availableBackups.map((backup) => (
                <Button key={backup.id} size="xs" variant="outline" disabled={pending} onClick={() => {
                  setBackupError(false);
                  setRestoreTarget({ name: backup.draft.name, graph: backup.draft.graph, projectId: backup.draft.projectId,
                    source:{templateId:backup.draft.templateId, templateRevision:backup.draft.templateRevision} });
                }}>
                  {c.recoverDraft}: {backup.draft.name} · {new Date(backup.draft.updatedAt).toLocaleString()}
                </Button>
              ))}
            </div>
          </details>
        )}
        {replacement && (
          <div
            role="alert"
            className="flex items-center gap-2 border-t bg-warning/10 px-4 py-3"
          >
            <p className="mr-auto text-caption">{c.replaceHint}</p>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setReplacement(undefined)}
            >
              {c.cancel}
            </Button>
            <Button size="sm" onClick={() => replace(replacement)}>
              {c.replace}
            </Button>
          </div>
        )}
        {picker && !snapshot && (
          <div className="shrink-0 space-y-2 border-t px-4 py-3">
            <p className="text-caption text-muted-foreground">{c.chooseHint}</p>
            <div className="flex max-h-36 flex-wrap gap-2 overflow-y-auto">
              <Button
                variant="outline"
                onClick={() => {
                  choose({ graph: emptyGraph(), name: c.unnamed });
                }}
              >
                <Plus className="size-4" />
                {c.blank}
              </Button>
              {isLoading ? (
                <span>{c.loading}</span>
              ) : isError ? (
                <Button variant="outline" onClick={() => void refetch()}>
                  {c.retry}
                </Button>
              ) : (
                templates
                  .filter((t) => t.published)
                  .map((t) => (
                    <Button
                      key={t.id}
                      variant="secondary"
                      onClick={() => {
                        choose({
                          graph: t.activeGraph ?? t.graph,
                          name: t.activeName ?? t.name,
                          templateId: t.id,
                          templateRevision: t.activeRevision ?? undefined,
                        });
                      }}
                    >
                      <GitBranch className="size-4" />
                      {t.activeName ?? t.name}
                    </Button>
                  ))
              )}
              {!isLoading &&
                !isError &&
                !templates.some((t) => t.published) && (
                  <span className="self-center text-caption text-muted-foreground">
                    {c.noTemplates}
                  </span>
                )}
            </div>
          </div>
        )}
        {text && snapshot ? (
          <pre className="min-h-0 flex-1 overflow-auto whitespace-pre-wrap border-y p-4 text-body-sm">
            {snapshot.text}
          </pre>
        ) : (
          <WorkflowCanvas
            key={snapshot ? `revision:${snapshot.revision}` : templatePanel ? "template" : panel ? panel.id : readOnly ? doc?.id ?? "read-only" : `${doc?.id ?? "new"}:${doc?.version ?? 0}`}
            wsId={wsId}
            graph={currentGraph}
            panel={templatePanel ? doc : panel}
            templatePanel={templatePanel}
            initialFocus={initialFocus}
            localEdits={dirty || (!template && unappliedPlan)}
            highlightIssueId={highlightIssueId}
            nodeActionIssueId={nodeActionIssueId}
            parentIssueId={doc?.issueId ?? owner.issueId}
            externalProblems={serverProblems}
            onChange={changed}
            editHistory={historyControls}
            readOnly={readOnly || !!snapshot || pending}
            executionReadOnly={executionReadOnly || !!snapshot}
            requireAssignee={!template}
            expanded={expanded}
            onToggleExpanded={() => setExpanded((value) => !value)}
            referenceId={!template && !snapshot ? doc?.id : undefined}
            execution={!template && !snapshot ? execution.data : undefined}
            issueBatch={issueBatch}
            coordinationDisabled={pending || (!readOnly && (dirty || unappliedPlan)) || execution.isError || refreshingPlan}
          />
        )}
        <div className="flex shrink-0 flex-wrap items-center gap-2 border-t px-4 py-2">
          <span className="mr-auto text-caption text-muted-foreground">
            {snapshot
              ? c.historicalVersion
              : template
                ? doc?.published && doc.activeRevision ? `${c.published} · v${doc.activeRevision}` : c.draft
                : doc?.activeRevision
                  ? `${c.active} · ${c.version} ${doc.activeRevision}`
                  : c.noActive}
          </span>
          {!readOnly && !snapshot && (
            <>
              <Button
                variant="outline"
                disabled={pending}
                onClick={() => void save("draft")}
              >
                {pending ? c.pending : c.saveDraft}
              </Button>
              <Button disabled={pending || (!template && !!(doc?.chatSessionId || doc?.issueId) && !dirty && !unappliedPlan)} onClick={() => void save("apply")}>
                {pending ? c.pending : template ? c.publish : c.apply}
              </Button>
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
    <AlertDialog open={discardRequested} onOpenChange={setDiscardRequested}>
      <AlertDialogContent><AlertDialogHeader><AlertDialogTitle>{c.discard}</AlertDialogTitle><AlertDialogDescription>{c.discardHint}</AlertDialogDescription></AlertDialogHeader>
        <AlertDialogFooter><AlertDialogCancel>{c.cancel}</AlertDialogCancel><AlertDialogAction variant="destructive" onClick={onClose}>{c.discard}</AlertDialogAction></AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
    <AlertDialog open={!!restoreTarget} onOpenChange={(open) => { if (!open) setRestoreTarget(undefined); }}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{c.restoreTitle}</AlertDialogTitle>
          <AlertDialogDescription>{c.restoreHint}</AlertDialogDescription>
        </AlertDialogHeader>
        {backupError && <p role="alert" className="text-caption text-destructive">{c.backupFailed}</p>}
        <AlertDialogFooter>
          <AlertDialogCancel>{c.cancel}</AlertDialogCancel>
          <AlertDialogAction onClick={confirmRestore}>{c.preserveRestore}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
    </>
  );
}

"use client";

import { useId, useRef, useState, type ReactNode } from "react";
import { ChevronRight, ArrowRight, Check, FilePlus2, GitBranch, LayoutTemplate, Workflow, Zap } from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import {
  requirementStartHref,
  workflowTemplatesOptions,
  workflowApi,
  workflowKeys,
  type RequirementTemplate,
  useWorkflowIntakeDraft,
  emptyIntake,
  updateWorkflowIntake,
  consumeWorkflowIntake,
  type WorkflowEditorDraft,
  type WorkflowDocument,
  validRequirementDirectorySegment,
  workflowConfigOptions,
  workflowFailure,
  type RequirementStart,
} from "@multica/core/seeyon/workflows";
import { useModalStore } from "@multica/core/modals";
import { useCurrentMember } from "@multica/core/permissions";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogFooter,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";
import { RequirementMikaNotice, useRequirementMikaAccess } from "./requirement-mika";
import { WorkflowPlanPreview } from "./workflow-plan-preview";

import { useAuthStore } from "@multica/core/auth";

import { Input } from "@multica/ui/components/ui/input";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { RAIL_ICON_BUTTON_CLASS } from "../../layout/rail-styles";
import { useT } from "../../i18n";
import { CHAT_COLUMN, CHAT_GUTTER } from "../../chat/components/chat-column";
import { AppLink } from "../../navigation";
import { ProjectPicker } from "../../projects/components/project-picker";

export function RequirementQuickStart({
  wsId,
  slug,
}: {
  wsId: string;
  slug: string;
}) {
  const { setOpenMobile } = useSidebar();
  return (
    <QuickStartEntry
      wsId={wsId}
      slug={slug}
      inSidebar
      onNavigate={() => setOpenMobile(false)}
    />
  );
}

// The workspace landing surface is shared by web and desktop.
export function HomeQuickStart() {
  const workspace = useCurrentWorkspace();
  return workspace ? (
    <QuickStartEntry wsId={workspace.id} slug={workspace.slug} />
  ) : null;
}

function QuickStartEntry({
  wsId,
  slug,
  inSidebar = false,
  onNavigate,
}: {
  wsId: string;
  slug: string;
  inSidebar?: boolean;
  onNavigate?: () => void;
}) {
  const { t } = useT("workflowOrchestration");
  const { role } = useCurrentMember(wsId);
  const enabled = !!wsId && !!role && role !== "guest";
  const { data: config } = useQuery({
    ...workflowConfigOptions(wsId, slug),
    enabled,
  });
  const [open, setOpen] = useState(false);
  if (!enabled || !config?.enabled) return null;
  const label = t(($) => $.requirementStart.quickStart);
  const entry = (
    <Dialog open={open} onOpenChange={setOpen}>
      {inSidebar ? (
        <TooltipHint label={label} side="right">
          <DialogTrigger className={RAIL_ICON_BUTTON_CLASS} aria-label={label}>
            <Zap />
          </DialogTrigger>
        </TooltipHint>
      ) : (
        <DialogTrigger render={<Button size="sm" variant="secondary" />}>
          <Zap className="size-4" />
          {label}
        </DialogTrigger>
      )}
      {open && (
        <QuickStartGuide
          key={wsId}
          wsId={wsId}
          onCancel={() => setOpen(false)}
          onNavigate={() => {
            setOpen(false);
            onNavigate?.();
          }}
        />
      )}
    </Dialog>
  );
  return entry;
}

function QuickStartGuide({
  wsId,
  onCancel,
  onNavigate,
}: {
  wsId: string;
  onCancel: () => void;
  onNavigate: () => void;
}) {
  const { t } = useT("workflowOrchestration");
  const paths = useWorkspacePaths();
  const mika = useRequirementMikaAccess(wsId);
  const query = useQuery({ ...workflowTemplatesOptions(wsId), enabled: mika.state === "ready" });
  const published = (query.data ?? []).filter(
    (item) => item.published && item.activeRevision && item.activeGraph,
  );
  const group = useId();
  const [preference, setPreference] = useState<"template" | "blank">("template");
  // Keep the version the member inspected even if a newer release arrives.
  const [choice, setChoice] = useState<WorkflowDocument>();
  if (!choice && preference === "template" && published[0])
    setChoice(published[0]);
  const stillPublished =
    !!choice && published.some((item) => item.id === choice.id);
  const mode =
    preference === "template" && query.isSuccess && !published.length && !choice
      ? "blank"
      : preference;
  const selected = mode === "template" && stillPublished ? choice : undefined;
  const options =
    choice &&
    stillPublished &&
    !published.some(
      (item) =>
        item.id === choice.id && item.activeRevision === choice.activeRevision,
    )
      ? [choice, ...published]
      : published;
  const versionKey = (item: WorkflowDocument) =>
    item.id + ":" + item.activeRevision;
  return (
    <DialogContent aria-describedby={undefined} className="flex max-h-[min(85%,46rem)] max-w-lg flex-col gap-4 sm:max-w-lg">
      <DialogHeader>
        <DialogTitle>{t(($) => $.requirementStart.quickStart)}</DialogTitle>
      </DialogHeader>
      <div className="min-h-0 space-y-4 overflow-y-auto px-1 pb-1">
        <Button type="button" variant="outline" className="h-auto w-full justify-start gap-3 px-3 py-2.5"
          onClick={() => { onNavigate(); useModalStore.getState().open("create-issue"); }}>
          <FilePlus2 className="size-4 text-muted-foreground" aria-hidden="true"/>
          {t($ => $.requirementStart.createIssue)}
          <ArrowRight className="ms-auto size-4 text-muted-foreground" aria-hidden="true"/>
        </Button>
        {mika.state === "ready" && <>
          <fieldset className="min-w-0 border-t border-surface-border pt-2">
            <legend className="pe-2 text-caption font-medium text-muted-foreground">
              {t($ => $.requirementStart.startWorkflow)}
            </legend>
            <div className="flex flex-wrap gap-1 rounded-lg bg-muted p-1">
              {(["template", "blank"] as const).map(option => {
                if (option === "template" && query.isSuccess && !published.length && !choice) return null;
                const label = option === "template"
                  ? t($ => $.requirementStart.teamTemplate)
                  : t($ => $.requirementStart.blankPlan);
                const Icon = option === "template" ? LayoutTemplate : Workflow;
                return <label key={option}
                  className={`relative flex min-w-fit flex-1 items-center justify-center gap-2 rounded-md px-2.5 py-2 text-body-sm has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-ring ${mode === option ? "bg-surface font-medium text-foreground shadow-surface" : "text-muted-foreground hover:text-foreground"}`}>
                  <input className="absolute inset-0 h-full w-full cursor-pointer opacity-0" type="radio"
                    name={group} value={option} checked={mode === option} onChange={() => setPreference(option)}/>
                  <Icon aria-hidden="true" className="size-4"/>
                  {label}
                  {mode === option && <Check aria-hidden="true" className="size-3.5"/>}
                </label>;
              })}
            </div>
          </fieldset>
          {mode === "template" && (
            <>
              {query.isPending && (
                <p role="status" className="text-caption text-muted-foreground">
                  {t(($) => $.editor.loading)}
                </p>
              )}
              {query.isError && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => void query.refetch()}
                >
                  {t(($) => $.requirementStart.retryTemplates)}
                </Button>
              )}
              {!!published.length && (
                <label className="grid gap-1 text-body-sm">
                  {t(($) => $.editor.templates)}
                  <select
                    className="h-9 min-w-0 rounded-md border border-input bg-surface px-2 text-foreground"
                    value={selected ? versionKey(selected) : ""}
                    onChange={(e) =>
                      setChoice(
                        options.find(
                          (item) => versionKey(item) === e.target.value,
                        ),
                      )
                    }
                  >
                    {!selected && (
                      <option value="">
                        {t(($) => $.editor.selectTemplate)}
                      </option>
                    )}
                    {options.map((item) => (
                      <option key={versionKey(item)} value={versionKey(item)}>
                        {t(($) => $.requirementStart.templateVersion, {
                          name: item.activeName ?? item.name,
                          revision: item.activeRevision,
                        })}
                      </option>
                    ))}
                  </select>
                </label>
              )}
              {choice && !stillPublished && query.isSuccess && (
                <p role="alert" className="text-caption text-destructive">
                  {t(($) => $.library.templateUnavailable)}
                </p>
              )}
              {selected?.activeGraph && (
                <WorkflowPlanPreview graph={selected.activeGraph} intake />
              )}
            </>
          )}
          {mode === "blank" && (
            <p className="text-body-sm text-muted-foreground">{t($ => $.requirementStart.blankPlanHint)}</p>
          )}
        </>}
        {mika.state !== "ready" && <RequirementMikaNotice access={mika} />}
      </div>
      <DialogFooter>
        <Button variant="ghost" onClick={onCancel}>
          {t(($) => $.editor.cancel)}
        </Button>
        {mika.state !== "ready" ? null : mode === "template" && !selected ? (
          <Button disabled>
            {t(($) => $.requirementStart.continueWithMika)}
          </Button>
        ) : (
          <AppLink
            className={buttonVariants({})}
            href={requirementStartHref(paths.chat(), selected?.activeRevision
              ? { id: selected.id, revision: selected.activeRevision } : undefined)}
            onClick={onNavigate}
          >
            {t(($) => $.requirementStart.continueWithMika)}
          </AppLink>
        )}
      </DialogFooter>
    </DialogContent>
  );
}

export function useRequirementStart(
  active: boolean,
  workspaceId: string,
  draftKey: string,
  template?: RequirementTemplate,
) {
  const { t } = useT("workflowOrchestration");
  const userId = useAuthStore((s) => s.user?.id);
  const scope = active && userId ? `${workspaceId}:${userId}:${draftKey}` : "";
  const fields = useWorkflowIntakeDraft(
    (s) => s.draft.entries[scope] ?? emptyIntake,
  );
  const seed = useQuery({
    queryKey: [
      ...workflowKeys.all(workspaceId),
      "intake-template",
      template?.id,
      template?.revision,
    ],
    enabled: !!(active && workspaceId && template),
    queryFn: async (): Promise<WorkflowEditorDraft> => {
      const doc = await workflowApi.get(template!.id, "template");
      if (!doc.published || doc.deletedAt)
        throw new Error("Template unavailable");
      const version =
        doc.activeRevision === template!.revision && doc.activeGraph
          ? { graph: doc.activeGraph, name: doc.activeName ?? doc.name }
          : (await workflowApi.revisions(doc)).find(
              (revision) => revision.revision === template!.revision,
            );
      if (!version) throw new Error("Template revision unavailable");
      return {
        name: version.name,
        graph: {
          ...version.graph,
          nodes: version.graph.nodes.map((node) => ({
            ...node,
            assignee: null,
            issueId: undefined,
          })),
        },
        templateId: doc.id,
        templateRevision: template!.revision,
        picker: false,
        expanded: false,
        dirty: true,
      };
    },
  });
  const [error, setError] = useState<"projectRequired" | "versionRequired" | "moduleInvalid" | "workflowRequired" | "invalid" | "used" | "projectMismatch">();
  const errorId = useId();
  const projectField = useRef<HTMLDivElement>(null);
  const versionField = useRef<HTMLInputElement>(null);
  const moduleDetails = useRef<HTMLDetailsElement>(null);
  const moduleField = useRef<HTMLInputElement>(null);
  const workflowField = useRef<HTMLDivElement>(null);
  const update = (values: Partial<typeof emptyIntake>) => {
    if (scope) updateWorkflowIntake(scope, values);
    setError(undefined);
  };
  const focusProject = () => projectField.current?.querySelector("button")?.focus();
  const validate = () => {
    const version = fields.version.trim();
    const module = fields.module.trim();
    if (!fields.projectId) {
      setError("projectRequired");
      focusProject();
    } else if (!validRequirementDirectorySegment(version)) {
      setError("versionRequired");
      versionField.current?.focus();
    } else if (module && !validRequirementDirectorySegment(module)) {
      setError("moduleInvalid");
      if (moduleDetails.current) moduleDetails.current.open = true;
      moduleField.current?.focus();
    } else {
      setError(undefined);
      return { version, ...(module ? { module } : {}) };
    }
    return null;
  };
  const handleError = (err: unknown) => {
    const code = workflowFailure(err).error;
    if (code === "workflow_requirement_start_invalid" && !validate()) return true;
    const message = code === "workflow_requirement_start_invalid" ? "invalid"
      : code === "workflow_requirement_start_used" || code === "workflow_already_bound" ? "used"
      : code === "workflow_project_mismatch" || code === "workflow_project_unavailable" ? "projectMismatch"
      : code === "workflow_disabled" ? "workflowRequired" : undefined;
    if (message) {
      setError(message);
      if (message === "projectMismatch") focusProject();
    }
    return !!message;
  };
  const invalidProject = error === "projectRequired" || error === "projectMismatch";
  const render = (workflow: ReactNode) =>
    active ? (
      <div className={`${CHAT_GUTTER} shrink-0 pb-2`}>
        <section className={`${CHAT_COLUMN} @container max-h-[40dvh] overflow-y-auto rounded-xl border border-surface-border bg-surface px-4 py-3 text-caption`} aria-label={t(($) => $.requirementStart.details)}>
          <h2 className="mb-2.5 flex items-center gap-2 text-body-sm font-semibold">
            <GitBranch aria-hidden="true" className="size-4 text-muted-foreground" />
            {t(($) => $.requirementStart.details)}
          </h2>
          <div className="grid grid-cols-[minmax(0,1.35fr)_minmax(0,1fr)] items-end gap-3 @lg:flex @lg:gap-5">
            <div ref={projectField} role="group" aria-label={t(($) => $.requirementStart.project)}
              className="grid min-w-0 gap-1 @lg:flex @lg:max-w-[60%] @lg:items-center @lg:gap-2">
              <span className="text-muted-foreground">{t(($) => $.requirementStart.project)} *</span>
              <ProjectPicker projectId={fields.projectId || null}
                tooltip={t(($) => $.requirementStart.project)}
                triggerRender={<button type="button" aria-invalid={invalidProject || undefined}
                  aria-describedby={invalidProject ? errorId : undefined}
                  className="inline-flex h-8 min-w-0 max-w-full items-center gap-1.5 overflow-hidden rounded-md border border-input bg-surface px-2 text-caption hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring aria-invalid:border-destructive" />}
                onUpdate={(p) => update({ projectId: p.project_id ?? "" })} />
            </div>
            <label className="grid min-w-0 gap-1 @lg:flex @lg:items-center @lg:gap-2">
              <span className="text-muted-foreground">{t(($) => $.requirementStart.version)} *</span>
              <Input ref={versionField} required value={fields.version}
                aria-invalid={error === "versionRequired" || undefined} aria-describedby={error === "versionRequired" ? errorId : undefined}
                onChange={(e) => update({ version: e.target.value })} className="h-8 rounded-md bg-surface px-2 text-caption md:text-caption @lg:w-32" />
            </label>
          </div>
          <div className="mt-3 flex flex-wrap items-start gap-x-3 gap-y-1">
            <div ref={workflowField} className="min-w-0 max-w-full">{workflow}</div>
            <details key={scope} ref={moduleDetails} className="group/module min-w-0 max-w-full">
              <summary data-testid="requirement-module-toggle" className="flex min-h-7 max-w-full cursor-pointer list-none items-center gap-1 rounded-sm text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring [&::-webkit-details-marker]:hidden">
                <ChevronRight aria-hidden="true" className="size-3 shrink-0 transition-transform group-open/module:rotate-90" />
                <span className="shrink-0">{t(($) => $.requirementStart.module)}</span>
                {fields.module && <span className="max-w-36 truncate text-foreground group-open/module:hidden" title={fields.module}>{fields.module}</span>}
              </summary>
              <Input ref={moduleField} aria-label={t(($) => $.requirementStart.module)} value={fields.module}
                aria-invalid={error === "moduleInvalid" || undefined} aria-describedby={error === "moduleInvalid" ? errorId : undefined}
                onChange={(e) => update({ module: e.target.value })} className="mt-1 h-7 w-44 max-w-full rounded-md bg-surface px-2 text-caption md:text-caption" />
            </details>
          </div>
          {template && seed.isError && <p role="alert" className="mt-1 text-caption text-destructive">{t(($) => $.library.templateUnavailable)}</p>}
          {error && <p id={errorId} role="alert" className="mt-1 text-caption text-destructive">{t(($) => $.requirementStart[error])}</p>}
        </section>
      </div>
    ) : workflow;
  return {
    active,
    fields,
    render,
    validate,
    handleError,
    templateDraft: seed.data,
    templateLoading: !!template && seed.isLoading,
    templateUnavailable: !!template && seed.isError,
    missingWorkflow: () => {
      setError("workflowRequired");
      workflowField.current?.querySelector("button")?.focus();
    },
    clearError: () => setError(undefined),
    reset: () => {
      if (scope) consumeWorkflowIntake(scope, fields);
      setError(undefined);
    },
  };
}

export function RequirementStartCard({
  value,
  children,
}: {
  value: RequirementStart;
  children: ReactNode;
}) {
  const { t } = useT("workflowOrchestration");
  return (
    <div className="mb-2 rounded-lg border border-brand/20 bg-surface px-3 py-2 text-caption">
      <div className="flex items-center gap-2 font-semibold">
        <GitBranch className="size-3.5 text-brand" />
        {t(($) => $.requirementStart.details)}
      </div>
      <dl className="mt-1.5 flex flex-wrap gap-x-3 gap-y-1">
        <div>
          <dt className="sr-only">{t(($) => $.requirementStart.project)}</dt>
          <dd>{value.project_name || value.project_id}</dd>
        </div>
        <div>
          <dt className="sr-only">{t(($) => $.requirementStart.version)}</dt>
          <dd>{value.version}</dd>
        </div>
        {value.module && (
          <div>
            <dt className="sr-only">{t(($) => $.requirementStart.module)}</dt>
            <dd>{value.module}</dd>
          </div>
        )}
      </dl>
      {children}
    </div>
  );
}

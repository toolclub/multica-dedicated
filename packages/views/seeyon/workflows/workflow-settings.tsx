"use client";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { GitBranch, Plus, MoreHorizontal } from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import {
  workflowApi,
  workflowConfigOptions,
  workflowTemplatesOptions,
  workflowKeys,
  requirementStartHref,
  type WorkflowDocument,
  useWorkflowDraftStore,
  restoreWorkflowDraft,
  workflowDraftScope,
} from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogCancel,
  AlertDialogAction,
} from "@multica/ui/components/ui/alert-dialog";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
} from "@multica/ui/components/ui/dropdown-menu";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { RequirementMikaNotice, useRequirementMikaAccess } from "./requirement-mika";
import { WorkflowPlanPreview } from "./workflow-plan-preview";
import { WorkflowLibraryIssues } from "./workflow-library-issues";
import { WorkflowDialog } from "./workflow-dialog";
import { useWorkflowCopy } from "./copy";
export function WorkflowSettings({
  wsId,
  canManage,
}: {
  wsId: string;
  canManage: boolean;
}) {
  const c = useWorkflowCopy();
  const { t } = useT("workflowOrchestration");
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const configQuery = useQuery(workflowConfigOptions(wsId));
  const config = configQuery.data;
  const requestedView = nav.searchParams.get("workflowView") ?? "templates";
  const view = requestedView === "deleted" || config?.supports_workflow_library === true ? requestedView : "templates";
  const deleted = view === "deleted";
  const source = nav.searchParams.get("sourceTemplate") ?? "";
  const editId = nav.searchParams.get("workflowTemplate");
  const revision = Number(nav.searchParams.get("workflowRevision"));
  const href = (
    next: string,
    editing?: string,
    sourceId?: string,
    rev?: number,
  ) => {
    const params = new URLSearchParams(nav.searchParams);
    for (const key of [
      "workflowView",
      "workflowTemplate",
      "sourceTemplate",
      "workflowRevision",
    ])
      params.delete(key);
    if (next !== "templates") params.set("workflowView", next);
    if (editing) params.set("workflowTemplate", editing);
    if (rev) params.set("workflowRevision", String(rev));
    if (sourceId) params.set("sourceTemplate", sourceId);
    return `${nav.pathname}?${params}`;
  };
  const qc = useQueryClient();
  const userId = useAuthStore((state) => state.user?.id);
  const localDrafts = useWorkflowDraftStore((state) => state.editors);
  const hasLocalDraft = (id: string) =>
    !!(
      userId &&
      restoreWorkflowDraft(
        localDrafts[workflowDraftScope(wsId, userId, `template:${id}`)],
      )
    );
  const [removing, setRemoving] = useState<WorkflowDocument>();
  const [error, setError] = useState("");
  const {
    data: templates = [],
    isLoading,
    isError,
    refetch,
  } = useQuery({
    ...workflowTemplatesOptions(wsId, deleted),
    enabled: !!config?.enabled,
  });
  const hasPublished = view === "templates" && !!config?.enabled && templates.some(row => row.published && row.activeRevision);
  const mika = useRequirementMikaAccess(wsId, hasPublished);
  const [createdId, setCreatedId] = useState<string>();
  const editing =
    editId === "new" ? "new" : templates.find((row) => row.id === editId);
  const setEditing = (item: WorkflowDocument | "new" | null) =>
    nav.push(href("templates", typeof item === "string" ? item : item?.id));
  const mutation = useMutation({
    mutationFn: (action: () => Promise<unknown>) => action(),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: workflowKeys.all(wsId) });
      setError("");
    },
    onError: () => setError(c.failed),
  });
  return (
    <section className="space-y-4" data-testid="workflow-settings">
      <div className="flex items-center justify-between gap-4 rounded-lg border p-4">
        <div>
          <label
            htmlFor="workflow-enabled"
            className="text-body-sm font-medium"
          >
            {c.enable}
          </label>
          <p className="mt-1 text-caption text-muted-foreground">
            {c.enableHint}
          </p>
          {!canManage && (
            <p className="mt-1 text-caption text-muted-foreground">
              {c.adminOnly}
            </p>
          )}
        </div>
        <Switch
          id="workflow-enabled"
          checked={config?.enabled ?? false}
          disabled={!canManage || !config || mutation.isPending}
          onCheckedChange={(value) =>
            mutation.mutate(() => workflowApi.setEnabled(value))
          }
        />
      </div>
      {error && (
        <p role="alert" className="text-caption text-destructive">
          {error}
        </p>
      )}
      {configQuery.isError && <Button variant="outline" onClick={()=>void configQuery.refetch()}>{c.retry}</Button>}
      <nav
        aria-label={t(($) => $.library.title)}
        className="flex flex-wrap gap-2"
      >
        {(["templates", "runs", "mine", "deleted"] as const).map((key) => {
          if ((key === "runs" || key === "mine") && !config?.supports_workflow_library) return null;
          if (!config?.enabled && (key === "templates" || key === "deleted"))
            return null;
          const label =
            key === "templates"
              ? c.templates
              : key === "deleted"
                ? c.deleted
                : key === "runs"
                  ? t(($) => $.library.runs)
                  : t(($) => $.library.mine);
          return (
            <Button
              key={key}
              render={<AppLink href={href(key)} />}
              variant={
                key === view || (view === "completed" && key === "runs")
                  ? "secondary"
                  : "ghost"
              }
              size="sm"
              aria-current={
                view === key || (view === "completed" && key === "runs")
                  ? "page"
                  : undefined
              }
            >
              {label}
            </Button>
          );
        })}
      </nav>
      {view === "runs" || view === "mine" || view === "completed" ? (
        <>
          {view !== "mine" && (
            <div className="flex gap-2">
              {(["runs", "completed"] as const).map((key) => (
                <Button
                  key={key}
                  size="xs"
                  variant={view === key ? "secondary" : "ghost"}
                  render={<AppLink href={href(key, undefined, source)} />}
                >
                  {key === "runs"
                    ? t(($) => $.library.running)
                    : t(($) => $.library.completed)}
                </Button>
              ))}
            </div>
          )}
          <WorkflowLibraryIssues
            allowSave={!!config?.enabled}
            wsId={wsId}
            view={view}
            userId={userId ?? ""}
            templateId={source}
            templateName={templates.find((row) => row.id === source)?.name}
          />
        </>
      ) : (
        config?.enabled && (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                size="sm"
                className="ml-auto"
                onClick={() => setEditing("new")}
              >
                <Plus className="size-4" />
                {c.newTemplate}
                {hasLocalDraft("new") && (
                  <span className="text-caption">· {c.localDraft}</span>
                )}
              </Button>
            </div>
            {hasPublished && mika.state !== "ready" && <RequirementMikaNotice access={mika} offerIssue />}
            {!!editId && !editing && !isLoading && !isError && (
              <p role="alert" className="text-caption text-destructive">
                {t(($) => $.library.templateUnavailable)}
              </p>
            )}
            {isLoading ? (
              <p>{c.loading}</p>
            ) : isError ? (
              <Button variant="outline" onClick={() => void refetch()}>
                {c.retry}
              </Button>
            ) : (
              <div className="grid gap-3 md:grid-cols-2">
                {templates.map((d) => (
                  <article
                    key={d.id}
                    className="rounded-lg border bg-surface p-4"
                  >
                    <div className="flex items-start gap-2">
                      <GitBranch className="size-5 shrink-0 text-brand" />
                      <div className="min-w-0 flex-1">
                        <h3 className="truncate text-body-sm font-semibold">
                          {d.published ? d.activeName ?? d.name : d.name}
                        </h3>
                        <p className="mt-1 text-caption text-muted-foreground">
                          {deleted
                            ? c.deleted
                            : d.published
                              ? `${c.published} · v${d.activeRevision}`
                              : c.draft}{" "}
                          · {((d.published ? d.activeGraph : null) ?? d.graph).nodes.length} {c.nodeUnit}
                        </p>
                        {d.published && d.activeGraph && (d.name !== (d.activeName ?? d.name) || JSON.stringify(d.graph)!==JSON.stringify(d.activeGraph)) &&
                          <p className="text-caption text-muted-foreground">{t($=>$.library.draftChanged)}</p>}
                        {hasLocalDraft(d.id) && (
                          <p className="mt-1 text-caption text-brand">
                            {c.localDraft}
                          </p>
                        )}
                      </div>
                      <DropdownMenu>
                        <DropdownMenuTrigger
                          render={
                            <Button
                              variant="ghost"
                              size="icon-xs"
                              aria-label={c.edit}
                            />
                          }
                        >
                          <MoreHorizontal className="size-4" />
                        </DropdownMenuTrigger>
                        <DropdownMenuContent>
                          {deleted ? (
                            <DropdownMenuItem
                              onClick={() =>
                                mutation.mutate(() =>
                                  workflowApi.action(d, "restore"),
                                )
                              }
                            >
                              {c.restore}
                            </DropdownMenuItem>
                          ) : (
                            <>
                              <DropdownMenuItem onClick={() => setEditing(d)}>
                                {c.edit}
                              </DropdownMenuItem>
                              <DropdownMenuItem
                                onClick={() =>
                                  mutation.mutate(() =>
                                    workflowApi.createTemplate(
                                      `${d.name} (${c.copy})`,
                                      d.graph,
                                    ),
                                  )
                                }
                              >
                                {c.copy}
                              </DropdownMenuItem>
                              {d.published && (
                                <DropdownMenuItem
                                  onClick={() =>
                                    mutation.mutate(() =>
                                      workflowApi.action(d, "unpublish"),
                                    )
                                  }
                                >
                                  {c.unpublish}
                                </DropdownMenuItem>
                              )}
                              <DropdownMenuItem onClick={() => setRemoving(d)}>
                                {c.delete}
                              </DropdownMenuItem>
                            </>
                          )}
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                    {!deleted && (
                      <WorkflowPlanPreview
                        graph={
                          d.published && d.activeGraph ? d.activeGraph : d.graph
                        }
                      />
                    )}
                    <div className="mt-3 flex flex-wrap items-center gap-2">
                      {!deleted && d.published && d.activeRevision && mika.state === "ready" && (
                        <Button
                          size="sm"
                          render={
                            <AppLink
                              href={requirementStartHref(paths.chat(), {
                                id: d.id,
                                revision: d.activeRevision,
                              })}
                            />
                          }
                        >
                          {t(($) => $.library.useTemplate)}
                        </Button>
                      )}
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() =>
                          deleted
                            ? mutation.mutate(() =>
                                workflowApi.action(d, "restore"),
                              )
                            : setEditing(d)
                        }
                      >
                        {deleted ? c.restore : c.edit}
                      </Button>
                      {!deleted && config?.supports_workflow_library && (
                        <AppLink
                          className="text-caption text-muted-foreground hover:underline"
                          href={href("runs", undefined, d.id)}
                        >
                          {t(($) => $.library.templateUses)}
                        </AppLink>
                      )}
                    </div>
                  </article>
                ))}
                {!templates.length && (
                  <p className="py-4 text-body-sm text-muted-foreground">
                    {c.noItems}
                  </p>
                )}
              </div>
            )}
          </>
        )
      )}
      {editing && (
        <WorkflowDialog
          key={editing === "new" || editing.id === createdId ? "new" : editing.id}
          wsId={wsId}
          template
          document={editing === "new" ? undefined : editing}
          requestedRevision={
            editing !== "new" && Number.isSafeInteger(revision) && revision > 0
              ? revision
              : undefined
          }
          onRevisionChange={(value) =>
            nav.push(href("templates", editId ?? undefined, undefined, value))
          }
          onTemplateCreated={(draft) => {
            // Replace the placeholder route without losing the first message or
            // its attachments while creation and delivery are in flight.
            qc.setQueryData(workflowTemplatesOptions(wsId).queryKey, (rows = []) =>
              rows.some(row => row.id === draft.id) ? rows : [draft, ...rows],
            );
            setCreatedId(draft.id);
            nav.replace(href("templates", draft.id));
          }}
          onClose={() => setEditing(null)}
          onSaved={() =>
            void qc.invalidateQueries({ queryKey: workflowKeys.all(wsId) })
          }
        />
      )}
      <AlertDialog
        open={!!removing}
        onOpenChange={(open) => {
          if (!open) setRemoving(undefined);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{c.delete}</AlertDialogTitle>
            <AlertDialogDescription>{c.deleteHint}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{c.cancel}</AlertDialogCancel>
            <AlertDialogAction
              disabled={mutation.isPending}
              onClick={async (event) => {
                event.preventDefault();
                if (!removing) return;
                try {
                  await mutation.mutateAsync(() =>
                    workflowApi.remove(removing),
                  );
                  setRemoving(undefined);
                } catch {
                  /* Preserve the confirmation on failure. */
                }
              }}
            >
              {c.delete}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  );
}

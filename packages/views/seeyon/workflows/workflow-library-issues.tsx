import { useInfiniteQuery } from "@tanstack/react-query";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { workflowApi, workflowKeys } from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { AppLink } from "../../navigation";
import { ReviewWait } from "./review-wait";
import { SaveWorkflowTemplate } from "./save-workflow-template";
import { useT } from "../../i18n";

export function WorkflowLibraryIssues({
  wsId,
  view,
  userId,
  templateId,
  templateName,
  allowSave,
}: {
  wsId: string;
  view: "mine" | "runs" | "completed";
  allowSave: boolean;
  userId: string;
  templateId: string;
  templateName?: string;
}) {
  const { t } = useT("workflowOrchestration");
  const paths = useWorkspacePaths();
  const query = useInfiniteQuery({
    queryKey: [...workflowKeys.all(wsId), "library", view, userId, templateId],
    initialPageParam: "",
    queryFn: ({ pageParam }) =>
      workflowApi.library(view, templateId, pageParam),
    getNextPageParam: (last) => last.next || undefined,
    refetchInterval: 30_000,
  });
  const items = query.data?.pages.flatMap((page) => page.items) ?? [];
  return (
    <section
      aria-label={t(($) => (view === "mine" ? $.library.mine : $.library.runs))}
      className="space-y-3"
    >
      {templateId && (
        <h3 className="font-medium">
          {templateName ?? t(($) => $.library.templateUses)}
        </h3>
      )}
      {query.isPending && <p>{t(($) => $.editor.loading)}</p>}
      {query.isError && (
        <Button variant="outline" onClick={() => void query.refetch()}>
          {t(($) => $.editor.retry)}
        </Button>
      )}
      {query.isSuccess && !items.length && (
        <p className="text-body-sm text-muted-foreground">
          {t(($) => (view === "mine" ? $.library.noMine : $.library.noRuns))}
        </p>
      )}
      <ul className="divide-y">
        {items.map((row) => (
          <li key={row.issue_id}>
            <AppLink
              className="block rounded-md px-2 py-3 hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring"
              href={paths.issueDetail(issueRouteRef({ id: row.issue_id, identifier: row.identifier }))}
            >
              {view === "mine" && <span className="me-2 inline-flex flex-wrap items-center gap-2 text-caption text-brand">
                {row.state === "review" ? t($ => $.library.needsReview) : t($ => $.library.needsWork)}
                {row.state === "review" && <ReviewWait since={row.in_review_at}/>}
              </span>}
              <span className="text-caption text-muted-foreground">
                {row.identifier}
              </span>{" "}
              {row.title}
              <small className="block text-caption text-muted-foreground">
                {view === "mine"
                  ? row.parent_title
                  : t(($) =>
                      row.state === "paused"
                        ? $.library.paused
                        : row.state === "completed"
                          ? $.library.completed
                          : $.library.running,
                    )}
                {row.round > 0 && (
                  <> · {t(($) => $.library.round, { count: row.round })}</>
                )}
                {row.source_template_revision && (
                  <>
                    {" "}
                    ·{" "}
                    {t(($) => $.library.fromVersion, {
                      version: row.source_template_revision,
                    })}
                  </>
                )}
              </small>
            </AppLink>
            {view === "completed" && allowSave && (
              <SaveWorkflowTemplate wsId={wsId} referenceId={row.document_id} />
            )}
          </li>
        ))}
      </ul>
      {query.hasNextPage && (
        <Button
          variant="outline"
          disabled={query.isFetchingNextPage}
          onClick={() => void query.fetchNextPage()}
        >
          {t(($) => $.library.more)}
        </Button>
      )}
    </section>
  );
}

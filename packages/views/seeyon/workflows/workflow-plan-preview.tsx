import type { WorkflowGraph } from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { useT } from "../../i18n";

export function WorkflowPlanPreview({
  graph,
  intake = false,
  compact = false,
}: {
  graph: WorkflowGraph;
  intake?: boolean;
  compact?: boolean;
}) {
  const { t } = useT("workflowOrchestration");
  const targets = new Set(
    graph.edges
      .filter((edge) => edge.kind === "dependency")
      .map((edge) => edge.target),
  );
  const first = graph.nodes.filter((node) => !targets.has(node.id));
  const checks = graph.nodes.filter(
    (node) => node.requiresConfirmation || node.assignee?.type === "member",
  );
  if (!graph.nodes.length) return null;
  const overview = (
    <dl className="grid gap-x-5 gap-y-2 sm:grid-cols-2">
      <div>
        <dt className="mb-0.5 text-caption text-muted-foreground">{t(($) => $.library.first)}</dt>
        <dd>{first.map((node) => node.title).join(" / ") || "—"}</dd>
      </div>
      {checks.length > 0 && (
        <div>
          <dt className="mb-0.5 text-caption text-muted-foreground">{t(($) => $.library.checkpoints)}</dt>
          <dd>{checks.map((node) => node.title).join(" / ")}</dd>
        </div>
      )}
    </dl>
  );
  const steps = (
    <dl className="mt-2 grid gap-2">
      {graph.nodes.map((node) => (
        <div key={node.id}>
          <dt className="font-medium">{node.title}</dt>
          {!intake && <dd>{node.assignee?.name || t(($) => $.library.unassigned)}</dd>}
          {node.deliverable && (
            <dd>
              {t(($) => $.editor.deliverable)} · {node.deliverable}
            </dd>
          )}
          {node.acceptance && (
            <dd>
              {t(($) => $.editor.acceptance)} · {node.acceptance}
            </dd>
          )}
        </div>
      ))}
    </dl>
  );
  if (compact) return (
    <Popover>
      <PopoverTrigger render={<Button type="button" variant="ghost" size="xs" className="px-1.5 text-muted-foreground" />}
        aria-label={t(($) => $.library.preview)}>
        {t(($) => $.editor.preview)}
      </PopoverTrigger>
      <PopoverContent align="start" className="max-h-[min(60dvh,var(--available-height))] w-80 max-w-[calc(100vw-2rem)] overflow-y-auto break-words text-caption">
        <PopoverTitle>{t(($) => $.library.preview)}</PopoverTitle>
        {overview}
        {steps}
      </PopoverContent>
    </Popover>
  );
  return (
    <>
      {intake && (
        <div className="text-body-sm">
          {overview}
        </div>
      )}
      <details className="mt-2 text-caption">
        <summary className="cursor-pointer text-muted-foreground">
          {t(($) => $.library.preview)}
        </summary>
        {!intake && <div className="mt-2">{overview}</div>}
        {steps}
      </details>
    </>
  );
}

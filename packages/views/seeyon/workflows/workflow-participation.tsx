"use client";

import type { WorkflowExecution, WorkflowGraph } from "@multica/core/seeyon/workflows";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";

export function WorkflowParticipation({ graph, execution }: {
  graph: WorkflowGraph;
  execution: WorkflowExecution;
}) {
  const { t } = useT("workflowOrchestration");
  const paths = useWorkspacePaths();
  const rows = execution.participation;
  if (!rows) return null;

  const totals = rows.reduce((sum, row) => ({
    accepts: sum.accepts + row.memberAccepts,
    reworks: sum.reworks + row.memberReworks,
    delegated: sum.delegated + row.agentAccepts + row.agentReworks,
  }), { accepts: 0, reworks: 0, delegated: 0 });
  const titles = new Map(graph.nodes.map(node => [node.id, node.title]));
  const order = new Map(graph.nodes.map((node, index) => [node.id, index]));
  const byStep = [...rows].sort((a, b) =>
    (order.get(a.nodeId) ?? Infinity) - (order.get(b.nodeId) ?? Infinity));
  const issueIds = new Map(execution.nodes.map(node => [node.nodeId, node.issueId]));

  return <details className="border-t border-surface-border px-3 py-2 text-caption" data-testid="workflow-participation">
    <summary className="cursor-pointer font-medium">
      {t($ => $.participation.title)} · {t($ => $.participation.summary, totals)}
    </summary>
    {rows.length > 0 && <div className="mt-2 overflow-x-auto">
      <table className="w-full text-start tabular-nums">
        <thead className="text-muted-foreground">
          <tr>
            <th scope="col" className="pb-1 text-start">{t($ => $.participation.node)}</th>
            <th scope="col">{t($ => $.participation.accepts)}</th>
            <th scope="col">{t($ => $.participation.reworks)}</th>
            <th scope="col">{t($ => $.participation.agentAccepts)}</th>
            <th scope="col">{t($ => $.participation.agentReworks)}</th>
          </tr>
        </thead>
        <tbody>{byStep.map(row => {
          const issueId = issueIds.get(row.nodeId);
          const title = titles.get(row.nodeId) ?? row.nodeId;
          return <tr key={row.nodeId} className="border-t border-surface-border text-center">
            <th scope="row" className="py-1 text-start font-normal">{issueId
              ? <AppLink href={paths.issueDetail(issueRouteRef({ id: issueId, identifier: null }))} className="text-brand hover:underline">{title}</AppLink>
              : title}</th>
            <td>{row.memberAccepts}</td><td>{row.memberReworks}</td>
            <td>{row.agentAccepts}</td><td>{row.agentReworks}</td>
          </tr>;
        })}</tbody>
      </table>
    </div>}
    <p className="mt-2 text-muted-foreground">{t($ => $.participation.source)}</p>
  </details>;
}

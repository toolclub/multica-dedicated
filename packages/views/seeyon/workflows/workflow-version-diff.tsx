import type {
  WorkflowGraph,
  WorkflowNode,
} from "@multica/core/seeyon/workflows";
import { useT } from "../../i18n";

export function WorkflowVersionDiff({
  old,
  current,
  oldName,
  name,
}: {
  old: WorkflowGraph;
  current: WorkflowGraph;
  oldName: string;
  name: string;
}) {
  const { t } = useT("workflowOrchestration");
  const before = new Map(old.nodes.map((n) => [n.id, n]));
  const after = new Map(current.nodes.map((n) => [n.id, n]));
  const rows: { field: string; before: string; after: string }[] = [];
  function change(field: string, a: string | undefined, b: string | undefined) {
    if ((a ?? "") !== (b ?? ""))
      rows.push({ field, before: a ?? "", after: b ?? "" });
  }
  change(
    t(($) => $.editor.name),
    oldName,
    name,
  );
  change(
    t(($) => $.editor.workflowDetails),
    old.description,
    current.description,
  );
  for (const id of new Set([...before.keys(), ...after.keys()])) {
    const a = before.get(id),
      b = after.get(id);
    const title = b?.title || a?.title || id;
    if (!a || !b) {
      change(
        t(($) => $.editor.node),
        a?.title,
        b?.title,
      );
      continue;
    }
    change(
      t(($) => $.editor.title),
      a.title,
      b.title,
    );
    for (const key of ["description", "deliverable", "acceptance"] as const)
      change(title + " · " + t(($) => $.editor[key]), a[key], b[key]);
    const actor = (n: WorkflowNode) => n.assignee?.name || n.assignee?.id;
    if (
      a.assignee?.id !== b.assignee?.id ||
      a.assignee?.type !== b.assignee?.type
    ) {
      rows.push({
        field: title + " · " + t(($) => $.editor.assignee),
        before: actor(a) ?? "",
        after: actor(b) ?? "",
      });
    }
    change(
      title + " · " + t(($) => $.library.checkpoints),
      a.requiresConfirmation ? "✓" : undefined,
      b.requiresConfirmation ? "✓" : undefined,
    );
  }
  const edges = (graph: WorkflowGraph) =>
    new Map(
      graph.edges.map((edge) => [
        JSON.stringify([edge.source, edge.target, edge.kind, edge.label ?? ""]),
        (graph.nodes.find((n) => n.id === edge.source)?.title ?? edge.source) +
          " → " +
          (graph.nodes.find((n) => n.id === edge.target)?.title ??
            edge.target) +
          (edge.label ? " · " + edge.label : ""),
      ]),
    );
  const oldEdges = edges(old),
    newEdges = edges(current);
  for (const id of new Set([...oldEdges.keys(), ...newEdges.keys()]))
    if (!oldEdges.has(id) || !newEdges.has(id))
      change(
        t(($) => $.editor.connection),
        oldEdges.get(id),
        newEdges.get(id),
      );
  return (
    <details className="max-h-52 shrink-0 overflow-auto border-t px-4 py-2 text-caption">
      <summary className="cursor-pointer">
        {t(($) => $.library.compare)} ({rows.length})
      </summary>
      {!!rows.length && (
        <table className="w-full text-left">
          <thead>
            <tr>
              <th>{t(($) => $.library.change)}</th>
              <th>{t(($) => $.library.historical)}</th>
              <th>{t(($) => $.library.currentDraft)}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r, i) => (
              <tr key={i} className="border-t">
                <td>{r.field}</td>
                <td className="whitespace-pre-wrap break-words p-1">
                  {r.before || "—"}
                </td>
                <td className="whitespace-pre-wrap break-words p-1">
                  {r.after || "—"}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </details>
  );
}

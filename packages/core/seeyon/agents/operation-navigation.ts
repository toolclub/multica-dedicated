import type { PlazaOperation } from "./schema";

// Selection refreshes a row's data, never its position. Creation time also
// keeps polling and progress updates from moving records between clicks.
export function operationNavigationItems(
  items: PlazaOperation[],
  active?: PlazaOperation,
): PlazaOperation[] {
  const byId = new Map(items.map((item) => [item.id, item]));
  if (active) byId.set(active.id, active);
  const created = (op: PlazaOperation) => Date.parse(op.createdAt) || 0;
  return [...byId.values()].sort(
    (a, b) => created(b) - created(a) || b.id.localeCompare(a.id),
  );
}

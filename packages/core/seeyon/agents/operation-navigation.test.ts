// @vitest-environment node
import { expect, it } from "vitest";
import { operationSchema } from "./schema";
import { operationNavigationItems } from "./operation-navigation";
const op = (id: string, created_at: string, updated_at = created_at) =>
  operationSchema.parse({
    id,
    created_at,
    updated_at,
    workspace_id: "ws",
    owner_id: "me",
    kind: "install",
    state: "completed",
    selection: { name: id, runtime_id: "rt", local_root: "/work" },
  });
it("orders by creation and updates selected rows in place even when activity order changes", () => {
  const older = op("old", "2026-11-01T00:00:00Z", "2026-11-03T00:00:00Z");
  const newer = op("new", "2026-11-02T00:00:00Z");
  const items = [older, newer];
  const selected = {
    ...older,
    state: "failed",
    updatedAt: "2026-11-04T00:00:00Z",
  };
  const result = operationNavigationItems(items, selected);
  expect(result.map((x) => x.id)).toEqual(["new", "old"]);
  expect(result[1]).toBe(selected);
  expect(items).toEqual([older, newer]);
  expect(
    operationNavigationItems([newer, older], newer).map((x) => x.id),
  ).toEqual(["new", "old"]);
});
it("includes an unlisted operation once and resolves equal or absent timestamps deterministically", () => {
  const a = op("a", "");
  const b = op("b", "");
  const recent = op("recent", "2026-11-02T00:00:00Z");
  expect(operationNavigationItems([a, b], recent).map((x) => x.id)).toEqual([
    "recent",
    "b",
    "a",
  ]);
  expect(operationNavigationItems([a, b], a)).toHaveLength(2);
});

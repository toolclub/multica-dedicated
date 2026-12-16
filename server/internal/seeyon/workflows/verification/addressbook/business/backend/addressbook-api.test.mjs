import assert from "node:assert/strict";
import { test } from "node:test";
import { search } from "./addressbook-api.mjs";
const ask = (department, flag, q = "", viewer = "team") =>
  search(new URLSearchParams({ department, includeChildren: flag, q }), viewer);
test("only the selected department by default", () =>
  assert.deepEqual(
    ask("engineering", "false").people.map((p) => p.id),
    ["a"],
  ));
test("descendants included without sibling or inactive users", () =>
  assert.deepEqual(
    ask("engineering", "true", "林").people.map((p) => p.id),
    ["a", "b"],
  ));
test("unreadable siblings and other tenants are forbidden", () => {
  for (const dept of ["sales", "external", "platform"])
    assert.equal(ask(dept, "true").status, 403);
});
test("unknown or missing scope cannot become a global search", () => {
  for (const dept of ["", "missing"])
    assert.equal(ask(dept, "true").status, 400);
});
test("invalid child selector is rejected", () =>
  assert.equal(ask("engineering", "1").status, 400));
test("independent authorized account can select sibling", () =>
  assert.deepEqual(
    ask("sales", "false", "", "platform-admin").people.map((p) => p.id),
    ["c"],
  ));

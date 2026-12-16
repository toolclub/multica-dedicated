import { test } from "node:test";
import assert from "node:assert/strict";
import { render, searchParams } from "./addressbook-ui.mjs";
test("reworked UI tells users the actual department and whether its children are included", () => {
  const dept = [{ id: "engineering", name: "研发部" }];
  for (const [flag, scope] of [
    [false, "仅本部门"],
    [true, "包含下级部门"],
  ]) {
    const html = render(
      searchParams({ department: "engineering", includeChildren: flag }),
      dept,
      { status: 200, people: [] },
    );
    assert.ok(
      html.includes(
        '<p id="search-scope">当前范围：研发部 · ' + scope + "</p>",
      ),
    );
  }
});

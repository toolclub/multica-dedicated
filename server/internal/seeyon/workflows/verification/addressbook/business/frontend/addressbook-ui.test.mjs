import assert from "node:assert/strict";
import { test } from "node:test";
import { render, searchParams } from "./addressbook-ui.mjs";
const depts = [{ id: "engineering", name: "研发部" }];
test("form keeps the selected department, term and child flag", () => {
  const p = searchParams({
    department: "engineering",
    q: " 林 ",
    includeChildren: true,
  });
  assert.equal(p.get("q"), "林");
  const h = render(p, depts, { status: 200, people: [] });
  assert.match(h, /engineering" selected/);
  assert.match(h, /value="true" checked/);
  assert.match(h, /当前范围内没有匹配/);
});
test("empty or denied scope displays a clear response", () => {
  assert.match(
    render(new URLSearchParams(), depts, { status: 400 }),
    /请选择有效部门/,
  );
  assert.match(
    render(new URLSearchParams(), depts, { status: 403 }),
    /没有该部门/,
  );
});
test("names and query text are rendered as text", () => {
  const name = "<em>林</em>";
  const h = render(
    searchParams({ department: "engineering", q: name }),
    depts,
    { status: 200, people: [{ id: "p", name }] },
  );
  assert.ok(!h.includes("<em>"));
  assert.match(h, /&lt;em&gt;林/);
});

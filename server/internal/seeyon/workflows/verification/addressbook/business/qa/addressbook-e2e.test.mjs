import assert from "node:assert/strict";
import fs from "node:fs";
import { once } from "node:events";
import { after, before, test } from "node:test";
import { createServer } from "./addressbook-api.mjs";
import { render, searchParams } from "./addressbook-ui.mjs";
let server, origin;
before(async () => {
  server = createServer(render);
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  origin = "http://127.0.0.1:" + server.address().port;
});
after(async () => {
  await new Promise((res) => server.close(res));
});
const req = (path, opts, viewer = "team") =>
  fetch(origin + path + "?" + searchParams(opts), {
    headers: { "x-fixture-viewer": viewer },
  });
test("end-to-end frontend request through real HTTP returns only selected department", async () => {
  const response = await req("/api/people", {
    department: "engineering",
    q: "林",
  });
  assert.equal(response.status, 200);
  assert.deepEqual(
    (await response.json()).people.map((p) => p.id),
    ["a"],
  );
});
test("rendered results add child, exclude sibling, inactive and foreign matches", async () => {
  const response = await req("/", {
    department: "engineering",
    q: "林",
    includeChildren: true,
  });
  assert.equal(response.status, 200);
  const html = await response.text();
  assert.match(html, /data-person="a"/);
  assert.match(html, /data-person="b"/);
  for (const id of ["c", "d", "e"])
    assert.ok(!html.includes('data-person="' + id + '"'));
  fs.writeFileSync("addressbook-preview.html", html);
});
test("server denies sibling scope even when a client fabricates form values", async () => {
  const response = await req("/", {
    department: "sales",
    includeChildren: true,
  });
  assert.equal(response.status, 403);
  assert.match(await response.text(), /没有该部门/);
});
test("no department, unknown department, empty results and permitted peer are distinct", async () => {
  for (const department of ["", "missing"])
    assert.equal((await req("/api/people", { department })).status, 400);
  assert.deepEqual(
    (
      await (
        await req("/api/people", { department: "engineering", q: "不存在" })
      ).json()
    ).people,
    [],
  );
  assert.deepEqual(
    (
      await (
        await req("/api/people", { department: "sales" }, "platform-admin")
      ).json()
    ).people.map((p) => p.id),
    ["c"],
  );
});

if (process.env.ADDRESSBOOK_VERIFY_SCOPE_SUMMARY === "1") {
  test("deployed frontend includes the accepted rework scope caption", async () => {
    const page = await req("/", {
      department: "engineering",
      includeChildren: true,
    });
    assert.match(
      await page.text(),
      /<p id="search-scope">当前范围：研发部 · 包含下级部门<\/p>/,
    );
  });
}

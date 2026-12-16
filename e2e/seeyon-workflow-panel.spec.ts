import { test, expect, type Page } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test.skip(process.env.MULTICA_RUN_WORKFLOW_PANEL !== "1", "Requires the isolated LDAP address book fixture");
test.use({
  channel: process.env.MULTICA_E2E_BROWSER_CHANNEL,
  locale: "zh-CN",
  viewport: { width: 1480, height: 960 },
});

type Step = { node_id: string; issue_id: string; state: string; round: number };
type Execution = { nodes: Step[]; state: string; plan_hash: string; version: number };
async function setup(page: Page, origin: string, fromTemplate = false) {
  const commit = process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT;
  expect(commit).toMatch(/^[0-9a-f]{40}$/);
  expect(["localhost", "127.0.0.1"]).toContain(new URL(origin).hostname);
  expect(origin).toBe(process.env.NEXT_PUBLIC_API_URL);
  for (const [url, key, value] of [
    ["/health", "commit", commit],
    ["/build-info.json", "source_commit", commit],
    ["/api/config", "auth_provider", "ldap"],
  ] as const) {
    expect((await (await page.request.get(url)).json())[key]).toBe(value);
  }
  const api = new TestApiClient();
  const { user } = await api.loginLDAP("admin", "admin", { waitForRateLimit: true });
  const slug = process.env.MULTICA_NODE_COLLAB_WORKSPACE!;
  const workspace = (await api.getWorkspaces()).find((w) => w.slug === slug)!;
  api.setWorkspaceId(workspace.id);
  api.setWorkspaceSlug(slug);
  async function json(path: string, data?: unknown) {
    const response = await api.request(
      path,
      data ? { method: "POST", body: JSON.stringify(data) } : { method: "GET" },
    );
    expect(response.ok, path + " " + response.status + (response.ok ? "" : await response.text())).toBe(true);
    return response.json();
  }
  const tag = Date.now().toString(36);
  const project = await api.createProject("通讯录流程面板 " + tag);
  const me = { type: "member", id: user.id };
  const parent = await api.createIssue("通讯录 · 部门范围核对 " + tag, {
    status: "in_progress",
    assignee_id: user.id,
    assignee_type: "member",
    project_id: project.id,
  });
  const graph = {
    nodes: ["核对部门", "前端检视", "后端检视", "发布核对"].map((title, i) => ({
      id: "s" + i,
      title,
      description: "核对通讯录所选部门范围与下级部门边界",
      assignee: me,
      requires_confirmation: true,
      position: { x: [0, 370, 370, 740][i], y: [145, 0, 290, 145][i] },
    })),
    edges: [
      [0, 1],
      [0, 2],
      [1, 3],
      [2, 3],
    ].map(([a, b]) => ({ id: "link" + a + b, source: "s" + a, target: "s" + b, kind: "dependency" })),
  };
  const workflows = "/api/seeyon/workflows";
  const draft = fromTemplate
    ? await json(workflows + "/templates", { name: "通讯录并行检视模板 " + tag, graph })
    : null;
  const template = draft
    ? await json(workflows + "/templates/" + draft.id + "/publish", { version: draft.version })
    : null;
  const ref = await json(workflows + "/references", {
    ...(template ? { template_id: template.id, template_revision: template.active_revision } : {}),
    issue_id: parent.id,
    project_id: project.id,
    name: "通讯录检视 " + tag,
    graph,
  });
  const path = workflows + "/references/" + ref.id;
  await json(path + "/apply", { version: ref.version });
  const execution = (): Promise<Execution> => json(path + "/execution");
  const init = await execution();
  await json(path + "/execution/confirm", { plan_hash: init.plan_hash, version: init.version });
  const states = async () =>
    (await execution()).nodes.map((n) => [n.node_id, n.state, n.round].join("/")).sort();
  await expect
    .poll(states, { timeout: 30000 })
    .toEqual(["s0/running/1", "s1/waiting/1", "s2/waiting/1", "s3/waiting/1"]);
  // Waiting nodes can appear before their asynchronous issue creation settles.
  await expect
    .poll(async () => new Set((await execution()).nodes.map((n) => n.issue_id).filter(Boolean)).size, {
      timeout: 30000,
    })
    .toBe(graph.nodes.length);
  const ids = Object.fromEntries((await execution()).nodes.map((n) => [n.node_id, n.issue_id]));
  const open = async (issueId: string) => {
    // Open the same canonical URL as the issue links so the panel mounts once.
    const issue = await json("/api/issues/" + issueId);
    expect(issue.id).toBe(issueId);
    expect(issue.identifier).toBeTruthy();
    await page.goto(`/${slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
  };
  await page.addInitScript((token) => localStorage.setItem("multica_token", token), api.getToken()!);
  return { api, slug, ref, parent, ids, execution, states, json, path, open, project, template };
}

test("a member redoes only one step without restarting its parallel consumers", async ({
  page,
  baseURL,
}, info) => {
  test.setTimeout(160000);
  const c = await setup(page, baseURL!);
  await c.api.updateIssue(c.ids.s0, { status: "done" });
  await expect
    .poll(c.states, { timeout: 30000 })
    .toEqual(["s0/accepted/1", "s1/running/1", "s2/running/1", "s3/waiting/1"]);
  await c.api.updateIssue(c.ids.s1, { status: "done" });
  await expect.poll(c.states, { timeout: 30000 }).toContain("s1/accepted/1");
  await c.open(c.ids.s0);
  const card = page.getByTestId("workflow-child-progress").first();
  await card.getByRole("button", { name: "发起返工", exact: true }).click();
  const only = card.getByRole("radio", { name: "只重做当前节点" });
  await only.check();
  await card.getByRole("textbox", { name: "需要修改什么？" }).fill("仅补充停用部门示例，不重做前后端检视。");
  await card.screenshot({ path: info.outputPath("node-only.png") });
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.url().endsWith("/execution/rework"), { timeout: 20000 }),
    card.getByRole("button", { name: "确认返工" }).click(),
  ]);
  expect(response.ok()).toBe(true);
  expect(response.request().postDataJSON()).toMatchObject({ node_only: true, node_id: "s0" });
  await page.reload();
  await expect
    .poll(c.states, { timeout: 30000 })
    .toEqual(["s0/running/2", "s1/accepted/1", "s2/running/1", "s3/waiting/1"]);
  await c.api.updateIssue(c.ids.s0, { status: "done" });
  await expect.poll(c.states, { timeout: 30000 }).toContain("s0/accepted/2");
  await c.api.updateIssue(c.ids.s2, { status: "done" });
  await expect
    .poll(c.states, { timeout: 30000 })
    .toEqual(["s0/accepted/2", "s1/accepted/1", "s2/accepted/1", "s3/running/1"]);
  expect(Object.fromEntries((await c.execution()).nodes.map((n) => [n.node_id, n.issue_id]))).toEqual(c.ids);
  await c.open(c.parent.id);
  await expect(page.getByTestId("workflow-current-steps").first()).toContainText("发布核对");
  await page.screenshot({ path: info.outputPath("rejoined.png") });
  // A new, ordinary rework must no longer retain the previous exception.
  await c.open(c.ids.s0);
  await card.getByRole("button", { name: "发起返工", exact: true }).click();
  await expect(card.getByRole("radio", { name: "重做当前节点及受影响的后续节点" })).toBeChecked();
  await card
    .getByRole("textbox", { name: "需要修改什么？" })
    .fill("变更整个部门范围，请重做前后端检视和发布核对。");
  const [cascade] = await Promise.all([
    page.waitForResponse((r) => r.url().endsWith("/execution/rework"), { timeout: 20000 }),
    card.getByRole("button", { name: "确认返工" }).click(),
  ]);
  expect(cascade.ok()).toBe(true);
  expect(cascade.request().postDataJSON().node_only).toBeUndefined();
  await expect
    .poll(c.states, { timeout: 30000 })
    .toEqual(["s0/running/3", "s1/waiting/2", "s2/waiting/2", "s3/waiting/2"]);
  expect(Object.fromEntries((await c.execution()).nodes.map((n) => [n.node_id, n.issue_id]))).toEqual(c.ids);
});

test("Mika edits the selected live step in the parent panel and keeps the same conversation", async ({
  page,
  baseURL,
}, info) => {
  test.skip(
    process.env.MULTICA_RUN_REAL_AGENT_SMOKE !== "1" || process.env.MULTICA_RUN_MIKA_INTENT !== "1",
    "Requires real Mika",
  );
  test.setTimeout(720000);
  const c = await setup(page, baseURL!, true);
  const before = await c.json(c.path);
  await c.open(c.parent.id);
  const map = page.getByTestId("workflow-execution-map").first();
  await map.getByRole("combobox", { name: "节点详情" }).selectOption("s3");
  await map.getByRole("button", { name: "让 Mika 调整" }).click();
  const panel = page.getByTestId("workflow-panel-chat");
  await expect(panel).toContainText("发布核对");
  const input = panel.locator('[contenteditable="true"]').last();
  await expect(input).toBeVisible();
  await page.screenshot({ path: info.outputPath("mika-panel.png") });
  const send = async (message: string) => {
    await input.fill(message);
    const [response] = await Promise.all([
      page.waitForResponse(
        (r) => r.request().method() === "POST" && /\/chat\/sessions\/[^/]+\/messages$/.test(r.url()),
        { timeout: 20000 },
      ),
      panel.getByRole("button", { name: /^(Send|发送)$/ }).click({ timeout: 10000 }),
    ]);
    expect(response.status()).toBe(201);
    return response.url().split("/").at(-2)!;
  };
  const session = await send(
    "请把选中的这个步骤改名为“通讯录发布复核”，立即应用到当前实例，其他步骤、连线和负责人保持原样。",
  );
  const messages = () => c.json("/api/chat/sessions/" + session + "/messages");
  await expect
    .poll(
      async () => (await c.json(c.path)).active_graph.nodes.find((n: { id: string }) => n.id === "s3")?.title,
      { timeout: 240000, intervals: [1500, 2500, 5000] },
    )
    .toBe("通讯录发布复核");
  await expect
    .poll(async () => (await messages()).some((m: { role: string }) => m.role === "assistant"), {
      timeout: 210000,
      intervals: [1500, 3000],
    })
    .toBe(true);
  await expect(panel).toContainText("通讯录发布复核", { timeout: 45000 });
  await page.reload();
  await map.getByRole("button", { name: "让 Mika 调整" }).click();
  // A long answer can fill the virtualized list. Scroll back to the
  // original request before checking that this is the same conversation.
  const history = panel.locator("[data-tab-scroll-root]");
  await expect(history).toBeVisible({ timeout: 15000 });
  await expect(async () => {
    await history.hover();
    const height = await history.evaluate((el) => el.scrollHeight);
    await page.mouse.wheel(0, -height);
    await expect(history).toContainText("请把选中的这个步骤改名", { timeout: 1500 });
  }).toPass({ timeout: 15000 });
  await expect(input).toBeVisible();
  await page.screenshot({ path: info.outputPath("mika-result.png") });
  const after = await c.json(c.path);
  expect(after.id).toBe(before.id);
  expect(after.issue_id).toBe(c.parent.id);
  expect(after.chat_session_id).toBe(before.chat_session_id);
  expect(after.active_graph.nodes).toHaveLength(4);
  expect(after.active_graph.edges).toEqual(before.active_graph.edges);
  expect(Object.fromEntries((await c.execution()).nodes.map((n) => [n.node_id, n.issue_id]))).toEqual(c.ids);
  expect(await c.json("/api/seeyon/workflows/references?issue_id=" + c.parent.id)).toHaveLength(1);
  const templatePath = "/api/seeyon/workflows/templates/" + c.template.id;
  expect((await c.json(templatePath)).version).toBe(c.template.version);
  const dialog = page.getByRole("dialog").filter({ has: panel });
  await dialog.getByRole("combobox", { name: "节点详情" }).selectOption("s3");
  await expect(panel.getByTitle("通讯录发布复核")).toBeVisible();
  const followup = await send(
    "在这个节点之后插入一道“归档核验”，由这个节点的同一位成员负责，需要人工验收，其他步骤不动。请直接应用，并核对原有任务编号保持不变。",
  );
  expect(followup).toBe(session);
  await expect
    .poll(async () => (await c.execution()).nodes.length, { timeout: 240000, intervals: [2000, 4000] })
    .toBe(5);
  await expect
    .poll(async () => (await messages()).filter((m: { role: string }) => m.role === "assistant").length, {
      timeout: 210000,
      intervals: [2000, 4000],
    })
    .toBe(2);
  const inserted = (await c.json(c.path)).active_graph;
  const extra = inserted.nodes.find((n: { title: string }) => n.title === "归档核验");
  expect(extra?.requires_confirmation).toBe(true);
  expect(inserted.nodes).toHaveLength(5);
  expect(inserted.nodes.find((node: { id: string }) => node.id === "s3")?.title).toBe("通讯录发布复核");
  expect(inserted.edges).toHaveLength(5);
  expect(inserted.edges).toEqual(expect.arrayContaining(before.active_graph.edges));
  expect(extra.assignee.id).toBe(before.active_graph.nodes[3].assignee.id);
  expect(inserted.edges).toEqual(
    expect.arrayContaining([expect.objectContaining({ source: "s3", target: extra.id, kind: "dependency" })]),
  );
  expect((await c.json(templatePath)).version).toBe(c.template.version);
  const actual = await c.execution();
  expect(new Set(actual.nodes.map((n) => n.issue_id).filter(Boolean)).size).toBe(5);
  for (const [id, issue] of Object.entries(c.ids))
    expect(actual.nodes.find((n) => n.node_id === id)?.issue_id).toBe(issue);
  expect(actual.nodes.find((n) => n.node_id === extra.id)?.state).toBe("waiting");
  await expect(dialog.getByRole("combobox", { name: "节点详情" })).toContainText("归档核验", {
    timeout: 50000,
  });
  await page.screenshot({ path: info.outputPath("mika-inserted.png") });
  await info.attach("instance-readback", {
    contentType: "application/json",
    body: JSON.stringify({
      session,
      parent: c.parent.id,
      ref: c.ref.id,
      ids: c.ids,
      revision: after.active_revision,
    }),
  });
});

test("selection drafts, manual mode and a narrow viewport stay on the same parent", async ({
  page,
  baseURL,
}, info) => {
  test.setTimeout(120000);
  const c = await setup(page, baseURL!);
  const writes: string[] = [];
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("request", (r) => {
    if (r.method() === "POST" && /\/chat\/sessions|\/execution\/rework|\/apply$/.test(r.url()))
      writes.push(r.url());
  });
  await c.open(c.parent.id);
  const map = page.getByTestId("workflow-execution-map").first();
  await map.getByRole("button", { name: "放大流程图" }).click();
  const enlarged = page.getByTestId("workflow-map-dialog");
  await enlarged.getByRole("combobox", { name: "节点详情" }).selectOption("s1");
  await enlarged.getByRole("button", { name: "让 Mika 调整" }).click();
  const panel = page.getByTestId("workflow-panel-chat");
  const dialog = page.getByRole("dialog").filter({ has: panel });
  const editor = panel.locator('[contenteditable="true"]').last();
  const focus = dialog.getByRole("combobox", { name: "节点详情" });
  await expect(editor).toBeVisible();
  await editor.fill("仅前端草稿");
  await focus.selectOption("s2");
  await expect(editor).not.toContainText("仅前端草稿");
  await editor.fill("仅后端草稿");
  await focus.selectOption("s1");
  await expect(editor).toContainText("仅前端草稿");
  await dialog.getByRole("button", { name: "手动编辑" }).click();
  await expect(panel).not.toBeVisible();
  await dialog.getByRole("button", { name: "Mika", exact: true }).click();
  await expect(editor).toContainText("仅前端草稿");
  await page.keyboard.press("Escape");
  await expect(dialog).not.toBeVisible();
  await map.getByRole("combobox", { name: "节点详情" }).selectOption("s2");
  await map.getByRole("button", { name: "让 Mika 调整" }).click();
  await expect(editor).toContainText("仅后端草稿");
  // The compact issue route mounts a different page tree. Reopen the
  // selection there and check the draft survived the layout change.
  await page.keyboard.press("Escape");
  await expect(dialog).not.toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.reload();
  await map.getByRole("combobox", { name: "节点详情" }).selectOption("s2");
  await map.getByRole("button", { name: "让 Mika 调整" }).click();
  await expect(editor).toContainText("仅后端草稿");
  await editor.scrollIntoViewIfNeeded({ timeout: 10000 });
  await expect.poll(async () => dialog.evaluate((d) => d.scrollWidth - d.clientWidth)).toBeLessThanOrEqual(1);
  const tools = dialog.getByRole("button", { name: "保存草稿" });
  await expect
    .poll(
      async () =>
        (await tools.boundingBox())!.y - (await panel.boundingBox())!.y - (await panel.boundingBox())!.height,
    )
    .toBeGreaterThanOrEqual(-1);
  await page.screenshot({ path: info.outputPath("phone-panel.png") });
  expect(errors).toEqual([]);
  expect(writes).toEqual([]);
});

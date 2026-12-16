import { test, expect, type Browser, type Page } from "@playwright/test";
import { writeFile } from "node:fs/promises";
import { TestApiClient } from "./fixtures";
import { createRecoveryEnvironment, recoveryRequest } from "./fixtures/workflow-recovery-runtime";
import en from "../packages/views/locales/en/workflowOrchestration.json" with { type: "json" };
import zh from "../packages/views/locales/zh-Hans/workflowOrchestration.json" with { type: "json" };
import issueEn from "../packages/views/locales/en/issues.json" with { type: "json" };
import issueZh from "../packages/views/locales/zh-Hans/issues.json" with { type: "json" };
import onboardingEn from "../packages/views/locales/en/onboarding.json" with {type:"json"};
import onboardingZh from "../packages/views/locales/zh-Hans/onboarding.json" with {type:"json"};

test.skip(process.env.MULTICA_RUN_NODE_COLLABORATION_E2E !== "1", "Requires the explicitly enabled isolated local Docker fixture");
if (process.env.MULTICA_RUN_NODE_COLLABORATION_E2E === "1") {
  for (const key of ["NEXT_PUBLIC_API_URL","PLAYWRIGHT_BASE_URL"]) {
    const target=new URL(process.env[key] ?? "http://invalid");
    if(target.protocol!=="http:" || !["localhost","127.0.0.1"].includes(target.hostname) || !target.port) throw new Error(`${key} must use an explicit local Docker loopback port`);
  }
}

const copy = process.env.MULTICA_NODE_COLLAB_LOCALE?.startsWith("zh") ? zh : en;
const issueCopy = process.env.MULTICA_NODE_COLLAB_LOCALE?.startsWith("zh") ? issueZh : issueEn;
const slug = process.env.MULTICA_NODE_COLLAB_WORKSPACE;
const origin = process.env.PLAYWRIGHT_BASE_URL!;
const identifier = `node-collab-${Date.now().toString(36)}`;
type Actor = { api: TestApiClient; user: { id: string; email: string; name?: string }; role: string };
const actors: Record<string, Actor> = {};
let sourceProvenance: {server_commit:string;web_commit:string;expected_commit:string};
const json = async (api: TestApiClient, path: string, method = "GET", body?: unknown) => {
  const response = await api.request(path, { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
  expect(response.ok, `${method} ${path}: ${response.status} ${response.ok ? "" : await response.text()}`).toBe(true);
  return response.json();
};

test.beforeAll(async () => {
  const release = await (await fetch(`${origin}/build-info.json`)).json();
  const health=await (await fetch(`${process.env.NEXT_PUBLIC_API_URL}/health`)).json();
  const expectedCommit=process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT!;
  expect(expectedCommit,"Set the exact product commit deployed to both Docker images").toBeTruthy();
  expect(health.commit).toBe(expectedCommit);
  expect(release.source_commit).toBe(expectedCommit);
  sourceProvenance={server_commit:health.commit,web_commit:release.source_commit,expected_commit:expectedCommit};
  expect(release.release_version).toContain(process.env.MULTICA_NODE_COLLAB_RELEASE_MARKER ?? "ldap");
  expect(slug,"Provide MULTICA_NODE_COLLAB_WORKSPACE for the isolated fixture").toBeTruthy();
  for (const username of ["admin", "alice", "bob"]) {
    const api = new TestApiClient();
    const login = await api.loginLDAP(username, process.env[`MULTICA_NODE_COLLAB_${username.toUpperCase()}_PASSWORD`] ?? username,{waitForRateLimit:true});
    const workspace = (await api.getWorkspaces()).find((w) => w.slug === slug);
    expect(workspace, `Prepare LDAP ${username} and its workspace invitation first`).toBeTruthy();
    api.setWorkspaceId(workspace!.id); api.setWorkspaceSlug(workspace!.slug);
    const members = await json(api, `/api/workspaces/${workspace!.id}/members`);
    const role = members.find((m: any) => m.user_id === login.user.id)?.role;
    if (username !== "admin") expect(role).toBe("member");
    actors[username] = { api, user: login.user, role };
  }
});

async function pageFor(browser: Browser, actor: Actor, workspaceSlug=slug) {
  const context = await browser.newContext({ locale: process.env.MULTICA_NODE_COLLAB_LOCALE ?? "en-US", viewport: { width: 1600, height: 1000 } });
  await context.addInitScript((token) => { localStorage.setItem("multica_token", token); localStorage.setItem("multica:chat:isOpen", "false"); }, actor.api.getToken()!);
  const page = await context.newPage();
  const onboarding=process.env.MULTICA_NODE_COLLAB_LOCALE?.startsWith("zh") ? onboardingZh : onboardingEn;
  const survey=page.getByRole("dialog").filter({has:page.getByRole("heading",{name:onboarding.questions.source.question,exact:true})});
  await page.addLocatorHandler(survey,async()=>{await survey.getByRole("button",{name:onboarding.common.skip,exact:true}).click();});
  await page.goto(`${origin}/${workspaceSlug}/issues`, { waitUntil: "domcontentloaded" });
  const alreadyUsed = page.getByRole("button", { name: /I've done this before|我已经用过了/ });
  const issuesHeading = page.getByRole("heading", { name: issueCopy.views.builtin.all_issues, level: 1, exact: true });
  await alreadyUsed.or(issuesHeading).first().waitFor({ state: "visible" });
  if (await alreadyUsed.isVisible()) {
    await alreadyUsed.click();
    await expect(page).not.toHaveURL(/\/onboarding/);
  }
  return { context, page };
}

async function plan(label: string) {
  const admin = actors.admin!.api;
  const project = await admin.createProject(`[${identifier}] ${label}`);
  const parent = await admin.createIssue(`[${identifier}] ${label}`, { project_id: project.id, assignee_type: "member", assignee_id: actors.admin!.user.id, description: "Isolated collaboration verification; do not modify existing tasks." });
  const graph = {
    description: "Verify task-local collaboration without replacing existing workflow data.",
    nodes: ["a", "b", "observer"].map((id, index) => ({ id, title: `${identifier}-${label}-${id}`, description: `Verify ${id}`, requires_confirmation: true, assignee: { type: "member", id: id === "observer" ? actors.bob!.user.id : actors.alice!.user.id }, position: { x: index * 300, y: 0 } })),
    edges: ["a", "b"].map((id) => ({ id: `${id}-observer`, source: id, target: "observer", kind: "dependency" })),
  };
  let ref = await json(admin, "/api/seeyon/workflows/references", "POST", { name: `[${identifier}] ${label}`, project_id: project.id, issue_id: parent.id, graph });
  ref = await json(admin, `/api/seeyon/workflows/references/${ref.id}/apply`, "POST", { version: ref.version });
  const endpoint = `/api/seeyon/workflows/references/${ref.id}/execution`;
  const state = () => json(admin, endpoint);
  await json(admin, `${endpoint}/confirm`, "POST", { plan_hash: (await state()).plan_hash });
  await expect.poll(async () => (await state()).nodes.filter((n: any) => n.issue_id).length).toBe(3);
  await expect.poll(async () => (await state()).nodes.filter((n: any) => ["a", "b"].includes(n.node_id) && n.state === "running").length).toBe(2);
  const current = await state();
  const ids = Object.fromEntries(current.nodes.map((n: any) => [n.node_id, n.issue_id]));
  for (const id of ["a", "b"]) await json(actors.alice!.api, `/api/issues/${ids[id]}`, "PUT", { status: "in_review" });
  await expect.poll(async () => (await state()).nodes.filter((n: any) => ["a", "b"].includes(n.node_id) && n.state === "review").length).toBe(2);
  return { project, parent, ref, endpoint, state, ids, baseline: await json(admin, `/api/seeyon/workflows/references/${ref.id}`) };
}

// Hold the graph and its execution at the same observed revision. Freezing only
// execution produces a mismatched plan hash, which must disable decisions.
async function holdObservation(page: Page, actor: Actor, p: Awaited<ReturnType<typeof plan>>) {
  const refsPath = "/api/seeyon/workflows/references";
  const references = await json(actor.api, `${refsPath}?issue_id=${p.parent.id}&inherit=true`);
  const observed = await json(actor.api, p.endpoint);
  expect(references).toContainEqual(expect.objectContaining({ id: p.ref.id, active_plan_hash: observed.plan_hash }));
  const isSnapshot = (url: URL) => url.pathname === p.endpoint ||
    (url.pathname === refsPath && url.searchParams.get("issue_id") === p.parent.id && url.searchParams.get("inherit") === "true");
  await page.route(isSnapshot, (route) => {
    const request = route.request();
    if (request.method() !== "GET") return route.continue();
    return route.fulfill({ json: new URL(request.url()).pathname === p.endpoint ? observed : references });
  });
  return { observed, resume: () => page.unroute(isSnapshot) };
}

async function openIssue(page: Page, issueId: string, workspaceSlug=slug) {
  const prefix = `/${workspaceSlug}/issues/`;
  await page.goto(`${origin}${prefix}${issueId}`, { waitUntil: "domcontentloaded" });
  // Wait for the identifier route so the UUID page cannot unmount a just-opened dialog.
  await page.waitForURL((url) => url.pathname.startsWith(prefix) && url.pathname !== prefix + issueId);
}

async function child(page: Page, issueId: string, assigneeName: string, workspaceSlug=slug) {
  await openIssue(page, issueId, workspaceSlug);
  await page.getByRole("button", { name: copy.editor.viewParentWorkflow, exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByLabel(copy.editor.name, { exact: true })).toBeDisabled();
  await expect(dialog.getByLabel(new RegExp(copy.editor.title))).toBeDisabled();
  const selected=await dialog.getByRole("combobox",{name:copy.editor.nodeDetails}).inputValue();
  const card=dialog.getByTestId(`rf__node-${selected}`);
  await expect(card.getByText(assigneeName,{exact:true})).toBeVisible();
  await expect(card.getByText(copy.editor.required,{exact:true})).toHaveCount(0);
  for (const name of [copy.editor.add, copy.editor.clearCanvas, copy.execution.pause, copy.execution.takeover, copy.execution.retry]) await expect(dialog.getByRole("button", { name, exact: true })).toHaveCount(0);
  return dialog;
}

test("shortcut respects the selected round and status-only undo cannot release a successor", async ({browser}) => {
  const p = await plan("shortcut");
  const alice = await pageFor(browser, actors.alice!);
  const { page } = alice;
  const id = p.ids.a;
  const shortcut = async (name: string) => {
    await page.keyboard.press("s");
    await page.getByRole("option", { name, exact: true }).click();
  };
  const clickIntent = async (label: string) => {
    const dialog = page.getByRole("dialog", { name: copy.statusIntent.question });
    await expect(dialog).toBeVisible();
    await expect.poll(() => dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
    const sent = page.waitForResponse(r => new URL(r.url()).pathname === `/api/issues/${id}` && r.request().method() === "PUT");
    await dialog.getByRole("button", {name: label, exact: true}).click();
    const response = await sent;
    expect(response.ok()).toBe(true);
    return response.request().postDataJSON();
  };
  const observe = async () => {
    const {nodes} = await p.state();
    const current = nodes.find((n: any) => n.node_id === "a");
    return [current.state, current.round, current.status_disposition || "", nodes.find((n: any) => n.node_id === "observer").state];
  };
  try {
    // Completing the last review would start the successor immediately.
    await json(actors.alice!.api, `/api/issues/${p.ids.b}`, "PUT", {status: "done"});
    await openIssue(page, id);
    await expect(page.getByTestId("workflow-child-progress")).toBeVisible();
    await shortcut(issueCopy.status.done);
    const first = await clickIntent(copy.statusIntent.onlyStatus);
    expect(first).toMatchObject({workflow_status_intent: "status_only", workflow_node_round: 1, workflow_node_id: "a"});
    await expect.poll(observe).toEqual(["review", 1, "deferred", "waiting"]);
    await page.reload();
    await expect(page.getByTestId("workflow-child-progress")).toBeVisible();
    const change = page.waitForResponse(r => new URL(r.url()).pathname === `/api/issues/${id}` && r.request().method() === "PUT");
    await shortcut(issueCopy.status.in_progress);
    expect((await change).ok()).toBe(true);
    await expect.poll(observe).toEqual(["running", 1, "", "waiting"]);
    await expect(page.getByRole("button", {name: issueCopy.undo.action, exact: true})).toHaveCount(0);
    await page.keyboard.press("ControlOrMeta+z");
    await shortcut(issueCopy.status.done);
    const last = await clickIntent(copy.statusIntent.advance);
    expect(last).toMatchObject({workflow_status_intent: "advance", workflow_node_round: 1, workflow_node_id: "a"});
    expect(last.workflow_issue_revision).toBeGreaterThan(0);
    await expect.poll(observe).toEqual(["accepted", 1, "", "running"]);
  } finally {
    await alice.context.close();
  }
});

test("ordinary members act from the child task and its read-only workflow canvas", async ({ browser }, info) => {
  const existing = await json(actors.admin!.api, "/api/issues");
  const rows = Array.isArray(existing) ? existing : existing.issues;
  const preserved = rows.find((i: any) => i.number === 1);
  const p = await plan("member-ui");
  await json(actors.alice!.api, `/api/issues/${p.ids.b}/comments`, "POST", { content: `${identifier}: KEEP-BEFORE-REWORK` });
  const alice = await pageFor(browser, actors.alice!); const bob = await pageFor(browser, actors.bob!);
  try {
    const a = await child(alice.page, p.ids.a, actors.alice!.user.name || actors.alice!.user.email);
    await expect(a.getByRole("combobox", { name: copy.editor.nodeDetails })).toHaveValue("a");
    await a.getByRole("combobox", { name: copy.editor.nodeDetails }).selectOption("b");
    await expect(a.getByRole("button", { name: copy.execution.accept, exact: true })).toHaveCount(0);
    await expect(a.getByRole("button", { name: copy.execution.rework, exact: true })).toHaveCount(0);
    await a.getByRole("combobox", { name: copy.editor.nodeDetails }).selectOption("a");
    await a.getByRole("button", { name: copy.execution.accept, exact: true }).click();
    await expect.poll(async () => (await p.state()).nodes.find((n: any) => n.node_id === "a").state).toBe("accepted");
    await alice.page.screenshot({ path: info.outputPath("01-alice-accepts-own-node.png"), fullPage: true });

    await openIssue(bob.page, p.ids.b);
    const inline = bob.page.getByTestId("workflow-child-progress");
    await expect(inline.getByRole("button", { name: copy.execution.rework, exact: true })).toBeVisible();
    await expect(bob.page.getByRole("dialog")).toHaveCount(0);
    const clarification = `${identifier}: Search includes nested departments in the selected scope.`;
    await inline.getByRole("button", {name:copy.progress.addNote}).click();
    const discussion=inline.getByTestId("workflow-node-discussion");
    const input = discussion.locator('[contenteditable="true"]');
    await input.click();
    await input.pressSequentially(clarification);
    const send = discussion.getByRole("button", {name:issueCopy.comment.send_tooltip, exact:true});
    await expect(send).toBeEnabled();
    const sent=bob.page.waitForResponse(response=>response.request().method()==="POST" && response.url().endsWith(`/issues/${p.ids.b}/comments`));
    await send.click();
    const posted=await sent;
    expect(posted.ok()).toBe(true);
    const {id:commentId}=await posted.json();
    await bob.page.reload({waitUntil:"domcontentloaded"});
    await inline.getByRole("button",{name:copy.progress.addNote}).click();
    await expect(discussion.locator(`a[href$="#comment-${commentId}"]`)).toContainText(clarification);
    expect((await p.state()).nodes.find((node:any)=>node.node_id==="b")).toMatchObject({state:"review",round:1});
    await inline.getByRole("button", { name: copy.execution.accept, exact: true }).click();
    await expect.poll(async () => (await p.state()).nodes.find((n: any) => n.node_id === "b").state).toBe("accepted");
    await expect.poll(async () => (await p.state()).nodes.find((n: any) => n.node_id === "observer").state).toBe("running");
    await bob.page.screenshot({ path: info.outputPath("03-bob-accepts-another-members-node.png"), fullPage: true });
    let b = await child(bob.page, p.ids.b, actors.alice!.user.name || actors.alice!.user.email);

    const { observed: stale, resume } = await holdObservation(bob.page, actors.bob!, p);
    const notes=`${identifier}: additional release notes from another collaborator`;
    let updated=await json(actors.admin!.api,`/api/seeyon/workflows/references/${p.ref.id}`);
    updated=await json(actors.admin!.api,`/api/seeyon/workflows/references/${p.ref.id}`,"PATCH",{version:updated.version,graph:{...updated.graph,description:notes}});
    await json(actors.admin!.api,`/api/seeyon/workflows/references/${p.ref.id}/apply`,"POST",{version:updated.version});
    await expect.poll(async()=>(await p.state()).version).toBeGreaterThan(stale.version);
    await expect.poll(async()=>(await p.state()).plan_update_pending ?? false).toBe(false);
    expect((await p.state()).nodes.find((n:any)=>n.node_id==="b").round).toBe(stale.nodes.find((n:any)=>n.node_id==="b").round);
    await b.getByRole("button", { name: copy.execution.rework, exact: true }).click();
    const reason = `${identifier}: corrected contract`;
    await b.getByRole("textbox", { name: copy.execution.reason, exact: true }).fill(reason);
    const submitted = bob.page.waitForResponse((r) => r.request().method() === "POST" && r.url().endsWith(`${p.endpoint}/rework`));
    await b.getByRole("button", { name: copy.execution.submit, exact: true }).click();
    expect((await submitted).status()).toBe(200);
    expect((await submitted).request().postDataJSON().version).toBe(stale.version);
    await expect(b.getByRole("alert")).toHaveCount(0);
    await resume();
    await bob.page.screenshot({path:info.outputPath("04-unrelated-update-does-not-block-rework.png"),fullPage:true});
    await expect.poll(async () => (await p.state()).nodes.find((n: any) => n.node_id === "b").round).toBe(2);
    await expect.poll(async () => (await p.state()).nodes.find((n:any)=>n.node_id==="b").rework_requests?.some((request:string)=>request.includes(reason))).toBe(true);
    await expect.poll(async () => (await p.state()).nodes.find((n: any) => n.node_id === "b").state).toBe("running");
    await json(actors.bob!.api, `/api/issues/${p.ids.b}`, "PUT", { status: "in_review" });
    await expect.poll(async () => (await p.state()).nodes.find((n: any) => n.node_id === "b").state).toBe("review");
    await b.getByRole("button", { name: copy.execution.refresh, exact: true }).click();
    await b.getByRole("button", { name: copy.execution.accept, exact: true }).click();
    await expect.poll(async () => (await p.state()).nodes.find((n: any) => n.node_id === "b").state).toBe("accepted");
    await expect.poll(async () => (await p.state()).nodes.find((n: any) => n.node_id === "observer").state).toBe("running");
    const final = await p.state();
    expect(final.nodes.find((n: any) => n.node_id === "a")).toMatchObject({ state: "accepted", round: 1, issue_id: p.ids.a });
    expect(final.nodes.find((n: any) => n.node_id === "b")).toMatchObject({ state: "accepted", round: 2, issue_id: p.ids.b });
    expect((await json(actors.admin!.api, `/api/seeyon/workflows/references/${p.ref.id}`)).graph).toEqual({...p.baseline.graph,description:notes});
    expect(JSON.stringify(await json(actors.alice!.api, `/api/issues/${p.ids.b}/comments`))).toContain("KEEP-BEFORE-REWORK");
    await json(actors.bob!.api, `/api/issues/${p.ids.observer}`, "PUT", { status: "in_review" });
    await expect.poll(async () => (await p.state()).nodes.find((n: any) => n.node_id === "observer").state).toBe("review");
    b = await child(bob.page, p.ids.observer, actors.bob!.user.name || actors.bob!.user.email);
    await b.getByRole("button", { name: copy.execution.accept, exact: true }).click();
    await expect.poll(async () => (await p.state()).nodes.every((n: any) => n.state === "accepted")).toBe(true);
    await json(actors.admin!.api, `/api/issues/${p.parent.id}`, "PUT", { status: "done" });
    await expect.poll(async () => (await p.state()).state).toBe("completed");
    if (preserved) {
      const after = await json(actors.admin!.api, `/api/issues/${preserved.id}`);
      for (const key of ["title", "status", "description", "project_id", "parent_issue_id"]) expect(after[key]).toEqual(preserved[key]);
    }
    await bob.page.screenshot({ path: info.outputPath("05-bob-rework-and-reaccept.png"), fullPage: true });
    await writeFile(info.outputPath("member-ui-verification.json"), JSON.stringify({ source_provenance:sourceProvenance, project_id: p.project.id, reference_id: p.ref.id, issues: p.ids, roles: { alice: actors.alice!.role, bob: actors.bob!.role }, owner_acceptance: true, non_owner_acceptance: true, child_rework: true, unrelated_version_drift_accepted: true, graph_nodes_preserved: true, historical_comments_preserved: true, original_issue_preserved: preserved?.id }, null, 2));
  } finally { await alice.context.close(); await bob.context.close(); }
});

test("unsaved parent edits remain drafts and do not authorize node actions", async ({ browser }, info) => {
  const p=await plan("dirty-draft");
  const bob=await pageFor(browser,actors.bob!);
  try {
    await openIssue(bob.page, p.parent.id);
    await bob.page.getByRole("button",{name:new RegExp(`^${copy.editor.workflow}:`)}).click();
    const dialog=bob.page.getByRole("dialog");
    await dialog.getByRole("combobox",{name:copy.editor.nodeDetails}).selectOption("b");
    await dialog.getByLabel(copy.editor.name,{exact:true}).fill("UNSAVED LOCAL DRAFT");
    await expect(dialog.getByText(copy.execution.draftHint,{exact:true})).toBeVisible();
    await expect(dialog.getByRole("button",{name:copy.execution.accept,exact:true})).toHaveCount(0);
    await expect(dialog.getByRole("button",{name:copy.execution.rework,exact:true})).toHaveCount(0);
    await bob.page.screenshot({path:info.outputPath("unsaved-draft-does-not-authorize-actions.png"),fullPage:true});
    await dialog.getByRole("button",{name:copy.editor.close,exact:true}).first().click();
    const current=await json(actors.admin!.api,`/api/seeyon/workflows/references/${p.ref.id}`);
    expect(current.name).toBe(p.baseline.name);expect(current.graph).toEqual(p.baseline.graph);
  } finally {await bob.context.close();}
});

test("a delegated Mika task accepts a human node and applies semantic edits without another confirmation", async ({}, info) => {
  test.skip(process.env.MULTICA_NODE_COLLAB_MIKA_SMOKE !== "1", "Enable after the controlled CLI marker adapter is installed");
  const mikaId = process.env.MULTICA_NODE_COLLAB_MIKA_AGENT_ID;
  expect(mikaId, "Provide the dedicated controlled Mika ID").toBeTruthy();
  const p = await plan("mika-delegation");
  const marker = (action: Record<string, unknown>) => `NODE_COLLAB_FIXTURE_V1=${Buffer.from(JSON.stringify({ version: 1, reference_id: p.ref.id, ...action })).toString("base64url")}`;
  const invoke = async (issueId: string, action: Record<string, unknown>) => {
    const comment = await json(actors.admin!.api, `/api/issues/${issueId}/comments`, "POST", { content: `[@Mika](mention://agent/${mikaId}) Please perform this controlled local action. ${marker(action)}` });
    await expect.poll(async () => {
      const runs = await json(actors.admin!.api, `/api/issues/${issueId}/task-runs`);
      return runs.find((run: any) => run.trigger_comment_id === comment.id)?.status;
    }, { timeout: 90000 }).toBe("completed");
    return comment.id;
  };
  const acceptance = await invoke(p.ids.a, { action: "accept", node_id: "a" });
  await expect.poll(async () => (await p.state()).nodes.find((n: any) => n.node_id === "a").state).toBe("accepted");
  const before = await p.state();
  const description = `${identifier}: applied by a delegated agent`;
  const applied = await invoke(p.parent.id, { action: "apply-node-description", node_id: "b", description });
  await expect.poll(async () => (await p.state()).plan_hash).not.toBe(before.plan_hash);
  const after = await p.state();
  expect(after).toMatchObject({ state: "active", plan_changed: false });
  expect(after.nodes.find((n: any) => n.node_id === "a")).toMatchObject({ state: "accepted", round: 1, issue_id: p.ids.a });
  const document = await json(actors.admin!.api, `/api/seeyon/workflows/references/${p.ref.id}`);
  expect(document.graph.nodes.find((node: any) => node.id === "b").description).toBe(description);
  await writeFile(info.outputPath("mika-cli-verification.json"), JSON.stringify({ source_provenance:sourceProvenance, project_id: p.project.id, reference_id: p.ref.id, acceptance_comment: acceptance, applied_comment: applied, mika_id: mikaId, before_hash: before.plan_hash, after_hash: after.plan_hash, no_second_confirmation: true, accepted_branch_preserved: true, model: "controlled CLI; no external model" }, null, 2));
});

test("another member's applied notes do not invalidate an observed node acceptance",async({browser},info)=>{
  const p=await plan("concurrent-acceptance");
  const bob=await pageFor(browser,actors.bob!);
  const { observed, resume } = await holdObservation(bob.page, actors.bob!, p);
  try {
    const dialog=await child(bob.page,p.ids.b,actors.alice!.user.name || actors.alice!.user.email);
    const path=`/api/seeyon/workflows/references/${p.ref.id}`;
    let latest=await json(actors.admin!.api,path);
    const description=`${identifier}: current notes saved by another member`;
    latest=await json(actors.admin!.api,path,"PATCH",{version:latest.version,graph:{...latest.graph,description}});
    await json(actors.admin!.api,path+"/apply","POST",{version:latest.version});
    await expect.poll(async()=>(await p.state()).version).toBeGreaterThan(observed.version);
    await expect.poll(async()=>(await p.state()).plan_update_pending ?? false).toBe(false);
    const accepted=bob.page.waitForResponse(r=>r.request().method()==="POST" && r.url().endsWith(`${p.endpoint}/accept`));
    await dialog.getByRole("button",{name:copy.execution.accept,exact:true}).click();
    expect((await accepted).status()).toBe(200);
    expect((await accepted).request().postDataJSON().version).toBe(observed.version);
    await resume();
    await expect.poll(async()=>(await p.state()).nodes.find((n:any)=>n.node_id==="b").state).toBe("accepted");
    expect((await p.state()).nodes.find((n:any)=>n.node_id==="a").state).toBe("review");
    expect((await json(actors.admin!.api,path)).graph.description).toBe(description);
    await expect(dialog.getByRole("alert")).toHaveCount(0);
    await bob.page.screenshot({path:info.outputPath("unrelated-apply-keeps-acceptance-usable.png"),fullPage:true});
    await writeFile(info.outputPath("concurrent-acceptance-verification.json"),JSON.stringify({source_provenance:sourceProvenance,reference_id:p.ref.id,issue_id:p.ids.b,observed_version:observed.version,current_version:(await p.state()).version,acceptance_status:200,other_node_preserved:true},null,2));
  } finally {await bob.context.close();}
});

test("queued rework survives another node's rework and an unrelated issue deletion, then resumes after verified stop",async({browser},info)=>{
  test.skip(process.env.MULTICA_NODE_COLLAB_RECOVERY_SMOKE!=="1","Enable the dedicated Docker recovery runtime");
  const env=await createRecoveryEnvironment(`${Date.now().toString(36)}-stop`);
  let view:Awaited<ReturnType<typeof pageFor>>|undefined;
  try {
  const owner=env.actors.owner!;const bob=env.actors.bob!;
  const worker=await env.agent("Held implementation",{action:"hold"});
  const project=await owner.api.createProject(`${identifier} stop recovery`);
  const parent=await owner.api.createIssue(`${identifier} stop recovery`,{project_id:project.id,assignee_type:"member",assignee_id:owner.user.id});
  const graph={nodes:[{id:"a",title:"Held implementation",description:"Keep the current task while replacing this run.",requires_confirmation:true,assignee:{type:"agent",id:worker.id,name:worker.name},position:{x:0,y:0}},...["b","c"].map((id,index)=>({id,title:`Independent ${id}`,description:`Independent ${id} work`,requires_confirmation:true,assignee:{type:"member",id:bob.user.id,name:bob.user.name},position:{x:(index+1)*300,y:0}}))],edges:[]};
  let ref=await recoveryRequest(owner.api,"/api/seeyon/workflows/references","POST",{name:`${identifier} interrupted stop`,project_id:project.id,issue_id:parent.id,graph});
  const path=`/api/seeyon/workflows/references/${ref.id}`;
  ref=await recoveryRequest(owner.api,path+"/apply","POST",{version:ref.version});
  const state=()=>recoveryRequest(owner.api,path+"/execution");
  const command=async(action:string,body:Record<string,unknown>)=>recoveryRequest(bob.api,path+"/execution/"+action,"POST",body);
  await recoveryRequest(owner.api,path+"/execution/confirm","POST",{plan_hash:(await state()).plan_hash});
    await expect.poll(async()=>(await state()).nodes.filter((n:any)=>n.issue_id).length).toBe(3);
    const initial=await state();const ids=Object.fromEntries(initial.nodes.map((n:any)=>[n.node_id,n.issue_id]));
    await expect.poll(async()=>(await recoveryRequest(owner.api,`/api/issues/${ids.a}/task-runs`)).find((r:any)=>r.agent_id===worker.id)?.status,{timeout:60000}).toBe("running");
    const oldRun=(await recoveryRequest(owner.api,`/api/issues/${ids.a}/task-runs`)).find((r:any)=>r.agent_id===worker.id);
    for(const id of ["b","c"]){
      await recoveryRequest(bob.api,`/api/issues/${ids[id]}`,"PUT",{status:"in_review"});
      await expect.poll(async()=>(await state()).nodes.find((n:any)=>n.node_id===id).state).toBe("review");
      const observed=await state();const issue=await recoveryRequest(bob.api,`/api/issues/${ids[id]}`);
      await command("accept",{version:observed.version,node_id:id,round:1,issue_revision:issue.revision});
      await expect.poll(async()=>(await state()).nodes.find((n:any)=>n.node_id===id).state).toBe("accepted");
    }
    // Saving the projected canvas retains its existing links, as a user edit does.
    // This makes deletion exercise the association-repair revision path.
    let linked=await recoveryRequest(owner.api,path);
    linked=await recoveryRequest(owner.api,path,"PATCH",{version:linked.version,graph:linked.graph});
    await recoveryRequest(owner.api,path+"/apply","POST",{version:linked.version});
    env.pause();
    await command("rework",{version:(await state()).version,node_id:"a",round:1,reason:"Replace the held first attempt"});
    await expect.poll(async()=>(await state()).waiting_runs?.some((r:any)=>r.task_id===oldRun.id && r.can_confirm_stopped)).toBe(true);
    await command("rework",{version:(await state()).version,node_id:"b",round:1,reason:"An independent member corrects B"});
    expect((await state()).waiting_runs.some((r:any)=>r.task_id===oldRun.id)).toBe(true);
    const beforeDelete=await recoveryRequest(owner.api,path);
    await recoveryRequest(owner.api,`/api/issues/${ids.c}`,"DELETE");
    expect((await recoveryRequest(owner.api,path)).active_revision).toBeGreaterThan(beforeDelete.active_revision);
    await recoveryRequest(owner.api,path+"/execution/reconcile","POST",{});
    expect((await state()).waiting_runs.some((r:any)=>r.task_id===oldRun.id)).toBe(true);
    env.stopWithoutReceipt();
    expect((await state()).waiting_runs.some((r:any)=>r.task_id===oldRun.id && r.can_confirm_stopped)).toBe(true);
    view=await pageFor(browser,bob,env.consumer.slug);
    const dialog=await child(view.page,ids.a,worker.name,env.consumer.slug);
    await expect(dialog.getByRole("list",{name:copy.execution.waitingRuns})).toContainText(worker.name);
    await expect(dialog.getByRole("button",{name:copy.execution.retryCoordination,exact:true})).toBeEnabled();
    await view.page.screenshot({path:info.outputPath("recovery-waiting-run-with-actions.png"),fullPage:true});
    await dialog.getByRole("button",{name:copy.execution.confirmStopped,exact:true}).click();
    const confirmation=view.page.getByRole("alertdialog");
    await expect(confirmation).toContainText(copy.execution.confirmStoppedHint);
    await view.page.screenshot({path:info.outputPath("recovery-explicit-stop-confirmation.png"),fullPage:true});
    const confirmed=view.page.waitForResponse(r=>r.request().method()==="POST"&&r.url().endsWith(path+"/execution/reconcile"));
    await confirmation.getByRole("button",{name:copy.execution.confirmStopped,exact:true}).click();
    expect((await confirmed).status()).toBe(200);
    await expect.poll(async()=>(await state()).nodes.find((n:any)=>n.node_id==="a").round).toBe(2);
    await expect.poll(async()=>(await state()).plan_update_pending ?? false).toBe(false);
    await env.setMode(worker.id,{action:"deliver"});env.start();
    await expect.poll(async()=>(await recoveryRequest(owner.api,`/api/issues/${ids.a}/task-runs`)).filter((r:any)=>r.id!==oldRun.id&&r.agent_id===worker.id&&r.status==="completed").length,{timeout:60000}).toBe(1);
    const final=await state();
    expect(final.nodes.find((n:any)=>n.node_id==="a")).toMatchObject({issue_id:ids.a,round:2});
    expect(final.nodes.find((n:any)=>n.node_id==="b").round).toBe(2);
    expect(final.nodes.find((n:any)=>n.node_id==="a").rework_requests.join("\n")).toContain("Replace the held first attempt");
    expect(final.nodes.find((n:any)=>n.node_id==="b").rework_requests.join("\n")).toContain("An independent member corrects B");
    expect((await recoveryRequest(owner.api,`/api/issues/${parent.id}/children`)).issues.some((i:any)=>i.id===ids.c)).toBe(false);
    for(const id of ["a","b"]){
      if(id==="b")await recoveryRequest(bob.api,`/api/issues/${ids[id]}`,"PUT",{status:"in_review"});
      await expect.poll(async()=>(await state()).nodes.find((n:any)=>n.node_id===id).state).toBe("review");
      const observed=await state();const node=observed.nodes.find((n:any)=>n.node_id===id);const issue=await recoveryRequest(bob.api,`/api/issues/${ids[id]}`);
      await command("accept",{version:observed.version,node_id:id,round:node.round,issue_revision:issue.revision});
      await expect.poll(async()=>(await state()).nodes.find((n:any)=>n.node_id===id).state).toBe("accepted");
    }
    await recoveryRequest(owner.api,`/api/issues/${parent.id}`,"PUT",{status:"done"});
    await expect.poll(async()=>(await state()).state).toBe("completed");
    await dialog.getByRole("button",{name:copy.execution.refresh,exact:true}).click();
    await view.page.screenshot({path:info.outputPath("recovery-next-round-preserves-tasks.png"),fullPage:true});
    await writeFile(info.outputPath("stop-recovery-verification.json"),JSON.stringify({source_provenance:sourceProvenance,reference_id:ref.id,old_run_id:oldRun.id,issues:ids,independent_rework_preserved:true,unrelated_issue_deleted:true,actual_runtime_stopped_before_confirmation:true,new_run_completed:true,workflow_completed:true,model:"controlled CLI; no external model",fixture_container:env.container},null,2));
  } finally {await view?.context.close();await env.cleanup();}
});

test("a member supplies their own credential consent after a new shared agent and a departed originator",async({browser},info)=>{
  test.skip(process.env.MULTICA_NODE_COLLAB_RECOVERY_SMOKE!=="1","Enable the dedicated Docker recovery runtime");
  const suffix=`${Date.now().toString(36)}-auth`;
  const env=await createRecoveryEnvironment(suffix);
  const owner=env.actors.owner!;const alice=env.actors.alice!;const bob=env.actors.bob!;
  const variable=`WORKFLOW_RECOVERY_${suffix.toUpperCase().replaceAll("-","_")}`;
  let view:Awaited<ReturnType<typeof pageFor>>|undefined;
  try {
    await recoveryRequest(owner.api,"/api/credential-sharing-policy","PUT",{mode:"required"});
    for(const actor of [alice,bob])await recoveryRequest(actor.api,"/api/me/variables","PUT",{name:variable,value:"controlled-fixture-value-not-a-secret"});
    const worker=await env.agent("Credential delivery",{action:"deliver"},{RECOVERY_PROBE:`\${${variable}}`});
    const project=await owner.api.createProject(`${identifier} authorization recovery`);
    const parent=await owner.api.createIssue(`${identifier} authorization recovery`,{project_id:project.id,assignee_type:"member",assignee_id:owner.user.id});
    const graph={nodes:[{id:"gate",title:"Member review",description:"Review before shared delivery",requires_confirmation:true,assignee:{type:"member",id:bob.user.id,name:bob.user.name},position:{x:0,y:0}}],edges:[] as Array<{id:string;source:string;target:string;kind:string}>};
    let ref=await recoveryRequest(owner.api,"/api/seeyon/workflows/references","POST",{name:`${identifier} credential recovery`,project_id:project.id,issue_id:parent.id,graph});
    const path=`/api/seeyon/workflows/references/${ref.id}`;ref=await recoveryRequest(owner.api,path+"/apply","POST",{version:ref.version});
    const state=()=>recoveryRequest(owner.api,path+"/execution");
    await recoveryRequest(alice.api,path+"/execution/confirm","POST",{plan_hash:(await state()).plan_hash});
    await expect.poll(async()=>(await state()).nodes.find((n:any)=>n.node_id==="gate")?.state).toBe("running");
    let doc=await recoveryRequest(owner.api,path);
    const updatedGraph={...doc.graph,nodes:[...doc.graph.nodes,{id:"delivery",title:"Shared delivery",description:"Deliver through the member's explicitly authorized credentials",requires_confirmation:true,assignee:{type:"agent",id:worker.id,name:worker.name},position:{x:300,y:0}}],edges:[{id:"gate-delivery",source:"gate",target:"delivery",kind:"dependency"}]};
    doc=await recoveryRequest(owner.api,path,"PATCH",{version:doc.version,graph:updatedGraph});
    await recoveryRequest(owner.api,path+"/apply","POST",{version:doc.version});
    await expect.poll(async()=>(await state()).authorization_required).toBe(true);
    await expect.poll(async()=>(await state()).nodes.length).toBe(2);
    await expect.poll(async()=>(await state()).plan_update_pending ?? false).toBe(false);
    const members=await recoveryRequest(owner.api,`/api/workspaces/${env.consumer.id}/members`);
    const original=members.find((m:any)=>m.user_id===alice.user.id);
    await recoveryRequest(owner.api,`/api/workspaces/${env.consumer.id}/members/${original.id}`,"DELETE");
    const before=await state();const gate=before.nodes.find((n:any)=>n.node_id==="gate");
    view=await pageFor(browser,bob,env.consumer.slug);
    const dialog=await child(view.page,gate.issue_id,bob.user.name,env.consumer.slug);
    await expect(dialog.getByRole("button",{name:copy.execution.confirm,exact:true})).toHaveCount(0);
    await dialog.getByRole("button",{name:copy.execution.authorize,exact:true}).click();
    await expect(view.page.getByTestId("credential-confirmation-dialog")).toContainText(variable);
    await view.page.getByTestId("credential-confirmation-cancel").click();
    expect((await state()).confirmed_by).toBe(alice.user.id);
    await dialog.getByRole("button",{name:copy.execution.authorize,exact:true}).click();
    await expect(view.page.getByTestId("credential-confirmation-dialog")).toContainText(variable);
    await view.page.screenshot({path:info.outputPath("member-authorizes-own-credentials.png"),fullPage:true});
    await view.page.getByTestId("credential-confirmation-confirm").click();
    await expect.poll(async()=>(await state()).confirmed_by).toBe(bob.user.id);
    const authorized=await state();
    expect(authorized.credential_sharing_confirmed).toBe(true);
    expect(authorized.nodes.map((n:any)=>[n.node_id,n.round])).toEqual(before.nodes.map((n:any)=>[n.node_id,n.round]));
    expect(authorized.plan_hash).toBe(before.plan_hash);
    expect(authorized.nodes.find((n:any)=>n.node_id==="gate").issue_id).toBe(gate.issue_id);
    await recoveryRequest(bob.api,`/api/issues/${gate.issue_id}`,"PUT",{status:"in_review"});
    await expect.poll(async()=>(await state()).nodes.find((n:any)=>n.node_id==="gate").state).toBe("review");
    await dialog.getByRole("button",{name:copy.execution.refresh,exact:true}).click();
    await dialog.getByRole("button",{name:copy.execution.accept,exact:true}).click();
    await expect.poll(async()=>(await state()).nodes.find((n:any)=>n.node_id==="gate").state).toBe("accepted");
    const delivery=(await state()).nodes.find((n:any)=>n.node_id==="delivery");
    await expect.poll(async()=>(await recoveryRequest(owner.api,`/api/issues/${delivery.issue_id}/task-runs`)).find((r:any)=>r.agent_id===worker.id)?.status,{timeout:60000}).toBe("completed");
    const run=(await recoveryRequest(owner.api,`/api/issues/${delivery.issue_id}/task-runs`)).find((r:any)=>r.agent_id===worker.id);
    expect(run.attribution.originator.id).toBe(bob.user.id);
    await expect.poll(async()=>(await state()).nodes.find((n:any)=>n.node_id==="delivery").state).toBe("review");
    const review=await state();const deliveryNode=review.nodes.find((n:any)=>n.node_id==="delivery");const issue=await recoveryRequest(bob.api,`/api/issues/${deliveryNode.issue_id}`);
    await recoveryRequest(bob.api,path+"/execution/accept","POST",{version:review.version,node_id:"delivery",round:deliveryNode.round,issue_revision:issue.revision});
    await expect.poll(async()=>(await state()).nodes.find((n:any)=>n.node_id==="delivery").state).toBe("accepted");
    await recoveryRequest(owner.api,`/api/issues/${parent.id}`,"PUT",{status:"done"});
    await expect.poll(async()=>(await state()).state).toBe("completed");
    await writeFile(info.outputPath("authorization-recovery-verification.json"),JSON.stringify({source_provenance:sourceProvenance,reference_id:ref.id,original_originator:alice.user.id,new_originator:bob.user.id,new_originator_role:"member",native_credential_dialog:true,cancel_did_not_transfer_authority:true,rounds_preserved:true,delivery_run:run.id,run_originator:run.attribution.originator.id,workflow_completed:true,model:"controlled CLI; no external model"},null,2));
  } finally {
    await view?.context.close();
    for(const actor of [alice,bob]){actor.api.setWorkspaceSlug("");actor.api.setWorkspaceId("");await recoveryRequest(actor.api,`/api/me/variables/${variable}`,"DELETE").catch(()=>{});}
    await env.cleanup();
  }
});

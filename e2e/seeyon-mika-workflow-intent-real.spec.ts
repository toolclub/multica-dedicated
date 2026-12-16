import { expect, test, type Page, type Response, type TestInfo } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test.skip(process.env.MULTICA_RUN_REAL_AGENT_SMOKE !== "1" || process.env.MULTICA_RUN_MIKA_INTENT !== "1",
  "Requires the opt-in local LDAP service and a working model-backed Mika runtime.");
test.use({ channel: process.env.MULTICA_E2E_BROWSER_CHANNEL });

type Node = { id: string; title: string; description?: string; assignee?: { id: string; type: string } };
type Graph = { nodes: Node[]; edges: { id: string; source: string; target: string; kind: string }[] };
type Doc = { id: string; name: string; graph: Graph; active_graph?: Graph; active_revision?: number; version: number; published: boolean };
type Execution = {
  state: string;
  plan_hash: string;
  plan_changed?: boolean;
  nodes: { node_id: string; issue_id: string; state: string; round: number; rework_requests?: string[] }[];
  participation?: { node_id: string; agent_accepts: number; agent_reworks: number }[];
};
type ChatMessage = {
  id: string;
  role: string;
  content: string;
  task_id?: string;
  quick_actions?: { label: string; prompt: string; decision?: boolean }[];
};

async function openChat(page: Page, baseURL: string, info: TestInfo) {
  const commit = process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT;
  expect(commit).toMatch(/^[0-9a-f]{40}$/);
  for (const origin of [baseURL, process.env.NEXT_PUBLIC_API_URL!]) {
    const url = new URL(origin);
    expect(["localhost", "127.0.0.1"]).toContain(url.hostname);
    expect(url.protocol).toBe("http:");
    expect(url.port).toBeTruthy();
    expect(await (await page.request.get(origin + "/health")).json()).toMatchObject({ commit });
  }
  expect(await (await page.request.get(baseURL + "/build-info.json")).json()).toMatchObject({ source_commit: commit });
  expect(await (await page.request.get(baseURL + "/api/config")).json()).toMatchObject({ auth_provider: "ldap" });

  const api = new TestApiClient();
  const { user } = await api.loginLDAP("admin", "admin", { waitForRateLimit: true });
  const slug = process.env.MULTICA_NODE_COLLAB_WORKSPACE!;
  const ws = (await api.getWorkspaces()).find(w => w.slug === slug);
  expect(ws).toBeDefined();
  api.setWorkspaceId(ws!.id);
  api.setWorkspaceSlug(slug);
  async function req<T>(path: string, method = "GET", data?: unknown): Promise<T> {
    const response = await api.request(path, { method, ...(data === undefined ? {} : { body: JSON.stringify(data) }) });
    expect(response.ok, method + " " + path + " returned " + response.status).toBeTruthy();
    return response.json();
  }
  const mika = (await req<{ id: string; system_key: string; runtime_id?: string; archived_at?: string }[]>("/api/agents"))
    .find(a => a.system_key === "mika" && a.runtime_id && !a.archived_at);
  expect(mika).toBeDefined();
  const label = "协作验收" + Date.now().toString(36);
  const project = await api.createProject(label);
  const { id } = await req<{ id: string }>("/api/chat/sessions", "POST", {agent_id: mika!.id, project_id: project.id, title: label});
  const chat = "/api/chat/sessions/" + id;
  const workflows = "/api/seeyon/workflows";
  const refs = () => req<Doc[]>(workflows + "/references?chat_session_id=" + id);
  const templates = () => req<Doc[]>(workflows + "/templates");
  await page.addInitScript(token => localStorage.setItem("multica_token", token), api.getToken()!);
  async function gotoChat() {
    const loaded = page.waitForResponse(r => {
      const url = new URL(r.url());
      return r.request().method() === "GET" && url.pathname === workflows + "/references" &&
        url.searchParams.get("chat_session_id") === id;
    }, { timeout: 30000 });
    await page.goto(baseURL + "/" + slug + "/chat?session=" + id);
    expect((await loaded).ok()).toBe(true);
  }
  await gotoChat();

  async function send(content: string, file?: {name: string; mimeType: string; buffer: Buffer}) {
    const prior = new Set((await req<ChatMessage[]>(chat + "/messages")).map(m => m.id));
    const editor = page.locator('[data-slot="chat-input-surface"] [contenteditable="true"]');
    await editor.fill(content);
    let uploadId: string | undefined;
    if (file) {
      const uploaded = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === "/api/upload-file");
      await page.locator('[data-slot="chat-input-surface"] input[type="file"]').setInputFiles(file);
      const upload = await uploaded;
      expect(upload.ok()).toBe(true);
      uploadId = (await upload.json()).id;
      expect(uploadId).toBeTruthy();
      await expect(page.locator('[data-slot="chat-input-surface"]').getByText(file.name, {exact:true}).first()).toBeVisible();
    }
    const response = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === chat + "/messages", {timeout:30000});
    await page.locator('[data-slot="chat-input-surface"]').getByRole("button", {name: /^(Send|发送)$/}).click({timeout: 20000});
    const posted = await response;
    expect(posted.ok()).toBe(true);
    if (uploadId) expect(posted.request().postDataJSON().attachment_ids).toContain(uploadId);
    return waitForReply(content, posted, prior);
  }

  async function waitForReply(content: string, posted: Response, prior: Set<string>) {
    const { task_id } = await posted.json();
    // Several independent chats can share a single Pi execution slot.
    const pending = () => req<{ task_id?: string; status?: string } | null>(chat + "/pending-task");
    await expect.poll(async () => (await pending())?.status, {
      message: "Mika is still waiting for a runtime slot", timeout: 900000, intervals: [1000, 5000],
    }).not.toBe("queued");
    await expect.poll(async () => (await pending())?.task_id, {
      message: "Mika did not finish this turn after dispatch", timeout: 480000, intervals: [1000, 3000, 5000],
    }).toBeFalsy();
    const messages = await req<ChatMessage[]>(chat + "/messages");
    const answer = [...messages].reverse().find(m => m.role === "assistant" && !prior.has(m.id) && !!m.content.trim());
    expect(answer, "the model turn ended without a visible reply").toBeDefined();
    await info.attach("live-model-conversation", {body: JSON.stringify({commit, session: id, task_id, content, reply: answer!.content}), contentType:"application/json"});
    return {reply:answer!.content, messageId:answer!.id, body:posted.request().postDataJSON()};
  }
  return {user, label, project, sessionId:id, api, req, refs, templates, workflows, send, gotoChat, waitForReply};
}

test("Mika clarifies an ambiguous request before creating anything", async ({page, baseURL}, info) => {
  test.setTimeout(2100000);
  const c = await openChat(page, baseURL!, info);
  await test.step("An ambiguous request poses both options without creating a document", async () => {
    const { reply } = await c.send("帮我创建一个工作流，名字叫「" + c.label + "」。");
    expect(reply).toMatch(/模板|以后.*复用/);
    expect(reply).toMatch(/实例|这次|本次|现在.*跑|这一次|直接.*(运行|执行|启动)/);
    expect(await c.refs()).toHaveLength(0);
    expect((await c.templates()).filter(d => d.name === c.label)).toHaveLength(0);
  });
  await c.send("做成以后复用的模板，名称沿用刚才那个。先核对人员范围，再人工复核这次的核对记录，两步串行。请发布给团队。");
  const matches = (await c.templates()).filter(d => d.name === c.label);
  expect(matches).toHaveLength(1);
  const saved = await c.req<Doc>(c.workflows + "/templates/" + matches[0].id);
  expect(saved.published).toBe(true);
  expect(saved.active_revision).toBeGreaterThan(0);
  expect(saved.active_graph!.nodes).toHaveLength(2);
  expect(await c.refs()).toHaveLength(0);

});

test("Mika publishes a reusable template on an explicit request", async ({page, baseURL}, info) => {
  test.setTimeout(1500000);
  const c = await openChat(page, baseURL!, info);
  await c.send("帮我创建名为「" + c.label + "」的工作流模板，给团队以后复用。两个步骤：先核对通讯录搜索范围，再人工评审结果。请直接发布给同事使用。");
  const matches = (await c.templates()).filter(d => d.name === c.label);
  expect(matches).toHaveLength(1);
  const saved = await c.req<Doc>(c.workflows + "/templates/" + matches[0].id);
  expect(saved.published).toBe(true);
  expect(saved.active_revision).toBeGreaterThan(0);
  expect(saved.active_graph!.nodes).toHaveLength(2);
  expect(await c.refs()).toHaveLength(0);
});

test("a live Mika starts an instance and repairs a failed inserted node in the same chat", async ({page, baseURL}, info) => {
  test.setTimeout(2100000);
  const c = await openChat(page, baseURL!, info);
  await c.send("在当前项目从空白建并立即启动这一次的「" + c.label + "」工作流。只有两个人工节点，按顺序先核对通讯录搜索范围，再人工验收结果，两步都由我本人（当前登录账号）负责。现在可以执行，不用再找我确认。");
  const refs = await c.refs();
  expect(refs).toHaveLength(1);
  const ref = c.workflows + "/references/" + refs[0].id;
  await verifyDraftRepair(c, ref);
});

async function verifyDraftRepair(c: Awaited<ReturnType<typeof openChat>>, ref: string) {
  const execution = () => c.req<Execution>(ref + "/execution");
  await expect.poll(async () => (await execution()).nodes.filter(n => n.issue_id).length, {timeout:45000}).toBe(2);
  const original = await execution();
  expect(original.state).toBe("active");
  const doc = await c.req<Doc>(ref);
  const edge = doc.graph.edges.find(e => e.kind === "dependency")!;
  expect(edge).toBeDefined();
  const added = { id: "scope-review", title: "核对补充说明", description:"", assignee:{type:"member",id:c.user.id} };
  const draft: Graph = {...doc.graph, nodes:[...doc.graph.nodes,added], edges:[
    ...doc.graph.edges.map(e => e.id === edge.id ? {...e,target:added.id} : e),
    {id:"review-to-target",source:added.id,target:edge.target,kind:"dependency"},
  ]};
  const stored = await c.req<Doc>(ref,"PATCH",{version:doc.version,graph:draft});
  const failed = await c.api.request(ref + "/apply",{method:"POST",body:JSON.stringify({version:stored.version})});
  expect(failed.status).toBe(422);
  await c.gotoChat();
  const { body } = await c.send("刚才加的「核对补充说明」少了描述，请在原工作流里给它补上“核对本轮交付是否包含范围说明”，应用后按新顺序继续。");
  expect(body.workflow_reference_id).toBeUndefined();
  await expect.poll(async () => (await execution()).nodes.filter(n => n.issue_id).length, {timeout:45000}).toBe(3);
  const current = await execution();
  expect(current.state).toBe("active");
  expect(current.plan_changed).toBeFalsy();
  for (const n of original.nodes) expect(current.nodes.find(row => row.node_id === n.node_id)?.issue_id).toBe(n.issue_id);
  const repaired = await c.req<Doc>(ref);
  expect(repaired.active_graph!.nodes.find(n => n.id === added.id)?.description).toContain("范围说明");
  expect(repaired.active_graph!.edges).toEqual(expect.arrayContaining(draft.edges.map(e=>expect.objectContaining({source:e.source,target:e.target,kind:e.kind}))));
  expect(await c.refs()).toHaveLength(1);
}

async function attachSelectedReference(c: Awaited<ReturnType<typeof openChat>>, description?: string) {
  const name = "附加的范围流程 " + c.label;
  const stages = ["确认搜索范围", "验收范围清单"];
  const graph = {
    ...(description ? {description} : {}),
    nodes: stages.map((title, i) => ({id:"stage-" + i, title, description: title + "的人工核对", requires_confirmation:true, assignee:{type:"member",id:c.user.id}})),
    edges:[{id:"order",source:"stage-0",target:"stage-1",kind:"dependency"}],
  };
  const draft = await c.req<Doc>(c.workflows + "/templates","POST",{name,graph});
  const template = await c.req<Doc>(c.workflows + "/templates/" + draft.id + "/publish","POST",{version:draft.version});
  const attached = await c.req<Doc>(c.workflows + "/references","POST",{
    name, chat_session_id:c.sessionId, project_id:c.project.id, template_id:template.id, template_revision:template.active_revision, graph,
  });
  const ref = c.workflows + "/references/" + attached.id;
  const selected = await c.req<Doc>(ref + "/apply","POST",{version:attached.version});
  const state = () => c.req<Execution>(ref + "/execution");
  type Issue = {id:string;title:string;parent_issue_id?:string;project_id:string;status:string};
  const issues = async () => (await c.req<{issues:Issue[]}>("/api/issues?project_id=" + c.project.id)).issues;
  await c.gotoChat();
  return { name, graph, template, selected, state, issues };
}

test("a selected workflow stays in discussion until Mika is asked to arrange its actual node tasks", async ({page, baseURL}, info) => {
  test.setTimeout(1500000);
  const c = await openChat(page, baseURL!, info);
  const { name, graph, template, selected, state, issues } = await attachSelectedReference(c);
  await expect(page.getByTestId("workflow-attachment")).toContainText(name);
  const discussion = await c.send("先只给我说说这个附件里的工作流要做什么，不要开始、不要建任务。");
  // The final answer is what the user sees after the completion check.
  // Read-only success alone does not prove Mika explained the attached plan.
  expect(discussion.reply).toMatch(/搜索范围|检索范围|搜索的范围/);
  expect(discussion.reply).toMatch(/清单/);
  expect(discussion.body).toMatchObject({workflow_reference_id:selected.id,workflow_revision:selected.active_revision});
  expect((await state()).state).toBe("unconfirmed");
  expect(await issues()).toHaveLength(0);
  const ordinaryTitle = "会议备忘-" + c.label;
  await c.send("另外只建一个普通任务「" + ordinaryTitle + "」给我，在当前项目记下会议时间。这个单独记，不用套用或启动附件流程。");
  expect((await state()).state).toBe("unconfirmed");
  const memo = await issues();
  expect(memo).toHaveLength(1);
  expect(memo[0].title).toBe(ordinaryTitle);
  const launch = await c.send("现在参考这个附件工作流帮我安排通讯录人员搜索范围验收，按附件里的顺序推进，负责人按附件执行。");
  expect(launch.body).toMatchObject({workflow_reference_id:selected.id,workflow_revision:selected.active_revision});
  await expect.poll(async () => (await state()).nodes.filter(n=>n.issue_id).length, {timeout:45000}).toBe(2);
  const execution = await state();
  expect(execution.state).toBe("active");
  const refs = await c.refs();
  expect(refs).toHaveLength(1);
  expect(refs[0]).toMatchObject({id:selected.id,source_template_id:template.id,source_template_revision:template.active_revision});
  const issued = await issues();
  expect(issued).toHaveLength(4);
  for (const n of graph.nodes) {
    const node = execution.nodes.find(x => x.node_id === n.id)!;
    const issue = issued.find(x => x.id === node.issue_id);
    expect(issue?.title).toContain(n.title);
    expect(issue?.parent_issue_id).toBeTruthy();
    expect(issue?.id).not.toBe(memo[0].id);
  }
  await info.attach("attached-workflow-readback",{body:JSON.stringify({selected:selected.id,revision:selected.active_revision,template:template.id,template_revision:template.active_revision,memo:memo[0].id,execution}),contentType:"application/json"});
});

test("Mika resolves a named published template in a fresh chat and starts its pinned plan", async ({page, baseURL}, info) => {
  test.setTimeout(1500000);
  const c = await openChat(page, baseURL!, info);
  const name = "通讯录季度检查" + c.label;
  const graph = {
    nodes: [
      {id:"sample",title:"抽查权限范围",description:"根据通讯录样本核对机构边界",requires_confirmation:true},
      {id:"signoff",title:"复核抽查记录",description:"确认本季度的抽查记录",requires_confirmation:true},
    ],
    edges:[{id:"next",source:"sample",target:"signoff",kind:"dependency"}],
  };
  const draft = await c.req<Doc>(c.workflows + "/templates","POST",{name,graph});
  const chosen = await c.req<Doc>(c.workflows + "/templates/" + draft.id + "/publish","POST",{version:draft.version});
  const {body} = await c.send("参考《" + name + "》给我安排这次通讯录季度抽查，照里面的节点和顺序走，步骤由我本人负责；就用当前项目，直接启动。");
  expect(body.workflow_reference_id).toBeUndefined();
  const refs = await c.refs();
  expect(refs).toHaveLength(1);
  expect(refs[0]).toMatchObject({source_template_id:chosen.id,source_template_revision:chosen.active_revision,project_id:c.project.id});
  const state = () => c.req<Execution>(c.workflows + "/references/" + refs[0].id + "/execution");
  await expect.poll(async () => (await state()).nodes.filter(n=>n.issue_id).length, {timeout:45000}).toBe(2);
  const execution = await state();
  expect(execution.state).toBe("active");
  for (const n of graph.nodes) {
    const node = execution.nodes.find(x=>x.node_id===n.id)!;
    expect(await c.req("/api/issues/" + node.issue_id)).toMatchObject({project_id:c.project.id,assignee_id:c.user.id});
  }
  await info.attach("named-template-readback",{body:JSON.stringify({template:chosen.id,revision:chosen.active_revision,reference:refs[0].id,execution}),contentType:"application/json"});
});

test("Mika reads an ordinary document attachment to create just one ordinary task", async ({page, baseURL}, info) => {
  test.setTimeout(1500000);
  const c = await openChat(page, baseURL!, info);
  const title = "通讯录导出核对-" + c.label;
  const filename = "通讯录现场抽检约定.md";
  const batch = "QH-" + c.sessionId.slice(-8);
  const column = "dept_scope_digest";
  const seconds = 173;
  const contents = `# 通讯录现场抽检约定

本次抽检批次为 ${batch}。
导出 CSV 必须包含原始列名 ${column}。
异步导出的超时阈值是 ${seconds} 秒。
`;
  const {body} = await c.send(`参考附件《${filename}》，在当前项目建一条普通任务「${title}」给我。请把文档里的批次、CSV 列名和超时阈值写进任务正文，作为验收条件。`, {
    name: filename, mimeType: "text/markdown", buffer: Buffer.from(contents),
  });
  for (const fact of [batch, column, String(seconds)]) expect(body.content).not.toContain(fact);
  expect(body.workflow_reference_id).toBeUndefined();
  const projectIssues = await c.req<{issues:{id:string;title:string}[]}>("/api/issues?project_id=" + c.project.id);
  expect(projectIssues.issues).toHaveLength(1);
  const issue = await c.req<{id:string;title:string;description:string;project_id:string;parent_issue_id?:string|null}>("/api/issues/" + projectIssues.issues[0].id);
  expect(issue).toMatchObject({title, project_id:c.project.id});
  expect(issue.parent_issue_id).toBeFalsy();
  for (const fact of [batch, column, String(seconds)]) expect(issue.description).toContain(fact);
  expect(await c.refs()).toHaveLength(0);
  expect(await c.req<Doc[]>(c.workflows + "/references?issue_id=" + issue.id)).toHaveLength(0);
  for (const candidate of await c.templates()) expect(candidate.name).not.toContain(c.label);
  await info.attach("ordinary-document-readback",{body:JSON.stringify({project:c.project.id,session:c.sessionId,attachment_ids:body.attachment_ids,issue}),contentType:"application/json"});
});


test("an attached workflow launches its own linked tasks directly", async ({page, baseURL}, info) => {
  test.setTimeout(1500000);
  const c = await openChat(page, baseURL!, info);
  const a = await attachSelectedReference(c);
  await expect(page.getByTestId("workflow-attachment")).toContainText(a.name);
  const { body } = await c.send("参考这个附件工作流帮我安排通讯录人员搜索范围的核对和验收，直接按里面的顺序推进。");
  expect(body).toMatchObject({workflow_reference_id:a.selected.id,workflow_revision:a.selected.active_revision});
  await expect.poll(async () => (await a.state()).nodes.filter(n => n.issue_id).length, {timeout:45000}).toBe(2);
  const execution = await a.state();
  expect(execution.state).toBe("active");
  expect(execution.nodes.map(n => [n.node_id, n.state]).sort()).toEqual([
    ["stage-0", "running"], ["stage-1", "waiting"],
  ]);
  const refs = await c.refs();
  expect(refs).toHaveLength(1);
  expect(refs[0]).toMatchObject({id:a.selected.id,source_template_id:a.template.id,source_template_revision:a.template.active_revision});
  const issued = await a.issues();
  expect(issued).toHaveLength(3);
  for (const n of a.graph.nodes) {
    const step = execution.nodes.find(x => x.node_id === n.id)!;
    const issue = issued.find(i => i.id === step.issue_id);
    expect(issue?.title).toContain(n.title);
    expect(issue?.parent_issue_id).toBeTruthy();
  }
  await info.attach("attached-direct-evidence",{body:JSON.stringify({session:c.sessionId,ref:a.selected.id,revision:a.selected.active_revision,execution,issued}),contentType:"application/json"});

  const first = execution.nodes.find(n => n.node_id === "stage-0")!;
  const next = execution.nodes.find(n => n.node_id === "stage-1")!;
  const [firstTitle, nextTitle] = a.graph.nodes.map(n=>n.title);
  await c.req("/api/issues/" + first.issue_id + "/comments", "POST", {
    content: "本轮交付记录：已核对直属部门和下级部门两组通讯录人员样本，结果符合预期。",
  });
  await c.send("「" + firstTitle + "」这轮交付的两组人员样本我已核对，验收通过。请替我办好并推进到下一步「" + nextTitle + "」。");
  await expect.poll(async () => (await a.state()).nodes.map(n => [n.node_id,n.state]).sort(), {timeout:45000})
    .toEqual([["stage-0","accepted"],["stage-1","running"]]);
  const accepted = await a.state();
  expect(accepted.nodes.find(n=>n.node_id === first.node_id)).toMatchObject({issue_id:first.issue_id,round:first.round});
  expect((await a.issues()).find(i=>i.id === first.issue_id)).toMatchObject({status:"done"});
  await c.send("刚才通过的「" + firstTitle + "」需要返工。新增一组已停用部门的样本，请让这个原节点重做，本轮复核通过后再往下走。");
  await expect.poll(async () => (await a.state()).nodes.find(n=>n.node_id === first.node_id)?.round, {timeout:45000}).toBe(first.round+1);
  const rework = await a.state();
  expect(rework.nodes.find(n=>n.node_id === first.node_id)).toMatchObject({issue_id:first.issue_id,state:"running"});
  expect(rework.nodes.find(n=>n.node_id === next.node_id)).toMatchObject({issue_id:next.issue_id,state:"waiting"});
  expect((await a.issues()).map(i=>i.id).sort()).toEqual(issued.map(i=>i.id).sort());
  await info.attach("delegated-action-readback",{body:JSON.stringify({accepted,rework}),contentType:"application/json"});
});

test("Mika turns two steps from an ordinary document into an active workflow", async ({page, baseURL}, info) => {
  test.setTimeout(1500000);
  const c = await openChat(page, baseURL!, info);
  const filename = "通讯录实施说明.md";
  const stages = [
    {title:"镜湖范围取样", code:"JH-" + c.sessionId.slice(-8)},
    {title:"青栎汇总签收", code:"QL-" + c.sessionId.slice(-8)},
  ];
  const contents = `# 通讯录实施说明

本次执行以下两个环节。各环节按所列名称及验收编号登记，后一个环节在前一个完成后开始。

## 1. ${stages[0].title}
在所选部门抽取人员样本。交付抽样清单，验收编号 ${stages[0].code}。

## 2. ${stages[1].title}
核对上一步的清单与汇总记录，交付签收单，验收编号 ${stages[1].code}。
`;
  const {body} = await c.send(`参考这份《${filename}》，把里面两个环节安排成这次工作流并启动，两个环节都交给我。`, {
    name: filename, mimeType: "text/markdown", buffer: Buffer.from(contents),
  });
  expect(body.workflow_reference_id).toBeUndefined();
  for (const stage of stages) {
    expect(body.content).not.toContain(stage.title);
    expect(body.content).not.toContain(stage.code);
  }
  const refs = await c.refs();
  expect(refs).toHaveLength(1);
  const ref = c.workflows + "/references/" + refs[0].id;
  const execution = () => c.req<Execution>(ref + "/execution");
  await expect.poll(async () => (await execution()).nodes.filter(n => n.issue_id).length,{timeout:45000}).toBe(2);
  const state = await execution();
  expect(state.state).toBe("active");
  const doc = await c.req<Doc & {issue_id:string}>(ref);
  expect(doc.active_revision).toBeGreaterThan(0);
  const graph = doc.active_graph!;
  expect(graph.nodes).toHaveLength(2);
  const steps = stages.map(stage => {
    const node = graph.nodes.find(n => n.title.includes(stage.title));
    expect(node, stage.title).toBeDefined();
    expect(JSON.stringify(node)).toContain(stage.code);
    expect(node!.assignee).toMatchObject({type:"member",id:c.user.id});
    return node!;
  });
  expect(graph.edges.filter(e=>e.kind === "dependency")).toEqual([
    expect.objectContaining({source:steps[0].id,target:steps[1].id}),
  ]);
  expect(state.nodes.find(n=>n.node_id === steps[1].id)?.state).toBe("waiting");
  const issues = (await c.req<{issues:{id:string;title:string;parent_issue_id?:string}[]}>("/api/issues?project_id=" + c.project.id)).issues;
  expect(issues).toHaveLength(3);
  const children = [];
  for (const [index,node] of steps.entries()) {
    const bound = state.nodes.find(n => n.node_id === node.id)!;
    const child = await c.req<{id:string;title:string;description:string;parent_issue_id:string}>( "/api/issues/" + bound.issue_id);
    expect(child).toMatchObject({project_id:c.project.id,parent_issue_id:doc.issue_id,assignee_id:c.user.id});
    expect(child.title).toContain(stages[index].title);
    children.push({node:node.id,issue:child.id,title:child.title});
  }
  await info.attach("plain-document-workflow-readback", {body:JSON.stringify({session:c.sessionId,workflow:doc.id,attachment:body.attachment_ids,parent:doc.issue_id,graph,execution:state,children}),contentType:"application/json"});
});


test("an existing started workflow can be repaired by a real model after apply fails", async ({page, baseURL}, info) => {
  test.setTimeout(1500000);
  const c = await openChat(page, baseURL!, info);
  const a = await attachSelectedReference(c, "本次成员验收通讯录范围，按已确认的两个步骤推进");
  const ref = c.workflows + "/references/" + a.selected.id;
  await c.req(ref + "/execution/confirm", "POST", {plan_hash:(await a.state()).plan_hash});
  await verifyDraftRepair(c, ref);
});

test("Mika decision card survives reload and submits exactly one visible reply", async ({page, baseURL}, info) => {
  test.setTimeout(1500000);
  const c = await openChat(page, baseURL!, info);
  const path = "/api/chat/sessions/" + c.sessionId + "/messages";
  const messages = () => c.req<ChatMessage[]>(path);
  const { messageId } = await c.send(
    "通讯录搜索范围有个取舍，查当前部门还是同时查下级？请简要说明利弊，给我两个或三个可选方案，等我选。我们只讨论方案，选完也先别建任务。"
  );
  const card = page.getByTestId("mika-decision-card");
  await expect(card).toBeVisible({timeout:45000});
  const before = await messages();
  const question = before.find(m => m.id === messageId)!;
  expect(question.content).not.toContain("```quick-actions");
  const choices = question.quick_actions ?? [];
  expect([2,3]).toContain(choices.length);
  expect(new Set(choices.map(choice => choice.label)).size).toBe(choices.length);
  for (const choice of choices) {
    expect(choice.decision).toBe(true);
    expect(choice.label.trim()).toBeTruthy();
    expect(choice.prompt).toBe(choice.label);
  }
  await page.reload();
  await expect(card).toHaveCount(1);
  for (const choice of choices) await expect(card.getByRole("button",{name:choice.label,exact:true})).toBeVisible();
  const label = choices[0]!.label;
  const button = card.getByRole("button",{name:label,exact:true});
  expect((await button.innerText()).trim()).toBe(label);
  await card.screenshot({path:info.outputPath("mika-decision.png")});
  const sent: string[] = [];
  page.on("request", request => {
    if (request.method() === "POST" && new URL(request.url()).pathname === path) sent.push(request.postDataJSON().content);
  });
  const response = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === path);
  await button.dblclick({delay:30});
  const posted = await response;
  expect(posted.ok()).toBe(true);
  expect(posted.request().postDataJSON()).toMatchObject({content:label,decision_message_id:messageId});
  // A second device may still show this question before the first reply arrives.
  // Its choice cannot queue more work or change the first answer.
  const duplicate = await c.req<{decision_resolved?: boolean}>(path,"POST",{
    content:choices[1]!.label,decision_message_id:messageId,
  });
  expect(duplicate.decision_resolved).toBe(true);
  const prior = new Set(before.map(m => m.id));
  await c.waitForReply(label,posted,prior);
  await page.reload();
  await expect(page.getByText(label,{exact:true}).last()).toBeVisible({timeout:15000});
  expect(sent).toEqual([label]);
  const added = (await messages()).filter(m => !prior.has(m.id) && m.role === "user");
  expect(added.map(m => m.content)).toEqual([label]);
  expect(await c.refs()).toHaveLength(0);
  expect((await c.req<{issues:unknown[]}>("/api/issues?project_id=" + c.project.id)).issues).toHaveLength(0);
  await info.attach("decision-readback",{body:JSON.stringify({session:c.sessionId,messageId,choices,sent}),contentType:"application/json"});
});

test("Mika delegated receipt separates launch, discussion, acceptance, rework and amendment", async ({page,baseURL}, info) => {
  test.setTimeout(2700000);
  const c = await openChat(page,baseURL!,info);
  const graph = {
    description:"在选定部门和下级范围核对通讯录员工样本。",
    nodes:["确认搜索范围","验收范围清单"].map((title,i) => ({
      id:"stage-"+i, title, description:title+"的人工核对", requires_confirmation:true, assignee:{type:"member",id:c.user.id},
    })),
    edges:[{id:"order",source:"stage-0",target:"stage-1",kind:"dependency"}],
  };
  const doc = await c.req<Doc>(c.workflows+"/references","POST",{
    name:c.label,chat_session_id:c.sessionId,project_id:c.project.id,graph,
  });
  const ref = c.workflows+"/references/"+doc.id;
  const selected = await c.req<Doc>(ref+"/apply","POST",{version:doc.version});
  const execution = () => c.req<Execution>(ref+"/execution");
  const issues = async () => (await c.req<{issues:{id:string;status:string;parent_issue_id?:string}[]}>("/api/issues?project_id="+c.project.id)).issues;
  const stages = async () => (await execution()).nodes.map(n => [n.node_id,n.state,n.round]).sort();
  const initial = [["stage-0","running",1],["stage-1","waiting",1]];
  await c.gotoChat();
  const launch = await c.send("参考附上的工作流，在当前项目安排这一次通讯录搜索范围核对。直接启动，两步由我负责。");
  expect(launch.body).toMatchObject({workflow_reference_id:doc.id,workflow_revision:selected.active_revision});
  await expect.poll(stages,{timeout:45000}).toEqual(initial);
  await expect.poll(async () => (await issues()).length,{timeout:45000}).toBe(3);
  const started = await execution();
  expect(started.state).toBe("active");
  expect(started.participation ?? []).toHaveLength(0);
  const originalIds = started.nodes.map(n => n.issue_id).sort();
  const created = await issues();
  const parent = created.find(i => !i.parent_issue_id)!;
  expect(created.filter(i => i.parent_issue_id === parent.id).map(i => i.id).sort()).toEqual(originalIds);
  const first = started.nodes.find(n => n.node_id === "stage-0")!;
  await c.req("/api/issues/"+first.issue_id+"/comments","POST",{
    content:"本轮交付记录：已核对直属部门和下级部门两组通讯录人员样本，结果符合预期。",
  });
  await c.send("如果我说验收通过，下一步谁处理什么？我现在只是问问，不要办理。");
  expect(await stages()).toEqual(initial);
  expect((await execution()).participation ?? []).toHaveLength(0);
  await c.send("「确认搜索范围」这轮交付的两组人员样本我已核对，验收通过。请替我办好，推进到「验收范围清单」。");
  await expect.poll(stages,{timeout:45000}).toEqual([["stage-0","accepted",1],["stage-1","running",1]]);
  const accepted = await execution();
  expect(accepted.participation).toEqual([expect.objectContaining({node_id:first.node_id,agent_accepts:1,agent_reworks:0})]);
  expect((await issues()).find(i => i.id === first.issue_id)?.status).toBe("done");
  await c.send("刚才通过的「确认搜索范围」需要返工。新增已停用部门样本，请让原节点重做，复核后再往下走。");
  await expect.poll(async () => (await execution()).nodes.find(n => n.node_id === first.node_id)?.round,{timeout:45000}).toBe(2);
  const rework = await execution();
  const requests = (state: Execution) => state.nodes.find(n => n.node_id === first.node_id)?.rework_requests ?? [];
  expect(requests(rework).join(" ")).toContain("停用");
  expect(rework.nodes.find(n => n.node_id === "stage-1")?.state).toBe("waiting");
  await c.send("给「确认搜索范围」本轮返工再补充一条要求：还要核对兼职人员。加在本轮，不要另起一轮。");
  await expect.poll(async () => requests(await execution()).join(" "),{timeout:45000}).toContain("兼职");
  const amended = await execution();
  expect(requests(amended).join(" ")).toContain("停用");
  expect(amended.participation).toEqual([expect.objectContaining({node_id:first.node_id,agent_accepts:1,agent_reworks:1})]);
  expect(amended.nodes.find(n => n.node_id === first.node_id)).toMatchObject({round:2,state:"running",issue_id:first.issue_id});
  expect(amended.nodes.find(n => n.node_id === "stage-1")?.state).toBe("waiting");
  expect(amended.nodes.map(n => n.issue_id).sort()).toEqual(originalIds);
  expect((await issues()).map(i => i.id).sort()).toEqual(created.map(i => i.id).sort());
  expect((await c.refs()).map(item => item.id)).toEqual([doc.id]);
  await info.attach("delegation-readback",{body:JSON.stringify({session:c.sessionId,reference:doc.id,started,accepted,rework,amended}),contentType:"application/json"});
});

test("Mika clickable delegation advances only the selected review after a member chooses", async ({page,baseURL},info) => {
  test.setTimeout(1500000);
  const c = await openChat(page,baseURL!,info);
  const graph = {
    description:"审批通过后再进行通讯录范围回归。",
    nodes:["范围评审","回归核对"].map((title,i) => ({
      id:"gate"+i,title,description:title+"的人工核对",requires_confirmation:true,assignee:{type:"member",id:c.user.id},
    })),
    edges:[{id:"order",source:"gate0",target:"gate1",kind:"dependency"}],
  };
  const doc = await c.req<Doc>(c.workflows+"/references","POST",{name:c.label,chat_session_id:c.sessionId,project_id:c.project.id,graph});
  const ref=c.workflows+"/references/"+doc.id;
  await c.req(ref+"/apply","POST",{version:doc.version});
  const execution=()=>c.req<Execution>(ref+"/execution");
  await c.req(ref+"/execution/confirm","POST",{plan_hash:(await execution()).plan_hash,authorize_execution:true});
  await expect.poll(async()=>(await execution()).nodes.find(n=>n.node_id==="gate0")?.state,{timeout:45000}).toBe("running");
  const first=(await execution()).nodes.find(n=>n.node_id==="gate0")!;
  await c.req("/api/issues/"+first.issue_id+"/comments","POST",{content:"交付样例：输入选中部门，输出仅含该部门成员。是否还要纳入下级待讨论。"});
  await c.gotoChat();
  await c.send("「范围评审」第1轮我还没决定，先别动任务。让我选两种处理方式：验收通过后继续，或者要求返工补测下级部门。请说明影响，并把这两种选择做成能直接点击的完整答复，等我选了再按所选项办理。");
  const card=page.getByTestId("mika-decision-card");
  await expect(card).toBeVisible({timeout:30000});
  expect((await execution()).participation ?? []).toHaveLength(0);
  const option=card.getByRole("button",{name:/通过/}).filter({hasNotText:/返工|不通过|暂不|不要/});
  await expect(option).toHaveCount(1);
  const path="/api/chat/sessions/"+c.sessionId+"/messages";
  const prior=new Set((await c.req<ChatMessage[]>(path)).map(m=>m.id));
  await card.screenshot({path:info.outputPath("delegate.png")});
  const label=(await option.innerText()).trim();
  const sent=page.waitForResponse(r=>r.request().method()==="POST"&&new URL(r.url()).pathname===path);
  await option.click();
  const response=await sent;
  expect(response.request().postDataJSON().content).toBe(label);
  await c.waitForReply(label,response,prior);
  await expect.poll(async()=>(await execution()).nodes.find(n=>n.node_id==="gate1")?.state,{timeout:45000}).toBe("running");
  const result=await execution();
  expect(result.nodes.find(n=>n.node_id==="gate0")).toMatchObject({state:"accepted",round:1,issue_id:first.issue_id});
  expect(result.participation).toEqual([expect.objectContaining({node_id:"gate0",agent_accepts:1,agent_reworks:0})]);
  await info.attach("clicked-receipt",{body:JSON.stringify({session:c.sessionId,reference:doc.id,label,result}),contentType:"application/json"});
});

test("Mika asks whether a new directory workflow is reusable or for one run", async ({page,baseURL},info) => {
  test.setTimeout(600000);
  const c=await openChat(page,baseURL!,info);
  const {messageId}=await c.send("帮我创建一个工作流，叫「"+c.label+"」，用于通讯录搜索范围核对，先由我核对范围，再由我验收。");
  const card=page.getByTestId("mika-decision-card");
  await expect(card).toBeVisible({timeout:30000});
  await expect(card).toContainText(/模板|复用/);
  await expect(card).toContainText(/实例|这次|本次|启动|执行|运行|安排任务/);
  expect(await c.refs()).toHaveLength(0);
  expect((await c.templates()).filter(d=>d.name===c.label)).toHaveLength(0);
  expect((await c.req<{issues:unknown[]}>("/api/issues?project_id="+c.project.id)).issues).toHaveLength(0);
  await page.reload();
  await expect(card).toBeVisible();
  await card.screenshot({path:info.outputPath("choose-workflow.png")});
  await info.attach("pending-choice",{body:JSON.stringify({session:c.sessionId,messageId}),contentType:"application/json"});
});

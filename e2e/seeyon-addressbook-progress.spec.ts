import { test, expect, type Locator } from "@playwright/test";
import { readFile, writeFile } from "node:fs/promises";
import { TestApiClient } from "./fixtures";
import { recoveryRequest } from "./fixtures/workflow-recovery-runtime";
import zh from "../packages/views/locales/zh-Hans/workflowOrchestration.json" with { type: "json" };
import en from "../packages/views/locales/en/workflowOrchestration.json" with { type: "json" };

test.skip(process.env.MULTICA_RUN_ADDRESSBOOK_E2E !== "1", "Uses the isolated LDAP Docker workspace and controlled runtime");

type NodeState = { node_id: string; state: string; round: number; issue_id: string; run_status?: string; status_disposition?: string; acceptance_evidence?: {note?:string}; allowed_actions: string[] };
type GraphNode = { id: string; title: string; description: string; acceptance?: string; requires_confirmation?: boolean; position: { x: number; y: number } };

async function assertUnobstructed(button:Locator) {
  await expect.poll(()=>button.evaluate(el=>{
    const r=el.getBoundingClientRect(), x=r.x+r.width/2, y=r.y+r.height/2;
    if(r.top<0 || r.bottom>innerHeight || r.left<0 || r.right>innerWidth) return false;
    return el.contains(document.elementFromPoint(x,y));
  }),{message:"Primary action must be visible and clickable without scrolling past an overlay"}).toBe(true);
}

test("通讯录研发流程可从父任务和子任务直接验收，两项 MR 检视通过后只派一次部署", async ({page, context, browser}, info) => {
  const api = new TestApiClient();
  const origin = process.env.PLAYWRIGHT_BASE_URL!;
  const slug = process.env.MULTICA_NODE_COLLAB_WORKSPACE!;
  const commit = process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT!;
  expect(["localhost","127.0.0.1"]).toContain(new URL(origin).hostname);
  expect(await (await page.request.get(origin+"/health")).json()).toMatchObject({commit});
  expect(await (await page.request.get(origin+"/build-info.json")).json()).toMatchObject({source_commit:commit});
  expect(await (await page.request.get(origin+"/api/config")).json()).toMatchObject({auth_provider:"ldap"});
  const login = await api.loginLDAP("admin","admin",{ waitForRateLimit:true });
  await page.setViewportSize({width:1440,height:900});
  const workspace = (await api.getWorkspaces()).find(w=>w.slug===slug);
  expect(workspace).toBeDefined();
  api.setWorkspaceId(workspace!.id); api.setWorkspaceSlug(slug);
  await api.markUserOnboarded();
  const request = (path:string, method="GET", body?:unknown) => recoveryRequest(api,path,method,body);
  const runtimes: {id:string; provider:string;owner_id?:string}[] = await request("/api/runtimes");
  const local = runtimes.filter(r=>r.provider === "claude");
  const runtime = local.find(r=>r.owner_id === login.user.id) ?? (local.length === 1 ? local[0] : undefined);
  expect(runtime,"isolated Docker daemon must be registered").toBeDefined();
  const stamp = Date.now().toString(36);
  const deployAgent = await request("/api/agents","POST",{name:"受控部署验证-"+stamp,runtime_id:runtime!.id});
  const project = await api.createProject("通讯录工作流 "+stamp);
  const parent = await api.createIssue("在通讯录搜索人员时需要将范围限制在所选机构或部门下",{
    project_id:project.id,assignee_type:"member",assignee_id:login.user.id,
  });
  const fixture = JSON.parse(await readFile("server/internal/seeyon/workflows/docs/templates/v8-standard-delivery.json","utf8"));
  // The address-book reference omitted UE and split review between two people.
  const baseNodes: GraphNode[] = fixture.graph.nodes.filter((n:GraphNode)=>n.id!=="ue_design");
  const review = baseNodes.find(n=>n.id==="mr_review")!;
  const scopes=["所选部门","下级部门","跨组织","空条件","无权查看","分页","多岗位","兼职","主岗","禁用人员","接口结果","导出"];
  review.acceptance=[review.acceptance,...scopes.map(scope=>"核对"+scope+"场景的权限范围、前后端提交和测试报告，记录依据与实际结果。")].join("\n");
  const members: {user_id:string;name:string;email:string}[] = await request(`/api/workspaces/${workspace!.id}/members`);
  const owner = members.find(m=>m.user_id===login.user.id)!;
  const firstReviewer = members.find(m=>m.email==="alice@workflow.test") ?? owner;
  const secondReviewer = members.find(m=>m.email==="bob@workflow.test") ?? owner;
  const nodes = [...baseNodes,{...review,id:"mr_review_second",title:"MR 检视二",position:{x:review.position.x,y:review.position.y+220}}].map(n=>({
    ...n, assignee:n.id==="deployment"?{type:"agent",id:deployAgent.id}:{type:"member",
      id:n.id==="mr_review"?firstReviewer.user_id:n.id==="mr_review_second"?secondReviewer.user_id:login.user.id},
  }));
  const edges = fixture.graph.edges.filter((edge:{source:string;target:string})=>edge.source!=="ue_design" && edge.target!=="ue_design");
  edges.push({id:"implemented-second",source:"squad_implementation",target:"mr_review_second",kind:"dependency"},
    {id:"second-deploy",source:"mr_review_second",target:"deployment",kind:"dependency"});
  const base="/api/seeyon/workflows";
  await request(base+"/config","PATCH",{enabled:true});
  const doc=await request(base+"/references","POST",{name:"通讯录研发交付",graph:{nodes,edges},project_id:project.id,issue_id:parent.id});
  const ref=base+"/references/"+doc.id;
  await request(ref+"/apply","POST",{version:doc.version});
  const execution=ref+"/execution";
  const readState=():Promise<{nodes:NodeState[];plan_hash:string}>=>request(execution);
  await request(execution+"/confirm","POST",{plan_hash:(await readState()).plan_hash});
  await expect.poll(async()=>(await readState()).nodes.filter(n=>n.issue_id).length).toBe(14);
  const child=Object.fromEntries((await readState()).nodes.map(n=>[n.node_id,n.issue_id]));
  await page.goto(origin+"/login");
  const signIn = async () => {
    await page.locator('input[autocomplete="username"]').fill("admin");
    await page.locator('input[type="password"]').fill("admin");
    const [response] = await Promise.all([page.waitForResponse(r=>r.url().endsWith("/auth/ldap")),page.locator('button[type="submit"]').click()]);
    return response;
  };
  let signedIn = await signIn();
  if (signedIn.status() === 429) {
    const retryAfter = Number((await signedIn.allHeaders())["retry-after"]);
    await new Promise(resolve=>setTimeout(resolve,(Number.isFinite(retryAfter) && retryAfter > 0 ? retryAfter : 60)*1000+1000));
    signedIn=await signIn();
  }
  expect(signedIn.status()).toBe(200);
  const url=(id:string)=>origin+"/"+slug+"/issues/"+id;
  await page.goto(url(parent.id));
  const map=page.getByTestId("workflow-execution-map");
  const card=(id:string)=>map.locator('[data-testid="workflow-decision-card"][data-node-id="'+id+'"]');
  const translated = (...values: string[]) => new RegExp(values.map(value =>
    value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|"));
  const acceptName=translated(en.execution.accept,zh.execution.accept,en.statusIntent.advance,zh.statusIntent.advance);
  const showCard=async(id:string)=>{
    await card(id).waitFor({state:"attached"});
    if(!await card(id).isVisible()) {
      const steps=map.getByTestId("workflow-current-steps");
      const direct=steps.locator('button[data-node-id="'+id+'"]');
      if(await direct.count()) await direct.click();
      else await steps.getByRole("combobox").selectOption(id);
    }
    await expect(card(id)).toBeVisible();
  };
  const accept=async(id:string)=>{
    await showCard(id);
    await card(id).getByRole("button",{name:acceptName}).click();
    // Wait for the new set of pending steps before choosing another branch.
    // An item can move from the overflow selector to a button after acceptance.
    await expect(card(id)).toHaveCount(0);
  };
  await expect(map.locator(".react-flow__node")).toHaveCount(14);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  const subtaskName=translated(en.progress.viewSubtask,zh.progress.viewSubtask);
  const graphLink=map.locator('.react-flow__node[data-id="product_design"]').getByRole("link",{name:subtaskName});
  // Links may use an issue identifier after the graph resolves its children.
  // Check the workspace and the actual target in both route formats.
  const expectChildLink = async (link: Locator, issueId: string) => {
    await expect(link).toHaveAttribute("href", /.+/);
    const target = new URL((await link.getAttribute("href"))!, origin);
    expect(target.origin).toBe(origin);
    const key = target.pathname.split("/").pop()!;
    expect(target.pathname).toBe(new URL(url(key)).pathname);
    expect((await request("/api/issues/" + key)).id).toBe(issueId);
  };
  await expectChildLink(graphLink, child.product_design);
  await map.getByRole("combobox",{name:/节点详情|Node details/i}).selectOption("product_design");
  const [fromGraph]=await Promise.all([context.waitForEvent("page"),graphLink.click()]);
  await expect(fromGraph.getByTestId("workflow-child-progress")).toBeVisible();
  // The issue route can canonicalize a UUID to the workspace identifier.
  // Verify the original tab still resolves to this exact parent in either form.
  const parentRoute = new URL(page.url());
  expect(parentRoute.origin).toBe(origin);
  expect(parentRoute.pathname.startsWith("/"+slug+"/issues/")).toBe(true);
  const parentKey = parentRoute.pathname.split("/").pop()!;
  expect((await request("/api/issues/"+parentKey)).id).toBe(parent.id);
  await fromGraph.close();
  await accept("product_design");
  for(const id of ["frontend_design","backend_design","test_design"]) await showCard(id);
  for(const id of ["frontend_design","backend_design","test_design"]) await accept(id);
  await accept("design_merge");
  const directLink=card("human_clarification").getByRole("link",{name:subtaskName});
  await expectChildLink(directLink, child.human_clarification);
  const [childPage]=await Promise.all([context.waitForEvent("page"),directLink.click()]);
  const childProgress=childPage.getByTestId("workflow-child-progress");
  await childProgress.getByRole("button",{name:translated(en.progress.addNote,zh.progress.addNote)}).click();
  const discussion=childProgress.getByTestId("workflow-node-discussion");
  const clarification="仅补充本轮决定：搜索范围包含所选部门及下级，待检视原始依据。";
  await discussion.locator('[contenteditable="true"]').fill(clarification);
  await discussion.getByRole("button",{name:/^(发送|Send)$/i}).click();
  await expect(discussion.getByRole("link",{name:new RegExp("搜索范围包含所选部门及下级")})).toBeVisible();
  expect((await readState()).nodes.find(n=>n.node_id==="human_clarification")?.state).not.toBe("accepted");
  await childProgress.getByRole("button",{name:acceptName}).click();
  await expect(card("human_clarification")).toHaveCount(0);
  await accept("squad_implementation");
  await expect(card("mr_review")).toBeVisible();
  await expect(card("mr_review_second")).toBeVisible();
  await page.goto("about:blank");
  await page.goto(url(parent.identifier));
  await expect(card("mr_review").getByRole("button",{name:acceptName})).toBeVisible();
  const firstCard = await card("mr_review").boundingBox();
  const firstAction = await card("mr_review").getByRole("button",{name:acceptName}).boundingBox();
  expect(firstAction!.y-firstCard!.y,"Keep the decision brief compact on first open").toBeLessThan(200);
  expect(firstAction!.y+firstAction!.height,"The member should see the primary action on first open").toBeLessThanOrEqual(900);
  const brief=card("mr_review").getByTestId("workflow-decision-brief");
  await expect(brief).toHaveCSS("overflow-y","auto");
  expect(await brief.evaluate(el=>parseFloat(getComputedStyle(el).maxHeight))).toBeLessThanOrEqual(320);
  const actions=card("mr_review").getByTestId("workflow-decision-actions");
  await expect(actions.getByRole("button").last()).toHaveAccessibleName(acceptName);
  const steps=map.getByTestId("workflow-current-steps");
  await expect(steps.getByRole("button")).toHaveCount(2);
  await expect(steps).toContainText(firstReviewer.name);
  await expect(steps).toContainText(secondReviewer.name);
  await expect(card("mr_review").getByTestId("workflow-decision-brief")).toContainText("MR 检视二");
  await assertUnobstructed(card("mr_review").getByRole("button",{name:acceptName}));
  await page.screenshot({path:info.outputPath("parent-desktop-first-screen.png"),animations:"disabled"});
  await map.screenshot({path:info.outputPath("parallel-review-cards.png")});
  // Independent browser storage keeps mobile panel preferences separate from the desktop.
  const narrowContext=await browser.newContext({locale:"zh-CN",viewport:{width:390,height:844},storageState:await context.storageState()});
  try {
    const narrow=await narrowContext.newPage();
    await narrow.goto(url(parent.id),{waitUntil:"domcontentloaded"});
    const narrowSteps=narrow.getByTestId("workflow-current-steps");
    const narrowCard=(id:string)=>narrow.locator('[data-testid="workflow-decision-card"][data-node-id="'+id+'"]');
    await expect(narrowSteps.getByRole("button")).toHaveCount(2);
    await expect(narrowSteps).toBeInViewport();
    await expect(narrowSteps).toContainText(firstReviewer.name);
    await expect(narrowSteps).toContainText(secondReviewer.name);
    expect(await narrow.evaluate(()=>document.documentElement.scrollWidth<=window.innerWidth)).toBe(true);
    await assertUnobstructed(narrowCard("mr_review").getByRole("button",{name:acceptName}));
    await narrow.screenshot({path:info.outputPath("parent-narrow-first-screen.png"),animations:"disabled"});
    await narrowSteps.locator('button[data-node-id="mr_review_second"]').click();
    await assertUnobstructed(narrowCard("mr_review_second").getByRole("button",{name:acceptName}));
    await narrow.screenshot({path:info.outputPath("parent-narrow-current-action.png"),animations:"disabled"});
  } finally {await narrowContext.close();}
  expect(page.viewportSize()).toEqual({width:1440,height:900});
  await expect(card("mr_review")).toBeVisible();
  const standards=brief.getByText(translated(en.editor.moreDetails,zh.editor.moreDetails),{exact:true});
  await standards.click();
  const actionBeforeScroll = await actions.boundingBox();
  const scrolled = await brief.evaluate(el=>{el.scrollTop=el.scrollHeight; return el.scrollTop;});
  expect(scrolled,"Long standards should scroll inside the brief").toBeGreaterThan(0);
  const actionAfterScroll = await actions.boundingBox();
  expect(Math.abs(actionAfterScroll!.y-actionBeforeScroll!.y)).toBeLessThan(1);
  await standards.click();
  const node=async(id:string)=>(await readState()).nodes.find(n=>n.node_id===id)!;
  const originalRound=(await node("mr_review")).round;
  const peerRound=(await node("mr_review_second")).round;
  await card("mr_review").getByRole("button",{name:translated(en.execution.rework,zh.execution.rework)}).click();
  await card("mr_review").getByRole("textbox",{name:translated(en.execution.reason,zh.execution.reason)}).fill("请核实当前提交的通讯录搜索权限。");
  await card("mr_review").getByRole("button",{name:translated(en.execution.submit,zh.execution.submit)}).click();
  await expect.poll(async()=>(await node("mr_review")).round).toBe(originalRound+1);
  await expect(card("mr_review").getByTestId("workflow-rework-feedback")).toBeVisible();
  await page.screenshot({path:info.outputPath("parent-rework-receipt.png"),animations:"disabled"});
  expect((await node("mr_review_second")).round).toBe(peerRound);
  await page.reload();
  await expect(card("mr_review_second")).toBeVisible();
  // A board-only completion must survive readback without releasing deployment.
  const secondReview = await request("/api/issues/" + child.mr_review_second);
  expect(secondReview.id).toBe(child.mr_review_second);
  // Open the canonical route so URL normalization cannot remount the menu mid-click.
  await childPage.goto(url(secondReview.identifier));
  await expect(childPage.getByTestId("workflow-child-progress")).toBeVisible();
  await childPage.getByRole("button",{name:/^(进行中|In progress)$/i}).click();
  await childPage.getByTestId("workflow-status-options").getByRole("button",{
    name:translated(en.statusIntent.onlyDone,zh.statusIntent.onlyDone),
  }).click();
  await expect.poll(async()=>(await node("mr_review_second")).status_disposition).toBe("deferred");
  await card("mr_review").getByText(translated(en.progress.selectEvidence,zh.progress.selectEvidence)).click();
  const note="已核对当前提交中的组织及部门权限范围";
  await card("mr_review").getByRole("textbox",{name:translated(en.progress.acceptanceNote,zh.progress.acceptanceNote)}).fill(note);
  await accept("mr_review");
  await expect.poll(async()=>(await node("mr_review")).acceptance_evidence?.note).toBe(note);
  const runs=async()=>{const raw=await request("/api/issues/"+child.deployment+"/task-runs");return Array.isArray(raw)?raw:raw.runs??raw.items??raw.tasks;};
  expect(await runs()).toHaveLength(0);
  await childPage.goto(url(secondReview.identifier));
  await expect(childPage.getByTestId("workflow-child-progress")).toBeVisible();
  await childPage.getByTestId("workflow-child-progress").getByRole("button", {
    name: translated(en.progress.advance, zh.progress.advance),
  }).click();
  await expect.poll(async()=>(await node("mr_review_second")).state).toBe("accepted");
  await expect.poll(async()=>(await runs()).length,{timeout:45000}).toBe(1);
  await expect.poll(async()=>(await runs())[0]?.status,{timeout:60000}).toBe("completed");
  expect(await runs()).toHaveLength(1);
  // The controlled executor verifies a real dispatch; simulate the member
  // accepting its deployment report to leave both validation cards available.
  await request("/api/issues/"+child.deployment,"PUT",{status:"done",workflow_status_intent:"advance"});
  await page.reload();await expect(card("mr_review_second")).toHaveCount(0);
  await expect(card("api_validation")).toBeVisible();
  await expect(card("functional_validation")).toBeVisible();
  await expect(card("human_release")).toHaveCount(0);
  await map.screenshot({path:info.outputPath("validation-cards.png")});
  // A colleague can finish one parallel validation without reopening the parent.
  const validation = await request("/api/issues/"+child.api_validation);
  const otherValidation = await request("/api/issues/"+child.functional_validation);
  await page.goto(origin+"/"+slug+"/inbox");
  await page.getByRole("link", {name:translated(en.inbox.title,zh.inbox.title)}).click();
  const queue = page.getByRole("region",{name:translated(en.inbox.title,zh.inbox.title)});
  await queue.getByRole("button",{name:translated(en.inbox.team,zh.inbox.team),exact:true}).first().click();
  const reviewRow = (key:string) => queue.getByRole("button").filter({hasText:key});
  await reviewRow(validation.identifier).click();
  await expect(reviewRow(validation.identifier)).toHaveAttribute("aria-pressed","true");
  await expect(reviewRow(otherValidation.identifier)).toBeVisible();
  await assertUnobstructed(queue.getByRole("button",{name:acceptName}));
  await page.screenshot({path:info.outputPath("workflow-inbox.png"),animations:"disabled"});
  await queue.getByRole("button",{name:acceptName}).click();
  await expect.poll(async()=>(await node("api_validation")).state).toBe("accepted");
  await expect(reviewRow(validation.identifier)).toHaveCount(0);
  await page.reload();
  await expect(reviewRow(otherValidation.identifier)).toBeVisible();
  expect((await node("human_release")).state).toBe("waiting");
  expect(await runs()).toHaveLength(1);
  const evidence=JSON.stringify({
    local_parent:url(parent.id),local_validation:url(child.api_validation),node_count:nodes.length,edge_count:edges.length,commit,
    viewport_height:900,first_accept_bottom:firstAction!.y+firstAction!.height,brief_scroll:scrolled,action_shift:actionAfterScroll!.y-actionBeforeScroll!.y,
    deployment_runs:(await runs()).map((r:{id:string;status:string})=>({id:r.id,status:r.status})),
  },null,2);
  await writeFile(info.outputPath("addressbook-progress.json"),evidence);
  await info.attach("addressbook-progress",{contentType:"application/json",body:evidence});
});

test("通讯录原会话可切换并行检视、发起返工并核对另一项验收", async ({page}, info) => {
  const origin = process.env.PLAYWRIGHT_BASE_URL!;
  const slug = process.env.MULTICA_NODE_COLLAB_WORKSPACE!;
  const commit = process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT!;
  expect(["localhost","127.0.0.1"]).toContain(new URL(origin).hostname);
  expect(await (await page.request.get(origin+"/health")).json()).toMatchObject({commit});
  expect(await (await page.request.get(origin+"/build-info.json")).json()).toMatchObject({source_commit:commit});
  expect(await (await page.request.get(origin+"/api/config")).json()).toMatchObject({auth_provider:"ldap"});
  const api = new TestApiClient();
  const login = await api.loginLDAP("admin","admin",{waitForRateLimit:true});
  const workspace = (await api.getWorkspaces()).find(w=>w.slug===slug)!;
  api.setWorkspaceId(workspace.id);
  api.setWorkspaceSlug(slug);
  await api.markUserOnboarded();
  const request = (path:string,method="GET",body?:unknown) => recoveryRequest(api,path,method,body);
  const runtimes = await request("/api/runtimes");
  const runtime = runtimes.find((r:{provider:string;owner_id:string})=>r.provider==="claude" && r.owner_id===login.user.id);
  const mika = (await request("/api/agents")).find((a:{system_key:string;runtime_id:string})=>a.system_key==="mika" && a.runtime_id===runtime.id)
    ?? await request("/api/agents/mika","POST",{runtime_id:runtime.id,language:"zh"});
  const project = await api.createProject("通讯录会话 "+Date.now().toString(36));
  const title="通讯录 · 部门搜索检视";
  const chat=await request("/api/chat/sessions","POST",{agent_id:mika.id,title,project_id:project.id});
  await request("/api/seeyon/workflows/config","PATCH",{enabled:true});
  const nodes=["前端检视","后端检视","测试验收"].map((name,i)=>({
    id:"review"+i,title:name,description:"核对选中部门及下级范围",requires_confirmation:true,
    position:{x:i===2?350:0,y:i===1?200:0},assignee:{type:"member",id:login.user.id},
  }));
  const edges=[0,1].map(i=>({id:"join"+i,source:"review"+i,target:"review2",kind:"dependency"}));
  const doc=await request("/api/seeyon/workflows/references","POST",{name:title,chat_session_id:chat.id,project_id:project.id,graph:{nodes,edges,description:"核对部门搜索范围后再开展测试验收。"}});
  const ref="/api/seeyon/workflows/references/"+doc.id;
  const applied = await request(ref+"/apply","POST",{version:doc.version});
  await request("/api/chat/sessions/"+chat.id+"/messages","POST",{content:"列出需要检视的通讯录搜索范围。",workflow_reference_id:doc.id,workflow_revision:applied.active_revision});
  const state=async (id:string):Promise<NodeState> => (await request(ref+"/execution")).nodes.find((n:NodeState)=>n.node_id===id);
  await request(ref+"/execution/confirm","POST",{plan_hash:(await request(ref+"/execution")).plan_hash,authorize_execution:true});
  await expect.poll(async()=> (await state("review1"))?.allowed_actions).toContain("accept");
  await page.addInitScript(token=>localStorage.setItem("multica_token",token),api.getToken()!);
  await page.goto(origin+"/"+slug+"/chat?session="+chat.id);
  const decisions=page.getByTestId("chat-workflow-decisions");
  await decisions.getByRole("button",{name:"后端检视"}).click();
  const backend=decisions.getByRole("region",{name:"后端检视"});
  await backend.getByRole("button",{name:new RegExp(zh.execution.rework+"|"+en.execution.rework)}).click();
  const reason="补测停用部门";
  const textbox=backend.getByRole("textbox",{name:new RegExp(zh.execution.reason+"|"+en.execution.reason)});
  await textbox.fill(reason);
  await decisions.getByRole("button",{name:"前端检视"}).click();
  await decisions.getByRole("button",{name:"后端检视"}).click();
  await expect(textbox).toHaveValue(reason);
  await decisions.screenshot({path:info.outputPath("chat-rework.png")});
  await backend.getByRole("button",{name:new RegExp(zh.execution.submit+"|"+en.execution.submit)}).click();
  await expect.poll(async()=>(await state("review1")).round).toBe(2);
  await decisions.getByRole("button",{name:"前端检视"}).click();
  await decisions.getByRole("region",{name:"前端检视"}).getByRole("button",{name:new RegExp(zh.execution.accept+"|"+en.execution.accept)}).click();
  await expect.poll(async()=>(await state("review0")).state).toBe("accepted");
  expect((await state("review2")).state).toBe("waiting");
});

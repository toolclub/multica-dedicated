import { test, expect, type Browser, type Page } from "@playwright/test";
import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { createHash } from "node:crypto";
import { TestApiClient } from "./fixtures";
import { recoveryRequest } from "./fixtures/workflow-recovery-runtime";
import zh from "../packages/views/locales/zh-Hans/workflowOrchestration.json" with {type:"json"};
import en from "../packages/views/locales/en/workflowOrchestration.json" with {type:"json"};

test.skip(!process.env.MULTICA_ADDRESSBOOK_RUNTIME_DIR, "Needs the three isolated address-book test daemons");
test.describe.configure({ mode: "serial", timeout: 10 * 60_000 });
const root=process.env.MULTICA_ADDRESSBOOK_RUNTIME_DIR ?? "";
const origin=process.env.PLAYWRIGHT_BASE_URL!;
const version=process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT!;
type Role="frontend"|"backend"|"qa";
type Worker={agent_id:string;runtime_id:string;daemon_id:string;workdir:string};
type Workers={workspace_id:string;slug:string;roles:Record<Role,Worker>;demo_origin:string};
type Actor={api:TestApiClient; id:string};
type Scenario={reference_id:string;parent_id:string;workspace_id:string;project_id:string;participants:Record<string,string>;parallel_marker:string;steps:Record<string,unknown>};
type Node={node_id:string;issue_id:string;round:number;dispatch_epoch:number;state:string;run_id:string|null;run_status?:string;allowed_actions:string[];rework_requests?:string[];rework_deliveries?:{reason:string;status:string}[];acceptance_evidence?:{note?:string}};
type Execution={version:number;state:string;plan_hash:string;nodes:Node[]};
type TaskRun={id:string;status:string;agent_id:string;runtime_id:string;started_at:string;completed_at:string;issue_id:string};
const json=<T,>(actor:Actor,p:string,verb="GET",body?:unknown):Promise<T>=>recoveryRequest(actor.api,p,verb,body);
const data=<T,>(file:string):Promise<T>=>readFile(file,"utf8").then(JSON.parse);
async function loadEnvironment() {
  const host=new URL(origin);
  expect(["127.0.0.1","localhost"]).toContain(host.hostname);
  expect(host.port).toBeTruthy();
  const [health,build,config,workers]=await Promise.all([
    fetch(origin+"/health").then(r=>r.json()),fetch(origin+"/build-info.json").then(r=>r.json()),
    fetch(origin+"/api/config").then(r=>r.json()),data<Workers>(path.join(root,"workers.json")),
  ]);
  expect([health.commit,build.source_commit]).toEqual([version,version]);expect(config.auth_provider).toBe("ldap");
  const actors:Record<string,Actor>={};
  for(const name of ["admin","alice","bob"]) {
    const api=new TestApiClient();
    const login=await api.loginLDAP(name,process.env["MULTICA_NODE_COLLAB_"+name.toUpperCase()+"_PASSWORD"] ?? name,{waitForRateLimit:true});
    expect((await api.getWorkspaces()).find(w=>w.id===workers.workspace_id)?.slug).toBe(workers.slug);
    api.setWorkspaceId(workers.workspace_id);api.setWorkspaceSlug(workers.slug);
    actors[name]={api,id:login.user.id};
  }
  return {workers,actors};
}
let environment:ReturnType<typeof loadEnvironment> | undefined;
const setup=()=>environment ??= loadEnvironment();
let referenceId=process.env.MULTICA_ADDRESSBOOK_REFERENCE;
const keyFile=(id:string)=>path.join(root,"scenarios",id+".json");

test("create the V8 reference and bind its machine steps before starting coordination",async()=>{
  const {workers,actors}=await setup();
  const admin=actors.admin!;
  const doc=await data<{graph:{nodes:Array<{id:string;title:string;position:{x:number;y:number}}>;edges:Array<{source:string;target:string;kind:string;id:string}>}}>("server/internal/seeyon/workflows/docs/templates/v8-standard-delivery.json");
  const base=doc.graph.nodes.filter(n=>n.id!=="ue_design");
  const review=base.find(n=>n.id==="mr_review")!;
  const assignment:Record<string,Role>={frontend_design:"frontend",backend_design:"backend",squad_implementation:"qa",deployment:"qa",api_validation:"qa"};
  const nodes=[...base,{...review,id:"mr_review_second",title:"MR 检视二",position:{x:review.position.x,y:review.position.y+220}}].map(n=>({
    ...n,requires_confirmation:true,
    assignee:assignment[n.id]?{type:"agent",id:workers.roles[assignment[n.id]!].agent_id}:
      {type:"member",id:actors[n.id==="mr_review_second"?"bob":n.id==="mr_review"?"alice":"admin"]!.id},
  }));
  const edges=doc.graph.edges.filter(e=>e.source!=="ue_design"&&e.target!=="ue_design");
  edges.push({id:"implemented-second",source:"squad_implementation",target:"mr_review_second",kind:"dependency"},
    {id:"second-deploy",source:"mr_review_second",target:"deployment",kind:"dependency"});
  expect(nodes).toHaveLength(14);
  const project=await admin.api.createProject("通讯录多机联调 "+Date.now().toString(36));
  const parent=await admin.api.createIssue("通讯录范围限制 · 三机开发、检视与联调",{project_id:project.id,description:"所选部门及其下级可见，禁止越权查询。前后端独立交付，双人检视、真实部署和接口验证后放行。",assignee_type:"member",assignee_id:admin.id});
  const endpoint="/api/seeyon/workflows";
  const reference=await json<{id:string;version:number}>(admin,endpoint+"/references","POST",{name:"通讯录 14 节点 · 三机联调",graph:{nodes,edges},issue_id:parent.id,project_id:project.id});
  const ref=endpoint+"/references/"+reference.id;
  const sources={frontend:"frontend_design",backend:"backend_design"}, marker="parallel-"+reference.id;
  const scenario:Scenario={workspace_id:workers.workspace_id,reference_id:reference.id,parent_id:parent.id,project_id:project.id,
    participants:Object.fromEntries(Object.entries(actors).map(([name,a])=>[name,a.id])),parallel_marker:marker,
    steps:{frontend_design:{action:"frontend",hold_until:marker,hold_round:1},backend_design:{action:"backend",hold_until:marker,hold_round:1},
      squad_implementation:{action:"qa",sources},deployment:{action:"deploy",sources},api_validation:{action:"qa",sources}}};
  await writeFile(keyFile(reference.id),JSON.stringify(scenario,null,2),{flag:"wx"});
  referenceId=reference.id;
  await json(admin,ref+"/apply","POST",{version:reference.version});
  const before=await json<Execution>(admin,ref+"/execution");
  await json(admin,ref+"/execution/confirm","POST",{plan_hash:before.plan_hash});
  await expect.poll(async()=>(await json<Execution>(admin,ref+"/execution")).nodes.filter(n=>n.issue_id).length,{timeout:60000}).toBe(14);
  console.log("Address-book fixture",reference.id,origin+"/"+workers.slug+"/issues/"+parent.id);
});

async function browserFor(browser:Browser,actor:Actor,target:string) {
  const context=await browser.newContext({locale:"zh-CN",viewport:{width:1440,height:900}});
  await context.addInitScript(token=>{
    localStorage.setItem("multica_token",token);
    localStorage.setItem("multica:chat:isOpen","false");
  },actor.api.getToken()!);
  const page=await context.newPage();
  await actor.api.markUserOnboarded();
  await page.goto(target,{waitUntil:"domcontentloaded"});
  return {page,context};
}
function translated(...items:string[]) {return new RegExp(items.map(i=>i.replace(/[.*+?^${}()|[\]\\]/g,"\\$&")).join("|"));}
const acceptName=translated(en.execution.accept,zh.execution.accept);
async function workflow() {
  const {workers,actors}=await setup();
  const id=referenceId;
  if(!id || !/^[0-9a-f-]{36}$/.test(id)) throw Error("Run the preparation step or select its exact MULTICA_ADDRESSBOOK_REFERENCE.");
  const scenario=await data<Scenario>(keyFile(id));
  expect(scenario.workspace_id).toBe(workers.workspace_id);
  const endpoint="/api/seeyon/workflows/references/"+id+"/execution";
  const state=()=>json<Execution>(actors.admin!,endpoint);
  const node=async(key:string)=>(await state()).nodes.find(n=>n.node_id===key)!;
  const runList=async(key:string)=>json<TaskRun[]>(actors.admin!,"/api/issues/"+(await node(key)).issue_id+"/task-runs");
  const parentURL=origin+"/"+workers.slug+"/issues/"+scenario.parent_id;
  const card=(page:Page,key:string)=>page.getByTestId("workflow-execution-map").locator('[data-testid="workflow-decision-card"][data-node-id="'+key+'"]');
  const accept=async(page:Page,key:string,note?:string)=>{
    const panel=card(page,key);
    await expect(panel).toBeAttached({timeout:60_000});
    if (!await panel.isVisible()) {
      await page.getByTestId("workflow-execution-map").getByRole("combobox",{name:/节点详情|Node details/i}).selectOption(key);
    }
    await expect(panel).toBeVisible({timeout:60_000});
    if(note){
      await panel.getByText(translated(en.progress.selectEvidence,zh.progress.selectEvidence)).click();
      await panel.getByRole("textbox",{name:translated(en.progress.acceptanceNote,zh.progress.acceptanceNote)}).fill(note);
    }
    const ok=page.waitForResponse(r=>r.request().method()==="POST"&&r.url().endsWith(endpoint+"/accept")&&r.request().postDataJSON()?.node_id===key);
    await panel.getByRole("button",{name:acceptName}).click();
    const reply=await ok;expect(reply.status(),key+" "+(reply.ok()?"":await reply.text())).toBe(200);
    await expect.poll(async()=>(await node(key)).state,{timeout:60_000}).toBe("accepted");
  };
  const review=async(key:string,role:Role)=>{
    await expect.poll(async()=>{const n=await node(key);return [n.state,n.run_status,n.allowed_actions.includes("accept")];},
      {timeout:100_000,message:key+" should have a completed run and an actual delivery"}).toEqual(["review","completed",true]);
    const n=await node(key),run=(await runList(key)).find(r=>r.id===n.run_id);
    expect(run).toMatchObject({agent_id:workers.roles[role].agent_id,runtime_id:workers.roles[role].runtime_id,issue_id:n.issue_id,status:"completed"});
    return {issue:n.issue_id,round:n.round,task:n.run_id!,runtime:run!.runtime_id,agent:run!.agent_id};
  };
  return {workers,actors,scenario,endpoint,state,node,runList,parentURL,card,accept,review};
}

test("real frontend and backend overlap; frontend rework produces a new artifact while backend remains intact",async({browser})=>{
  const wf=await workflow(),{page,context}=await browserFor(browser,wf.actors.admin!,wf.parentURL);
  try {
    await expect(page.getByTestId("workflow-execution-map").locator(".react-flow__node")).toHaveCount(14);
    await wf.accept(page,"product_design","范围包含所选部门及其下级；跨组织或越权访问必须拒绝。");
    const marker=wf.scenario.parallel_marker;
    const waitingTrace=async(role:Role,issueId:string,expectedMarker=marker)=>{try {
      const lines=(await readFile(path.join(root,role,"trace.jsonl"),"utf8")).trim().split("\n");
      return lines.map(s=>JSON.parse(s)).some(r=>r.event==="awaiting_release"&&r.issueId===issueId&&r.marker===expectedMarker);
    } catch{return false;}};
    await expect.poll(async()=>{
      const [f,b]=await Promise.all([wf.node("frontend_design"),wf.node("backend_design")]);
      return [f.run_status,b.run_status,await waitingTrace("frontend",f.issue_id),await waitingTrace("backend",b.issue_id)];
    },{timeout:100_000,message:"two independent daemons must be working on this flow before releasing either"}).toEqual(["running","running",true,true]);
    await writeFile(path.join(root,"scenarios",marker),"observed both workers\n");
    const [first,backend]=await Promise.all([wf.review("frontend_design","frontend"),wf.review("backend_design","backend")]);
    const [fr,br]=await Promise.all([wf.runList("frontend_design"),wf.runList("backend_design")]);
    const overlap=Math.min(Date.parse(fr[0]!.completed_at),Date.parse(br[0]!.completed_at))-Math.max(Date.parse(fr[0]!.started_at),Date.parse(br[0]!.started_at));
    expect(overlap).toBeGreaterThan(0);
    await wf.accept(page,"backend_design");
    const reason="请在搜索结果上方明确显示当前部门范围，以及是否包含下级部门";
    const coldJoin=await wf.node("design_merge");
    expect(coldJoin.state).toBe("waiting");
    const secondMarker="rework-"+wf.scenario.reference_id;
    wf.scenario.steps.frontend_design={action:"frontend",hold_round:first.round+1,hold_until:secondMarker};
    await writeFile(keyFile(wf.scenario.reference_id),JSON.stringify(wf.scenario));
    const panel=wf.card(page,"frontend_design");await panel.getByRole("button",{name:translated(en.execution.rework,zh.execution.rework)}).click();
    const impact=panel.getByTestId("workflow-rework-scope");
    await expect(impact).toContainText(translated(en.impact.wait,zh.impact.wait));
    await expect(impact).toContainText("设计合并");
    await expect(impact).not.toContainText(translated(en.impact.restart,zh.impact.restart));
    await panel.getByRole("textbox",{name:translated(en.execution.reason,zh.execution.reason)}).fill(reason);
    await panel.getByRole("button",{name:translated(en.execution.submit,zh.execution.submit)}).click();
    await expect.poll(async()=>(await wf.node("frontend_design")).round).toBe(first.round+1);
    await expect.poll(async()=>{
      const current=await wf.node("frontend_design");
      return current.run_status==="running" && await waitingTrace("frontend",current.issue_id,secondMarker);
    },{timeout:100_000}).toBe(true);
    const observed=await wf.state();
    const working=observed.nodes.find(n=>n.node_id==="frontend_design")!;
    try {
      await json(wf.actors.bob!,wf.endpoint+"/rework","POST",{
        version:observed.version,node_id:working.node_id,round:working.round,dispatch_epoch:working.dispatch_epoch,reason,
      });
      const extra = "同时核对停用部门的搜索结果";
      const amendment = {version:observed.version, node_id:working.node_id, round:working.round,
        dispatch_epoch:working.dispatch_epoch, reason:extra, amendment:true};
      await json(wf.actors.bob!,wf.endpoint+"/rework","POST",amendment);
      await json(wf.actors.bob!,wf.endpoint+"/rework","POST",amendment);
      const after=await wf.node("frontend_design");
      expect(after.rework_requests?.filter(r => r === extra)).toHaveLength(1);
      expect(after.rework_deliveries?.filter(r => r.reason === extra)).toHaveLength(1);
      await expect(panel.getByText(extra, {exact:false}).first()).toBeVisible();
      expect(after).toMatchObject({round:first.round+1,run_id:working.run_id,run_status:"running"});
    } finally {
      await writeFile(path.join(root,"scenarios",secondMarker),"continue same second round\n");
    }
    const second=await wf.review("frontend_design","frontend");
    expect(await wf.node("design_merge")).toMatchObject({round:coldJoin.round,issue_id:coldJoin.issue_id,state:"waiting"});
    expect(second.issue).toBe(first.issue);expect(second.task).not.toBe(first.task);
    expect(await wf.node("backend_design")).toMatchObject({round:backend.round,run_id:backend.task,state:"accepted"});
    expect((await wf.runList("backend_design")).map(t=>t.id)).toEqual([backend.task]);
    await wf.accept(page,"frontend_design");
    expect((await wf.node("design_merge")).state).toBe("waiting");
    expect(await wf.runList("design_merge")).toHaveLength(0);
    await wf.accept(page,"test_design","覆盖一级部门、子部门、兄弟部门及禁止越权场景。");
    await wf.accept(page,"design_merge","采用前端返工后的版本，后台采用已验收的原轮次。");
    await wf.accept(page,"human_clarification","按本轮前后端方案实施并联调，部门包含下级时展示范围标题。");
    await writeFile(path.join(root,"scenarios",wf.scenario.reference_id+"-parallel-proof.json"),JSON.stringify({overlap,first,second,backend},null,2));
    console.log("Parallel/rework proof",wf.scenario.reference_id,first.task,second.task,backend.task,overlap);
  } finally {await context.close();}
});

type Identity={issue:string;round:number;task:string;runtime:string;agent:string};
type Artifact={id:string;filename:string};
type Receipt={
  workspaceId:string;ref:string;nodeId:string;issueId:string;round:number;taskId:string;runtimeId:string;daemonId:string;agentId:string;
  result:string;testsPassed:number;sha256:Record<string,string>;
  inputs:Record<string,{issueId:string;taskId:string;round:number;artifactId:string;receiptId:string;sha256:string;runtimeId:string}>;
};
async function bytes(actor:Actor,id:string) {
  const meta=await json<{download_url:string}>(actor,"/api/attachments/"+id);
  const url=new URL(meta.download_url,origin);
  expect(["localhost","127.0.0.1","frontend","backend"]).toContain(url.hostname);
  const response=await actor.api.request(url.pathname+url.search);
  expect(response.ok,"download "+id).toBe(true);
  return Buffer.from(await response.arrayBuffer());
}
const digest=(content:Buffer)=>createHash("sha256").update(content).digest("hex");
async function output(actor:Actor,wf:Awaited<ReturnType<typeof workflow>>,key:string,id:Identity,role:Role,tests:number) {
  const artifacts=await json<Artifact[]>(actor,"/api/issues/"+id.issue+"/attachments");
  for (const a of artifacts.filter(a=>a.filename==="addressbook-"+role+"-receipt.json")) {
    const receipt=JSON.parse((await bytes(actor,a.id)).toString()) as Receipt;
    if (receipt.taskId!==id.task) continue;
    expect(receipt).toMatchObject({workspaceId:wf.workers.workspace_id,ref:wf.scenario.reference_id,nodeId:key,issueId:id.issue,
      round:id.round,taskId:id.task,agentId:id.agent,runtimeId:id.runtime,daemonId:wf.workers.roles[role].daemon_id,result:"pass",testsPassed:tests});
    for (const [name,sha] of Object.entries(receipt.sha256)) {
      const matches=await Promise.all(artifacts.filter(f=>f.filename===name).map(async f=>digest(await bytes(actor,f.id))));
      expect(matches,"actual stored bytes for "+key+" "+name).toContain(sha);
    }
    return {receiptId:a.id,receipt};
  }
  throw Error("No stored receipt for "+key+" task "+id.task);
}

test("two reviewers release deployment once, QA checks current source bytes, and the 14-node flow completes",async({browser},info)=>{
  const wf=await workflow();
  const proof=await data<{overlap:number;first:Identity;second:Identity;backend:Identity}>(path.join(root,"scenarios",wf.scenario.reference_id+"-parallel-proof.json"));
  const admin=wf.actors.admin!;
  const [first,second,backend]=await Promise.all([output(admin,wf,"frontend_design",proof.first,"frontend",3),
    output(admin,wf,"frontend_design",proof.second,"frontend",4),output(admin,wf,"backend_design",proof.backend,"backend",6)]);
  expect(first.receipt.sha256["addressbook-ui.mjs"]).not.toBe(second.receipt.sha256["addressbook-ui.mjs"]);
  const qaProof=async(key:string)=>{
    const run=await wf.review(key,"qa");
    const artifact=await output(admin,wf,key,run,"qa",5);
    for (const [role,producer,file] of [["frontend",second,"addressbook-ui.mjs"],["backend",backend,"addressbook-api.mjs"]] as const) {
      const input=artifact.receipt.inputs[role]!;
      expect(input).toMatchObject({issueId:producer.receipt.issueId,taskId:producer.receipt.taskId,round:producer.receipt.round,
        runtimeId:producer.receipt.runtimeId,receiptId:producer.receiptId,sha256:producer.receipt.sha256[file]});
      expect(digest(await bytes(admin,input.artifactId))).toBe(input.sha256);
    }
    return {run,...artifact};
  };
  const a=await browserFor(browser,admin,wf.parentURL);
  const alice=await browserFor(browser,wf.actors.alice!,wf.parentURL);
  const bob=await browserFor(browser,wf.actors.bob!,wf.parentURL);
  try {
    const integration=await qaProof("squad_implementation");
    await wf.accept(a.page,"squad_implementation","已复核 QA 联调 5 项与前端第 2 轮、后端第 1 轮的原始附件摘要。");
    const check1="前端检视：已核对返工新增的部门范围标题。SHA-256 "+second.receipt.sha256["addressbook-ui.mjs"];
    const check2="后端检视：已核对禁止查询外部门的契约测试。SHA-256 "+backend.receipt.sha256["addressbook-api.mjs"];
    expect(wf.actors.alice!.id).not.toBe(wf.actors.bob!.id);
    await wf.accept(alice.page,"mr_review",check1);
    expect(await wf.runList("deployment")).toHaveLength(0);
    expect((await wf.node("mr_review_second")).state).not.toBe("accepted");
    await wf.accept(bob.page,"mr_review_second",check2);
    expect((await wf.node("mr_review")).acceptance_evidence?.note).toBe(check1);
    expect((await wf.node("mr_review_second")).acceptance_evidence?.note).toBe(check2);
    const deployment=await qaProof("deployment");
    expect(await wf.runList("deployment")).toHaveLength(1);
    const live=await fetch(wf.workers.demo_origin+"/health");
    expect(live.status).toBe(200);
    const liveHealth=await live.json();
    expect(JSON.stringify(liveHealth)).toContain(deployment.run.task);
    await wf.accept(a.page,"deployment","本地隔离服务已通过健康、部门搜索与越权 403 检查。");
    const validation=await qaProof("api_validation");
    await wf.accept(a.page,"api_validation","接口联调 5 项通过，核对 TAP、当前两份输入及其摘要。");
    await wf.accept(bob.page,"functional_validation","核对已部署的前端范围标题与接口对父子部门的返回。");
    await wf.accept(a.page,"human_release","双人检视与接口、功能验证均完成。批准本地放行。");
    await wf.accept(a.page,"retrospective","复盘：仅前端补范围标题，后端原交付复用；QA 消费前端第 2 轮。");
    await expect.poll(async()=>(await wf.state()).state,{timeout:60_000}).toBe("completed");
    await a.page.reload();
    const participation=a.page.getByTestId("workflow-participation");
    await participation.locator("summary").click();
    const frontendRow=participation.getByRole("row").filter({has:a.page.getByRole("link",{name:"开发设计 · 前端",exact:true})});
    await expect(frontendRow.getByRole("cell")).toHaveText(["1","1","0","0"]);
    await participation.screenshot({path:info.outputPath("decision-history.png")});
    const final=await wf.state();expect(final.nodes).toHaveLength(14);expect(final.nodes.every(n=>n.state==="accepted")).toBe(true);
    const result={reference:wf.scenario.reference_id,parent:wf.parentURL,source:version,workflow:final.state,graph:final.nodes,
      reviewers:{first:wf.actors.alice!.id,second:wf.actors.bob!.id},parallel:proof.overlap,outputs:{first,second,backend,integration,deployment,validation},demo:wf.workers.demo_origin,health:liveHealth};
    await writeFile(path.join(root,"scenarios",wf.scenario.reference_id+"-completed.json"),JSON.stringify(result,null,2));
    await info.attach("verified-addressbook",{body:JSON.stringify(result,null,2),contentType:"application/json"});
    await a.page.getByTestId("workflow-execution-map").screenshot({path:info.outputPath("completed.png")});
    console.log("Verified",wf.parentURL,"14/14 completed",wf.workers.demo_origin);
  } finally {await Promise.all([a.context.close(),alice.context.close(),bob.context.close()]);}
});

test("reworking an already accepted MR review preserves the other reviewer and reopens only dependent work", async ({browser}, info) => {
  const wf = await workflow();
  const before = await wf.state();
  expect(before.state).toBe("completed");
  const initial = new Map(before.nodes.map(node => [node.node_id, node]));
  const affected = ["mr_review", "deployment", "api_validation", "functional_validation", "human_release", "retrospective"];
  const source = initial.get("mr_review")!;
  const member = wf.actors.alice!;
  const {page, context} = await browserFor(browser, member, wf.parentURL);
  try {
    await json(member, wf.endpoint + "/rework", "POST", {
      version:before.version, node_id:source.node_id, round:source.round, dispatch_epoch:source.dispatch_epoch,
      reason:"重新核对前端 MR 的通讯录部门范围，并复验本次部署。",
    });
    await expect.poll(async () => (await wf.node("mr_review")).round).toBe(source.round + 1);
    const after = await wf.state();
    for (const node of after.nodes) {
      const prior = initial.get(node.node_id)!;
      expect(node.issue_id).toBe(prior.issue_id);
      if (affected.includes(node.node_id)) {
        expect(node.round, node.node_id).toBe(prior.round + 1);
        expect(node.state, node.node_id).not.toBe("accepted");
      } else {
        expect(node, node.node_id).toMatchObject({round:prior.round, state:"accepted", run_id:prior.run_id});
      }
    }
    expect(await wf.runList("deployment")).toHaveLength(1);
    await wf.accept(page, "mr_review");
    const deployment = await wf.review("deployment", "qa");
    expect(deployment.task).not.toBe(initial.get("deployment")!.run_id);
    expect(await wf.runList("deployment")).toHaveLength(2);
    await wf.accept(page, "deployment");
    await wf.review("api_validation", "qa");
    await wf.accept(page, "api_validation");
    expect((await wf.node("human_release")).state).toBe("waiting");
    await wf.accept(page, "functional_validation");
    await wf.accept(page, "human_release");
    await wf.accept(page, "retrospective");
    await expect.poll(async () => (await wf.state()).state).toBe("completed");
    expect(await wf.runList("deployment")).toHaveLength(2);
    await writeFile(info.outputPath("rework-after-completion.json"), JSON.stringify({
      parent:wf.parentURL, affected, retained:before.nodes.filter(n=>!affected.includes(n.node_id)).map(n=>n.node_id),
      oldDeployment:initial.get("deployment")!.run_id, newDeployment:deployment.task, state:"completed",
    }, null, 2));
  } finally { await context.close(); }
});

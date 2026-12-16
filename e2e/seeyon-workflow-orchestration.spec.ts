import "./env";
import { test, expect } from "@playwright/test";
import { TestApiClient } from "./fixtures";
import { appRail } from "./helpers";

test("a confirmed workflow preserves parallel barriers, shows live tasks and supports rework", async ({ page }, testInfo) => {
  test.skip(!process.env.MULTICA_E2E_LDAP_USERNAME || !process.env.MULTICA_E2E_LDAP_PASSWORD, "Requires an isolated LDAP verification directory");
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const detailRequests: string[] = [];
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (request.method() === "GET" && /^\/api\/issues\/[0-9a-f-]+$/.test(path)) detailRequests.push(path);
  });
  const login = await api.loginLDAP(process.env.MULTICA_E2E_LDAP_USERNAME!, process.env.MULTICA_E2E_LDAP_PASSWORD!, { waitForRateLimit: true });
  const suffix = Date.now().toString(36);
  let workspaceCreated = false;
  let succeeded = false;
  const json = async (path: string, method = "GET", body?: unknown) => {
    const res = await api.request(path, { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
    expect(res.ok, `${method} ${path}: ${res.status} ${res.ok ? "" : await res.text()}`).toBeTruthy();
    return res.json();
  };
  try {
    const workspace = await json("/api/workspaces", "POST", { name: "Workflow orchestration verification", slug: `workflow-guard-${suffix}` });
    api.setWorkspaceId(workspace.id);
    api.setWorkspaceSlug(workspace.slug);
    workspaceCreated = true;
    await api.markUserOnboarded();
    const project = await api.createProject("Workflow guard verification");
    const parent = await api.createIssue("Deliver the parallel workflow", { project_id: project.id, status: "in_progress", assignee_type: "member", assignee_id: login.user.id });
    await json("/api/seeyon/workflows/config", "PATCH", { enabled: true });
    const ids = ["requirements", "design", "test-design", "acceptance"];
    const titles = ["Confirm requirements", "Design implementation", "Design tests", "Accept delivery"];
    const graph = {
      description: "Deliver the tested parallel plan with recorded acceptance and a controlled rework round.",
      nodes: ids.map((id, index) => ({ id, title: titles[index], description: `Produce and review ${titles[index]}`, assignee: { type: "member", id: login.user.id, name: "Workflow Alice" }, position: { x: index === 0 ? 0 : index === 3 ? 600 : 300, y: index === 2 ? 260 : index === 3 ? 130 : 0 }, requires_confirmation: true })),
      edges: [[0,1],[0,2],[1,3],[2,3]].map(([source,target], index) => ({ id:`edge-${index}`,source:ids[source!]!,target:ids[target!]!,kind:"dependency" })),
    };
    const reference = await json("/api/seeyon/workflows/references", "POST", { name:"Parallel delivery", project_id:project.id, issue_id:parent.id, graph });
    await json(`/api/seeyon/workflows/references/${reference.id}/apply`, "POST", { version:reference.version });
    const path = `/api/seeyon/workflows/references/${reference.id}/execution`;
    const read = () => json(path);
    const initial = await read();
    expect(initial.state).toBe("unconfirmed");
    await page.addInitScript((token) => { localStorage.setItem("multica_token",token); localStorage.setItem("multica:chat:isOpen","false"); },api.getToken()!);
    await page.setViewportSize({width:1600,height:1000});
    await page.goto(`/${workspace.slug}/issues/${parent.identifier}`, {waitUntil:"domcontentloaded"});
    await page.getByRole("button", {name:/Workflow: Parallel delivery/}).click();
    const dialog = page.getByRole("dialog").filter({has:page.getByRole("heading",{name:"Reference workflow"})});
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button",{name:"Confirm this plan"}).click();
    await expect(dialog.getByText("Coordinating",{exact:true})).toBeVisible();
    const settle = async (nodeId: string, state: string) => {
      await expect.poll(async () => (await read()).nodes.find((node: {node_id:string}) => node.node_id===nodeId)?.state, {timeout:45_000,intervals:[500,1000]}).toBe(state);
      return read();
    };
    const first = await settle("requirements","running");
    expect(first.nodes.find((node:{node_id:string})=>node.node_id==="design").state).toBe("waiting");
    await page.screenshot({animations:"disabled",path:testInfo.outputPath("01-confirmed-workflow.png"),fullPage:true});
    await expect.poll(async () => (await read()).nodes.filter((node:{issue_id:string}) => !!node.issue_id).length).toBe(4);
    const linked = await read();
    const linkedScope = linked.nodes.find((node:{node_id:string}) => node.node_id === "requirements");
    const scopeFact = linked.issue_facts.find((issue: { id: string }) => issue.id === linkedScope.issue_id);
    expect(scopeFact.identifier).toBeTruthy();
    await expect(dialog.locator(`a[href="/${workspace.slug}/issues/${scopeFact.identifier}"]`)).toBeVisible({timeout:15_000});
    const refreshed = page.waitForResponse((response) => response.url().endsWith(path) && response.request().method() === "GET");
    await dialog.getByRole("button", {name:"Refresh progress",exact:true}).click();
    await refreshed;
    await dialog.getByRole("button", {name:"Pause coordination"}).click();
    await expect(dialog.getByText("Coordination paused",{exact:true})).toBeVisible();
    await page.screenshot({animations:"disabled",path:testInfo.outputPath("01b-coordination-paused.png"),fullPage:true});
    await dialog.getByRole("button", {name:"Resume coordination"}).click();
    await expect(dialog.getByText("Coordinating",{exact:true})).toBeVisible();
    const finish = async (nodeId:string) => {
      const before=await read();
      const node=before.nodes.find((item:{node_id:string})=>item.node_id===nodeId);
      await api.updateIssue(node.issue_id,{status:"in_review"});
      const review=await settle(nodeId,"review");
      if (nodeId === "acceptance") {
        await dialog.getByRole("combobox", {name:"Node details"}).selectOption(nodeId);
        await expect(dialog.getByRole("button", {name:"Accept this round"})).toBeVisible({timeout:15_000});
        await page.screenshot({animations:"disabled",path:testInfo.outputPath("02b-review-selected.png"),fullPage:true});
        await dialog.getByRole("button", {name:"Accept this round"}).click();
      } else {
        const fact=review.issue_facts.find((item:{id:string})=>item.id===node.issue_id);
        await json(`${path}/accept`,"POST",{version:review.version,node_id:nodeId,round:node.round,issue_revision:fact.revision});
      }
    };
    await finish("requirements");
    await settle("design","running");
    await settle("test-design","running");
    await finish("design");
    expect((await read()).nodes.find((node:{node_id:string})=>node.node_id==="acceptance").state).toBe("waiting");
    await finish("test-design");
    await settle("acceptance","running");
    await page.screenshot({animations:"disabled",path:testInfo.outputPath("02-parallel-join.png"),fullPage:true});
    const beforeRework=await read();
    await json(`${path}/rework`,"POST",{version:beforeRework.version,node_id:"design",reason:"Update implementation for the revised input"});
    const rework=await settle("design","running");
    expect(rework.nodes.find((node:{node_id:string})=>node.node_id==="design").round).toBe(2);
    expect(rework.nodes.find((node:{node_id:string})=>node.node_id==="test-design").state).toBe("accepted");
    expect(rework.nodes.find((node:{node_id:string})=>node.node_id==="acceptance").state).toBe("waiting");
    await finish("design");
    await settle("acceptance","running");
    await finish("acceptance");
    await expect.poll(async () => (await read()).state,{timeout:30_000}).toBe("completed");
    expect((await read()).issue_facts.every((fact:{status:string;category?:string}) => fact.status === "done" || fact.category === "done")).toBe(true);
    const childIds = (await read()).nodes.map((node:{issue_id:string}) => node.issue_id);
    expect(detailRequests.filter((path) => childIds.some((id:string) => path === `/api/issues/${id}`))).toEqual([]);
    await expect(dialog.getByText("Workflow complete",{exact:true})).toBeVisible({timeout:15_000});
    await page.screenshot({animations:"disabled",path:testInfo.outputPath("03-rework-completed.png"),fullPage:true});
    const {writeFile} = await import("node:fs/promises");
    await writeFile(testInfo.outputPath("demo.json"), JSON.stringify({username:"alice",workspace:workspace.slug,parentId:parent.id,referenceId:reference.id,url:`http://localhost:18911/${workspace.slug}/issues/${parent.id}`},null,2));
    succeeded = true;
  } finally {
    if(workspaceCreated && (!succeeded || process.env.MULTICA_E2E_KEEP_DEMO !== "1")) await api.deleteWorkspace();
  }
});

test("Docker workers preserve mixed assignees, round isolation and coordination across restart", async ({ page }, testInfo) => {
  test.skip(!process.env.MULTICA_E2E_RUNTIME_DIR || !process.env.MULTICA_E2E_BOB_PASSWORD, "Requires task-owned Docker workers and isolated LDAP credentials");
  test.setTimeout(240_000);
  const { readFile, writeFile } = await import("node:fs/promises");
  const { execFileSync } = await import("node:child_process");
  const dir=process.env.MULTICA_E2E_RUNTIME_DIR!;
  const compose=["compose","-f",`${dir}/compose.json`];
  const alice=new TestApiClient(),bob=new TestApiClient();
  const a=await alice.loginLDAP("alice",process.env.MULTICA_E2E_LDAP_PASSWORD!, { waitForRateLimit: true });
  const b=await bob.loginLDAP("bob",process.env.MULTICA_E2E_BOB_PASSWORD!, { waitForRateLimit: true });
  const json=async(api:TestApiClient,path:string,method="GET",body?:unknown)=>{
    const res=await api.request(path,{method,...(body===undefined?{}:{body:JSON.stringify(body)})});
    expect(res.ok,`${method} ${path}: ${res.status} ${res.ok?"":await res.text()}`).toBeTruthy();
    return res.json();
  };
  const workspace=await json(alice,"/api/workspaces","POST",{name:"Mixed workflow protocol verification",slug:`workflow-mixed-${Date.now().toString(36)}`});
  let succeeded = false;
  alice.setWorkspaceId(workspace.id);alice.setWorkspaceSlug(workspace.slug);
  try {
    const invitation=await json(alice,`/api/workspaces/${workspace.id}/members`,"POST",{email:b.user.email,role:"member"});
    await json(bob,`/api/invitations/${invitation.id}/accept`,"POST",{});
    bob.setWorkspaceId(workspace.id);bob.setWorkspaceSlug(workspace.slug);
    await alice.markUserOnboarded();await bob.markUserOnboarded();
    for(const [who,password] of [["alice",process.env.MULTICA_E2E_LDAP_PASSWORD],["bob",process.env.MULTICA_E2E_BOB_PASSWORD]]) {
      await writeFile(`${dir}/worker-${who}.private.json`,JSON.stringify({workspaceId:workspace.id,password}),{mode:0o600});
    }
    execFileSync("docker",[...compose,"up","-d","--no-deps","worker-alice","worker-bob"],{stdio:"pipe"});
    const ready=async(who:string)=>{
      let result:{runtimeId:string;workspaceId:string}|undefined;
      await expect.poll(async()=>{
        try {result=JSON.parse(await readFile(`${dir}/worker-${who}.ready.json`,"utf8"));return result?.workspaceId===workspace.id;} catch{return false;}
      },{timeout:45_000,intervals:[500]}).toBe(true);
      return result!;
    };
    const ra=await ready("alice"),rb=await ready("bob");
    const makeAgent=(api:TestApiClient,name:string,runtimeId:string)=>json(api,"/api/agents","POST",{name,runtime_id:runtimeId,description:"Controlled protocol verification",instructions:"Use only the controlled test protocol.",permission_mode:"public_to",invocation_targets:[{target_type:"workspace",target_id:workspace.id}],max_concurrent_tasks:2});
    const agent=await makeAgent(alice,"Controlled engineer",ra.runtimeId);
    const leader=await makeAgent(bob,"Controlled squad leader",rb.runtimeId);
    const squad=await json(bob,"/api/squads","POST",{name:"Controlled review squad",leader_id:leader.id});
    const project=await alice.createProject("Mixed workflow project");
    const parent=await alice.createIssue("Deliver mixed parallel workflow",{project_id:project.id,status:"in_progress",assignee_type:"member",assignee_id:a.user.id});
    await json(alice,"/api/seeyon/workflows/config","PATCH",{enabled:true});
    const nodes=[
      {id:"requirement",title:"Confirm scope",assignee:{type:"member",id:a.user.id,name:"Workflow Alice"}},
      {id:"engineer",title:"Implement delivery",assignee:{type:"agent",id:agent.id,name:agent.name}},
      {id:"squad",title:"Squad review",assignee:{type:"squad",id:squad.id,name:squad.name}},
      {id:"acceptance",title:"Accept integration",assignee:{type:"member",id:b.user.id,name:"Workflow Bob"}},
    ].map((node,index)=>({...node,description:`Verify ${node.title}`,requires_confirmation:true,position:{x:index===0?0:index===3?600:300,y:index===2?260:index===3?130:0}}));
    const graph={description:"Deliver a controlled mixed-assignee workflow through the daemon protocol, preserve history and verify restart recovery.",nodes,edges:[["requirement","engineer"],["requirement","squad"],["engineer","acceptance"],["squad","acceptance"]].map(([source,target],index)=>({id:`e${index}`,source,target,kind:"dependency"}))};
    const ref=await json(alice,"/api/seeyon/workflows/references","POST",{name:"Mixed parallel delivery",project_id:project.id,issue_id:parent.id,graph});
    await json(alice,`/api/seeyon/workflows/references/${ref.id}/apply`,"POST",{version:ref.version});
    const path=`/api/seeyon/workflows/references/${ref.id}/execution`;
    const read=()=>json(alice,path);
    await json(alice,`${path}/confirm`,"POST",{plan_hash:(await read()).plan_hash});
    const waitState=async(id:string,state:string)=>{
      await expect.poll(async()=>(await read()).nodes.find((node:{node_id:string})=>node.node_id===id)?.state,{timeout:60_000,intervals:[500,1000]}).toBe(state);
      return read();
    };
    const accept=async(id:string)=>{
      const state=await waitState(id,"review");
      const node=state.nodes.find((item:{node_id:string})=>item.node_id===id);
      const fact=state.issue_facts.find((item:{id:string})=>item.id===node.issue_id);
      return json(alice,`${path}/accept`,"POST",{version:state.version,node_id:id,round:node.round,issue_revision:fact.revision});
    };
    let state=await waitState("requirement","running");
    for (const nodeId of ["engineer", "squad"]) {
      const waiting = state.nodes.find((node:{node_id:string}) => node.node_id === nodeId);
      expect(waiting.state).toBe("waiting");
      expect(waiting.run_id).toBeFalsy();
    }
    await alice.updateIssue(state.nodes.find((node:{node_id:string})=>node.node_id==="requirement").issue_id,{status:"in_review"});
    await accept("requirement");
    await waitState("engineer","review");state=await waitState("squad","review");
    const engineerIssue=state.nodes.find((node:{node_id:string})=>node.node_id==="engineer").issue_id;
    expect(state.issue_facts.find((fact:{id:string})=>fact.id===engineerIssue).assignee_id).toBe(agent.id);
    const squadIssue=state.nodes.find((node:{node_id:string})=>node.node_id==="squad").issue_id;
    expect(state.issue_facts.find((fact:{id:string})=>fact.id===squadIssue).assignee_type).toBe("squad");
    await page.addInitScript((token)=>{localStorage.setItem("multica_token",token);localStorage.setItem("multica:chat:isOpen","false");},alice.getToken()!);
    await page.setViewportSize({width:1600,height:1000});
    await page.goto(`/${workspace.slug}/issues/${parent.identifier}`,{waitUntil:"domcontentloaded"});
    await page.getByRole("button",{name:/Workflow: Mixed parallel delivery/}).click();
    await page.screenshot({animations:"disabled",path:testInfo.outputPath("04-mixed-workers-delivered.png"),fullPage:true});
    const beforeRestart=state.nodes.map((node:{node_id:string;issue_id:string;round:number})=>({nodeId:node.node_id,issueId:node.issue_id,round:node.round}));
    execFileSync("docker",[...compose,"restart","backend"],{stdio:"pipe"});
    await expect.poll(async()=>{try{return (await fetch(`${process.env.NEXT_PUBLIC_API_URL}/health`)).status;}catch{return 0;}},{timeout:45_000,intervals:[500,1000]}).toBe(200);
    state=await read();
    expect(state.nodes.map((node:{node_id:string;issue_id:string;round:number})=>({nodeId:node.node_id,issueId:node.issue_id,round:node.round}))).toEqual(beforeRestart);
    await accept("engineer");
    expect((await read()).nodes.find((node:{node_id:string})=>node.node_id==="acceptance").state).toBe("waiting");
    await accept("squad");
    await waitState("acceptance","running");
    const receipts=JSON.parse(await readFile(`${dir}/worker-alice.receipts.private.json`,"utf8"));
    const old=receipts.find((item:{issueId:string})=>item.issueId===engineerIssue);
    expect(old).toBeTruthy();
    state=await read();
    await json(alice,`${path}/rework`,"POST",{version:state.version,node_id:"engineer",reason:"Verify a second delivery round"});
    state=await waitState("engineer","review");
    expect(state.nodes.find((node:{node_id:string})=>node.node_id==="engineer").round).toBe(2);
    const late=await fetch(`${process.env.NEXT_PUBLIC_API_URL}/api/issues/${engineerIssue}`,{method:"PUT",headers:{"Content-Type":"application/json",Authorization:`Bearer ${old.authToken}`,"X-Workspace-ID":workspace.id},body:JSON.stringify({status:"done"})});
    expect(late.status).toBeGreaterThanOrEqual(400);
    expect((await read()).nodes.find((node:{node_id:string})=>node.node_id==="engineer").state).toBe("review");
    await accept("engineer");
    state=await waitState("acceptance","running");
    await bob.updateIssue(state.nodes.find((node:{node_id:string})=>node.node_id==="acceptance").issue_id,{status:"in_review"});
    await accept("acceptance");
    await expect.poll(async()=>(await read()).state,{timeout:30_000}).toBe("completed");
    expect((await read()).issue_facts.every((fact:{status:string;category?:string})=>fact.status==="done"||fact.category==="done")).toBe(true);
    await expect(page.getByText("Workflow complete",{exact:true})).toBeVisible({timeout:15_000});
    await page.screenshot({animations:"disabled",path:testInfo.outputPath("05-mixed-rework-completed.png"),fullPage:true});
    await writeFile(testInfo.outputPath("demo.json"),JSON.stringify({username:"alice",workspace:workspace.slug,parentId:parent.id,referenceId:ref.id,url:`http://localhost:18911/${workspace.slug}/issues/${parent.id}`},null,2));
    succeeded = true;
  } finally {
    execFileSync("docker",[...compose,"stop","worker-alice","worker-bob"],{stdio:"pipe"});
    if(!succeeded || process.env.MULTICA_E2E_KEEP_DEMO !== "1") await alice.deleteWorkspace();
  }
});

test("quick-create carries a drawn workflow and its goal into a replyable Mika conversation", async ({page},testInfo) => {
  test.skip(!process.env.MULTICA_E2E_LDAP_PASSWORD,"Requires the isolated LDAP verification directory");
  test.setTimeout(120_000);
  const api=new TestApiClient();
  const login=await api.loginLDAP("alice",process.env.MULTICA_E2E_LDAP_PASSWORD!, { waitForRateLimit: true });
  const json=async(path:string,method="GET",body?:unknown)=>{
    const response=await api.request(path,{method,...(body===undefined?{}:{body:JSON.stringify(body)})});
    expect(response.ok,`${method} ${path}: ${response.status} ${response.ok?"":await response.text()}`).toBeTruthy();return response.json();
  };
  const workspace=await json("/api/workspaces","POST",{name:"Workflow quick-create verification",slug:`workflow-quick-${Date.now().toString(36)}`});
  api.setWorkspaceId(workspace.id);api.setWorkspaceSlug(workspace.slug);
  try {
    await api.markUserOnboarded();
    const runtime=await json("/api/daemon/register","POST",{workspace_id:workspace.id,daemon_id:`workflow-quick-${workspace.id}`,device_name:"Unclaimed conversation verification",cli_version:"0.7.0",runtimes:[{name:"Conversation fixture",type:"claude",version:"fixture",status:"online"}]});
    const mika=await json("/api/agents/mika","POST",{runtime_id:runtime.runtimes[0].id,language:"en"});
    const project=await api.createProject("Quick-create project");
    await json("/api/seeyon/workflows/config","PATCH",{enabled:true});
    await page.addInitScript((token)=>{localStorage.setItem("multica_token",token);localStorage.setItem("multica:chat:isOpen","false");localStorage.setItem("multica_create_mode",JSON.stringify({state:{lastMode:"agent"},version:0}));},api.getToken()!);
    await page.setViewportSize({width:1600,height:1000});
    await page.goto(`/${workspace.slug}/issues`,{waitUntil:"domcontentloaded"});
    await appRail(page).getByRole("button", { name: "New issue", exact: true }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Workflow", exact: true }).click();
    const canvas=page.getByRole("dialog").filter({has:page.getByRole("heading",{name:"Reference workflow"})});
    await canvas.getByRole("button",{name:"Start from scratch",exact:true}).click();
    await canvas.getByRole("textbox",{name:"Workflow name"}).fill("Quick entry plan");
    await canvas.getByRole("button",{name:"No project",exact:true}).click();
    await page.locator("[data-picker-item]").filter({hasText:project.title}).click();
    await canvas.getByRole("button",{name:"Add node",exact:true}).click();
    await canvas.getByRole("textbox",{name:/^Title/}).fill("Confirm the delivery requirements");
    await canvas.getByRole("textbox",{name:/^Description/}).fill("Review the target branch and acceptance criteria with the requester.");
    await canvas.getByRole("button",{name:"Assignee",exact:true}).click();
    await page.locator("[data-picker-item]").filter({hasText:login.user.name || login.user.email}).click();
    await canvas.getByRole("button",{name:"Save and attach",exact:true}).click();
    await expect(canvas).toBeHidden();
    const goal="Prepare the release checklist for branch release/2.0; discuss this workflow with me before arranging tasks.";
    await page.getByRole("dialog").locator('[contenteditable="true"]').first().fill(goal);
    await page.getByRole("button",{name:"Discuss workflow with Mika",exact:true}).click();
    await page.waitForURL(/\/chat\?session=/,{timeout:30_000});
    const sessionId=new URL(page.url()).searchParams.get("session");
    expect(sessionId).toBeTruthy();
    const session=await json(`/api/chat/sessions/${sessionId}`);
    expect(session.agent_id).toBe(mika.id);expect(session.project_id).toBe(project.id);
    const refs=await json(`/api/seeyon/workflows/references?chat_session_id=${sessionId}`);
    expect(refs).toHaveLength(1);expect(refs[0].chat_session_id).toBe(sessionId);expect(refs[0].graph.nodes[0].assignee.id).toBe(login.user.id);
    expect((await json(`/api/seeyon/workflows/references/${refs[0].id}/execution`)).state).toBe("unconfirmed");
    const messages=await json(`/api/chat/sessions/${sessionId}/messages`);
    expect(messages.some((message:{role:string;content:string})=>message.role==="user"&&message.content.includes(goal))).toBe(true);
    const pg=(await import("pg")).default;
    const db=new pg.Client(process.env.DATABASE_URL);await db.connect();
    try {expect((await db.query("SELECT count(*)::integer AS count FROM issue WHERE workspace_id=$1",[workspace.id])).rows[0].count).toBe(0);} finally {await db.end();}
    await expect(page.getByRole("button",{name:/Workflow: Quick entry plan/})).toBeVisible();
    await expect(page.getByText(goal,{exact:true})).toBeVisible({timeout:15_000});
    await page.screenshot({animations:"disabled",path:testInfo.outputPath("06-quick-create-conversation.png"),fullPage:true});
  } finally {await api.deleteWorkspace();}
});

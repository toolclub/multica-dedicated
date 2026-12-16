import { test, expect } from "@playwright/test";
import { TestApiClient } from "./fixtures";
import { readFile, writeFile, mkdir, copyFile, chmod } from "node:fs/promises";
import { execFileSync } from "node:child_process";

// Opt-in local Docker acceptance: real server/DB/daemon/CLI with a controlled
// model replacement. Never uses a personal provider account or production data.
test("existing edited plans survive upgrade; canvas, conversation and composer confirmation work", async ({page}, info) => {
  test.skip(!process.env.MULTICA_CONFIRMATION_FIXTURE, "Requires the isolated Docker fixture");
  const dir = process.env.MULTICA_CONFIRMATION_FIXTURE!;
  const runtime = `${dir}/runtime`;
  const compose = ["compose", "--env-file", ".env.docker-confirmation", "-f", "docker-compose.ldap.yml", "-f", "deploy/ldap/compose.local-test.yml", "-f", `${dir}/runtime.override.json`];
  const composeEnv = { ...process.env };
  delete composeEnv.DATABASE_URL;
  delete composeEnv.NEXT_PUBLIC_API_URL;
  for (const line of (await readFile(".env.docker-confirmation", "utf8")).split("\n")) {
    const match = line.match(/^([A-Z_]+)=(.*)$/);
    if (match) composeEnv[match[1]!] = match[2]!;
  }
  const api = new TestApiClient();
  const login = await api.loginLDAP("admin", "admin");
  const json = async (path:string, method="GET", body?:unknown) => {
    const res = await api.request(path,{method,...(body === undefined ? {} : {body:JSON.stringify(body)})});
    expect(res.ok, `${method} ${path}: ${res.status} ${res.ok ? "" : await res.text()}`).toBeTruthy();
    return res.json();
  };
  const workspace = await json("/api/workspaces","POST",{name:"Confirmation acceptance",slug:`confirmation-${Date.now().toString(36)}`});
  api.setWorkspaceId(workspace.id); api.setWorkspaceSlug(workspace.slug);
  await api.markUserOnboarded();
  const project = await api.createProject("Controlled confirmation project");
  await json("/api/seeyon/workflows/config","PATCH",{enabled:true});
  for (const path of ["home/.multica","bin","workspaces","project"]) await mkdir(`${runtime}/${path}`,{recursive:true});
  await writeFile(`${runtime}/home/.multica/config.json`,JSON.stringify({server_url:"http://backend:8080",app_url:process.env.PLAYWRIGHT_BASE_URL,workspace_id:workspace.id,token:api.getToken()}),{mode:0o600});
  await copyFile("server/internal/seeyon/workflows/verification/fake-coordinator.py",`${runtime}/bin/claude`);
  await chmod(`${runtime}/bin/claude`,0o700);
  await writeFile(`${runtime}/.controlled-workflow-confirmation`,"");
  await writeFile(`${runtime}/trace.jsonl`,"");
  execFileSync("docker",[...compose,"--profile","runtime","up","-d","--no-deps","--no-build","--force-recreate","runtime"],{stdio:"pipe",env:composeEnv});
  let rt:any;
  await expect.poll(async()=>{
    const data=await json("/api/runtimes");
    rt=(Array.isArray(data)?data:data.runtimes).find((item:any)=>item.status==="online"); return !!rt;
  },{timeout:45000}).toBe(true);
  const mika = await json("/api/agents/mika","POST",{runtime_id:rt.id,language:"en"});
  const worker = await json("/api/agents","POST",{name:"Controlled engineer",runtime_id:rt.id,description:"Local protocol fixture",instructions:"Perform the controlled test delivery.",permission_mode:"private"});
  const env = await readFile(".env.docker-confirmation","utf8");
  const daemonId=env.match(/^LOCAL_TEST_DAEMON_ID=(.*)$/m)![1];
  await json(`/api/projects/${project.id}/resources`,"POST",{resource_type:"local_directory",resource_ref:{local_path:"/fixture/project",daemon_id:daemonId,execution_mode:"in_place"},label:"Controlled fixture directory"});
  const makePlan = async (name:string,count:number,mixed=false) => {
    const chat=await json("/api/chat/sessions","POST",{agent_id:mika.id,title:name,project_id:project.id});
    const graph={description:"Confirm this delivery before creating tasks.",nodes:Array.from({length:count},(_,index)=>({id:`n${index}`,title:`Step ${index+1}`,description:`Deliver and review step ${index+1}`,assignee:mixed&&index===1?{type:"agent",id:worker.id,name:worker.name}:{type:"member",id:login.user.id,name:"Local admin"},position:{x:index*300,y:0},requires_confirmation:true})),edges:Array.from({length:count-1},(_,index)=>({id:`e${index}`,source:`n${index}`,target:`n${index+1}`,kind:"dependency"}))};
    let ref=await json("/api/seeyon/workflows/references","POST",{name,chat_session_id:chat.id,project_id:project.id,graph});
    ref=await json(`/api/seeyon/workflows/references/${ref.id}/apply`,"POST",{version:ref.version});
    return {chat,ref,graph};
  };
  const legacy=await makePlan("Preserved fourteen-node plan",14);
  for(let i=1;i<11;i++) legacy.ref=await json(`/api/seeyon/workflows/references/${legacy.ref.id}/apply`,"POST",{version:legacy.ref.version});
  await writeFile(`${dir}/legacy-before.json`,JSON.stringify(legacy,null,2));
  execFileSync("docker",[...compose,"up","-d","--no-build","--pull","never","backend","frontend"],{stdio:"pipe",env:composeEnv});
  await expect.poll(async()=>{try{return (await fetch(`${process.env.NEXT_PUBLIC_API_URL}/health`)).status;}catch{return 0;}},{timeout:60000}).toBe(200);
  await expect.poll(async()=>{try{return (await fetch(`${process.env.PLAYWRIGHT_BASE_URL}/login`)).status;}catch{return 0;}},{timeout:60000}).toBe(200);
  const after=await json(`/api/seeyon/workflows/references/${legacy.ref.id}`);
  for(const field of ["graph","name","version","active_revision","project_id"]) expect(after[field]).toEqual(legacy.ref[field]);
  await page.addInitScript(token=>{localStorage.setItem("multica_token",token);localStorage.setItem("multica:chat:isOpen","false");},api.getToken()!);
  const openChat=async(chat:any)=>{await page.goto(`/${workspace.slug}/chat?session=${chat.id}`,{waitUntil:"domcontentloaded"});};
  const state=(ref:any)=>json(`/api/seeyon/workflows/references/${ref.id}/execution`);
  const linked=async(ref:any,count:number)=>{
    await expect.poll(async()=>(await state(ref)).nodes.filter((n:any)=>n.issue_id).length,{timeout:60000}).toBe(count);
    const current=await state(ref);expect(current.state).toBe("active");
    const document=await json(`/api/seeyon/workflows/references/${ref.id}`);
    for(const n of current.nodes){const issue=await json(`/api/issues/${n.issue_id}`);expect(issue.parent_issue_id).toBe(document.issue_id);expect(issue.project_id).toBe(project.id);}
    return current;
  };
  await openChat(legacy.chat);
  await page.getByRole("button",{name:"Review and confirm",exact:true}).click();
  const dialog=page.getByRole("dialog").filter({has:page.getByRole("heading",{name:"Reference workflow"})});
  await expect(dialog.getByRole("button",{name:"Confirm this plan",exact:true})).toBeVisible();
  await page.screenshot({path:info.outputPath("00-existing-plan-review.png"),fullPage:true});
  await dialog.getByRole("button",{name:"Confirm this plan",exact:true}).click();
  const legacyState=await linked(legacy.ref,14);
  await page.screenshot({path:info.outputPath("01-existing-plan-confirmed.png"),fullPage:true});
  await json(`/api/seeyon/workflows/references/${legacy.ref.id}/execution/pause`,"POST",{version:legacyState.version});
  const send=async(text:string)=>{
    const editor=page.locator('[contenteditable="true"]').last();await editor.fill(text);
    const accepted=page.waitForResponse(response=>response.request().method()==="POST"&&response.url().includes("/messages")&&response.request().postDataJSON()?.content===text);
    await page.getByRole("button",{name:"Send",exact:true}).click();
    expect((await accepted).status()).toBe(201);
  };
  const prepare=async(plan:any)=>{
    await writeFile(`${runtime}/scenario.json`,JSON.stringify({coordinator_id:mika.id,worker_id:worker.id,reference_id:plan.ref.id,prepare:true,diagram:true,semantic_approval:true}));
    await openChat(plan.chat);
    await send("Prepare the delivery plan for this workflow, then show me the diagram.");
    await expect.poll(async()=>(await json(`/api/seeyon/workflows/references/${plan.ref.id}`)).proposal_ready,{timeout:60000}).toBe(true);
    await expect(page.getByRole("button",{name:"Use this plan",exact:true})).toBeVisible();
    const latest=await json(`/api/seeyon/workflows/references/${plan.ref.id}`);expect(latest.active_revision).toBeGreaterThan(plan.ref.active_revision);
  };
  const conversation=await makePlan("Conversation confirmation",3,true);
  await prepare(conversation);
  await expect(page.getByText("Rendering...",{exact:true})).toBeHidden({timeout:20000});
  await page.screenshot({path:info.outputPath("02-proposal-ready.png"),fullPage:true});
  await writeFile(`${runtime}/scenario.json`,JSON.stringify({coordinator_id:mika.id,worker_id:worker.id,reference_id:conversation.ref.id,diagram:true,semantic_approval:false}));
  await send("好的");
  await expect.poll(async()=>(await json(`/api/seeyon/workflows/references/${conversation.ref.id}`)).proposal_ready,{timeout:60000}).toBe(true);
  expect((await state(conversation.ref)).state).toBe("unconfirmed");
  await writeFile(`${runtime}/scenario.json`,JSON.stringify({coordinator_id:mika.id,worker_id:worker.id,reference_id:conversation.ref.id,diagram:true,semantic_approval:true}));
  await send("就照你刚才展示的安排推进吧，我这边没其他修改了");
  await linked(conversation.ref,3);
  await page.screenshot({path:info.outputPath("03-conversation-confirmed.png"),fullPage:true});
  const waitNode=async(id:string,wanted:string)=>{await expect.poll(async()=>(await state(conversation.ref)).nodes.find((n:any)=>n.node_id===id)?.state,{timeout:60000}).toBe(wanted);return state(conversation.ref);};
  for(const id of ["n0","n1","n2"]){
    if(id!=="n1"){const current=await waitNode(id,"running");await api.updateIssue(current.nodes.find((n:any)=>n.node_id===id).issue_id,{status:"in_review"});}
    const review=await waitNode(id,"review");const node=review.nodes.find((n:any)=>n.node_id===id);const fact=review.issue_facts.find((f:any)=>f.id===node.issue_id);
    await json(`/api/seeyon/workflows/references/${conversation.ref.id}/execution/accept`,"POST",{version:review.version,node_id:id,round:node.round,issue_revision:fact.revision});
  }
  await expect.poll(async()=>(await state(conversation.ref)).state,{timeout:30000}).toBe("completed");
  const composer=await makePlan("Composer button confirmation",3);
  await prepare(composer);
  await page.getByRole("button",{name:"Use this plan",exact:true}).click();
  const completed=await linked(composer.ref,3);
  await page.screenshot({path:info.outputPath("04-composer-confirmed.png"),fullPage:true});
  await json(`/api/seeyon/workflows/references/${composer.ref.id}/execution/confirm`,"POST",{plan_hash:completed.plan_hash});
  expect((await state(composer.ref)).nodes.map((n:any)=>n.issue_id)).toEqual(completed.nodes.map((n:any)=>n.issue_id));
  const trace=await readFile(`${runtime}/trace.jsonl`,"utf8");expect(trace).toContain('"machine_confirmation_refused"');expect(trace).toContain('"worker_delivered"');expect(trace).toContain('"human_message_confirmed"');expect(trace).not.toContain('"fixture_error"');
  await writeFile(info.outputPath("verification.json"),JSON.stringify({workspace:workspace.slug,legacyReference:legacy.ref.id,conversationReference:conversation.ref.id,composerReference:composer.ref.id,legacyNodes:14,mixedWorkflowState:"completed",model:"controlled fixture; no external model"},null,2));
});

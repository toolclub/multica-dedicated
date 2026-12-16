import { test, expect, type Page } from "@playwright/test";
import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import { deflateRawSync } from "node:zlib";
import pg from "pg";
import { TestApiClient } from "../../../../../e2e/fixtures";

// Real HTTP and UI against an explicitly selected disposable test database.
// Historical task records below are database fixtures, not real model runs.
test.beforeAll(() => {
  if (process.env.PLAZA_E2E_ALLOW_DATABASE_FIXTURES !== "1" || !process.env.DATABASE_URL)
    throw new Error("Explicit Plaza fixture opt-in and DATABASE_URL are required");
});

const base = process.env.NEXT_PUBLIC_API_URL || "http://localhost:8080";
type Identity = { api: TestApiClient; id: string; token: string };
async function identity(name: string): Promise<Identity> {
  const api = new TestApiClient();
  const result = await api.login(`plaza-v2-${randomUUID()}@example.test`, name);
  await api.markUserOnboarded();
  return { api, id: result.user.id, token: api.getToken()! };
}
function request(actor: Identity, workspace: string, path: string, init?: RequestInit) {
  return fetch(`${base}/api/seeyon/agents${path}`, {
    ...init,
    headers: { Authorization: `Bearer ${actor.token}`, "X-Workspace-ID": workspace,
      "Content-Type": "application/json", ...init?.headers },
  });
}
async function browserLogin(page: Page, actor: Identity) {
  await page.addInitScript(token => {
    localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, actor.token);
}
async function database() {
  const client = new pg.Client(process.env.DATABASE_URL);
  await client.connect();
  return client;
}
async function removeFixtures(db: pg.Client, actors: Identity[], workspaces: string[]) {
  // IDs originate only from this test; never match email prefixes or existing data.
  for (const workspace of workspaces) {
    const owner = actors[0];
    const response = await fetch(`${base}/api/workspaces/${workspace}`, {
      method: "DELETE", headers: { Authorization: `Bearer ${owner.token}`, "X-Workspace-ID": workspace },
    });
    expect(response.ok, `fixture workspace cleanup HTTP ${response.status}`).toBeTruthy();
  }
  for (const actor of actors) {
    await actor.api.cleanup();
    await db.query('DELETE FROM verification_code WHERE email=(SELECT email FROM "user" WHERE id=$1)', [actor.id]);
    await db.query('DELETE FROM "user" WHERE id=$1 AND NOT EXISTS(SELECT 1 FROM member WHERE user_id=$1)', [actor.id]);
  }
  await db.end();
}

// Minimal deterministic ZIP writer keeps this fixture free of extra packages
// or shell commands. The archive is parsed but never executed by the test.
function archive(version: string): Buffer {
  const source = JSON.parse(readFileSync(new URL("../assets/workspace-compose.bootstrap.json", import.meta.url), "utf8"));
  const local: Buffer[] = [], central: Buffer[] = [];
  let offset = 0;
  for (const file of source.files as { path: string; content: string }[]) {
    const name = Buffer.from(`workspace-compose/${file.path}`);
    const content = Buffer.from(file.path === "assets/package-version.json"
      ? JSON.stringify({ schemaVersion: 1, name: "workspace-compose", version }) : file.content);
    let crc = 0xffffffff;
    for (const byte of content) {
      crc ^= byte;
      for (let bit = 0; bit < 8; bit++) crc = (crc >>> 1) ^ ((crc & 1) ? 0xedb88320 : 0);
    }
    crc = (crc ^ 0xffffffff) >>> 0;
    const compressed = deflateRawSync(content);
    const head = Buffer.alloc(30);
    head.writeUInt32LE(0x04034b50, 0); head.writeUInt16LE(20, 4); head.writeUInt16LE(8, 8);
    head.writeUInt32LE(crc, 14); head.writeUInt32LE(compressed.length, 18);
    head.writeUInt32LE(content.length, 22); head.writeUInt16LE(name.length, 26);
    local.push(head, name, compressed);
    const dir = Buffer.alloc(46);
    dir.writeUInt32LE(0x02014b50, 0); dir.writeUInt16LE(20, 4); dir.writeUInt16LE(20, 6);
    dir.writeUInt16LE(8, 10); dir.writeUInt32LE(crc, 16);
    dir.writeUInt32LE(compressed.length, 20); dir.writeUInt32LE(content.length, 24);
    dir.writeUInt16LE(name.length, 28); dir.writeUInt32LE(offset, 42);
    central.push(dir, name); offset += head.length + name.length + compressed.length;
  }
  const end = Buffer.alloc(22), dir = Buffer.concat(central);
  end.writeUInt32LE(0x06054b50, 0); end.writeUInt16LE(source.files.length, 8);
  end.writeUInt16LE(source.files.length, 10); end.writeUInt32LE(dir.length, 12); end.writeUInt32LE(offset, 16);
  return Buffer.concat([...local, dir, end]);
}

test("real workspace registry: owner/admin manage, member reads, foreign workspace stays isolated", async ({ page }) => {
  const db = await database(), actors: Identity[] = [], spaces: string[] = [];
  try {
    const owner = await identity("Plaza fixture owner"); actors.push(owner);
    const workspace = await owner.api.ensureWorkspace("Plaza registry fixture", `plaza-v2-${randomUUID()}`); spaces.push(workspace.id);
    const admin = await identity("Plaza fixture admin"); actors.push(admin);
    const member = await identity("Plaza fixture member"); actors.push(member);
    await owner.api.addMemberByEmail(admin.api.getEmail(), "admin");
    await owner.api.addMemberByEmail(member.api.getEmail(), "member");
    // A second workspace with the same owner verifies that even owners cannot cross scopes.
    const foreign = randomUUID(); spaces.push(foreign);
    await db.query('INSERT INTO workspace(id,name,slug) VALUES($1,$2,$3)', [foreign,"Plaza foreign fixture",`plaza-v2-${randomUUID()}`]);
    await db.query('INSERT INTO member(workspace_id,user_id,role) VALUES($1,$2,\'owner\')', [foreign,owner.id]);

    const initialRes = await request(owner, workspace.id, "/bootstrap-versions"); expect(initialRes.status).toBe(200);
    const initial = await initialRes.json(); expect(initial.can_manage).toBe(true);
    expect((await (await request(admin,workspace.id,"/bootstrap-versions")).json()).can_manage).toBe(true);
    expect((await (await request(member,workspace.id,"/bootstrap-versions")).json()).can_manage).toBe(false);
    const zip = archive("2099.01.01.1");
    const upload = { method: "POST", headers: {"Content-Type":"application/octet-stream"}, body: new Uint8Array(zip) };
    expect((await request(member,workspace.id,"/bootstrap-versions",upload)).status).toBe(403);
    expect((await request(member,workspace.id,"/bootstrap-versions/events")).status).toBe(403);

    await browserLogin(page, owner);
    await page.goto(`/${workspace.slug}/agents/plaza`);
    await page.getByText("Plaza assembly skill", { exact:true }).click();
    await page.getByLabel("Reviewed workspace-compose.skill", { exact:true }).setInputFiles({name:"workspace-compose.skill", mimeType:"application/octet-stream", buffer:zip});
    await page.getByRole("button",{name:"Upload version",exact:true}).click();
    await expect(page.getByRole("status")).toContainText("Version 2099.01.01.1 is saved");
    const published = await (await request(owner,workspace.id,"/bootstrap-versions")).json();
    const version = published.versions.find((v:{version:string})=>v.version==="2099.01.01.1"); expect(version).toBeTruthy();
    expect(published.default_version_id).toBe(initial.default_version_id);
    expect((await request(member,workspace.id,`/bootstrap-versions/${version.id}/activate`,{method:"POST"})).status).toBe(403);
    expect((await request(owner,foreign,`/bootstrap-versions/${version.id}/activate`,{method:"POST"})).status).toBe(404);
    const foreignVersions = await (await request(owner,foreign,"/bootstrap-versions")).json();
    expect(foreignVersions.versions.some((v:{id:string})=>v.id===version.id)).toBe(false);
    expect((await request(admin,workspace.id,`/bootstrap-versions/${version.id}/activate`,{method:"POST"})).status).toBe(200);
    expect((await (await request(owner,workspace.id,"/bootstrap-versions")).json()).default_version_id).toBe(version.id);
    expect((await request(owner,workspace.id,`/bootstrap-versions/${initial.default_version_id}/activate`,{method:"POST"})).status).toBe(200);
    expect((await (await request(owner,workspace.id,"/bootstrap-versions")).json()).default_version_id).toBe(initial.default_version_id);
    const events = await (await request(admin,workspace.id,"/bootstrap-versions/events")).json();
    expect(events.items.some((event:{actor_id:string})=>event.actor_id===admin.id)).toBe(true);
    await page.reload(); await page.getByText("Plaza assembly skill",{exact:true}).click();
    await expect(page.getByText("2099.01.01.1",{exact:true})).toBeVisible();
    await page.screenshot({path:test.info().outputPath("registry-owner.png"),fullPage:true});
    await browserLogin(page, member); await page.reload();
    await page.getByText("Plaza assembly skill",{exact:true}).click();
    await expect(page.getByText("2099.01.01.1",{exact:true})).toBeVisible();
    await expect(page.getByRole("button",{name:"Upload version",exact:true})).toHaveCount(0);
    await expect(page.getByRole("button",{name:"Use as default / rollback",exact:true})).toHaveCount(0);
    await page.screenshot({path:test.info().outputPath("registry-member.png"),fullPage:true});
  } finally { await removeFixtures(db,actors,spaces); }
});

test("real persisted failed history survives refresh and attempt changes without dispatching a model",async ({page})=>{
  const db=await database(), actors:Identity[]=[], spaces:string[]=[];
  try {
    const owner=await identity("Plaza history owner"); actors.push(owner);
    const workspace=await owner.api.ensureWorkspace("Plaza history fixture",`plaza-v2-${randomUUID()}`); spaces.push(workspace.id);
    const admin=await identity("Plaza history admin"); actors.push(admin); await owner.api.addMemberByEmail(admin.api.getEmail(),"admin");
    const agent=randomUUID(),runtime=randomUUID(),operation=randomUUID(),sessions=[randomUUID(),randomUUID()],tasks=[randomUUID(),randomUUID()];
    await db.query("INSERT INTO agent_runtime(id,workspace_id,owner_id,name,runtime_mode,provider,status) VALUES($1,$2,$3,'Offline fixture runtime','local','codex','offline')",[runtime,workspace.id,owner.id]);
    await db.query("INSERT INTO agent(id,workspace_id,owner_id,name,runtime_mode,visibility,status,runtime_id) VALUES($1,$2,$3,'Historical fixture assistant','local','private','offline',$4)",[agent,workspace.id,owner.id,runtime]);
    for (let i=0;i<2;i++) {
      await db.query("INSERT INTO chat_session(id,workspace_id,agent_id,creator_id,title) VALUES($1,$2,$3,$4,$5)",[sessions[i],workspace.id,agent,owner.id,`Fixture attempt ${i+1}`]);
      await db.query("INSERT INTO agent_task_queue(id,agent_id,chat_session_id,status,originator_user_id,initiator_user_id,accountable_user_id,error,runtime_id) VALUES($1,$2,$3,'failed',$4,$4,$4,'Fixture prepare failure',$5)",[tasks[i],agent,sessions[i],owner.id,runtime]);
      await db.query("INSERT INTO chat_message(chat_session_id,role,content,task_id) VALUES($1,'user',$2,$3)",[sessions[i],`Fixture request attempt ${i+1}`,tasks[i]]);
      await db.query("INSERT INTO task_message(task_id,seq,type,tool,input,output) VALUES($1,1,'tool_use','Bash',$2,$3)",[tasks[i],JSON.stringify({command:`echo fixture-attempt-${i+1}`}),`fixture-output-${i+1}`]);
    }
    const op={id:operation,owner_id:owner.id,workspace_id:workspace.id,kind:"export",state:"failed",attempt:2,session_id:sessions[1],task_id:tasks[1],error_code:"agent_description_too_long",stage:"prepare",
      selection:{workspace_id:workspace.id,runtime_id:runtime,local_root:"/fixture/workspace",name:"Failed fixture export",product_line:"comi",request_key:randomUUID()},context:{executor_id:agent,provider:"codex",daemon_id:randomUUID()}};
    await db.query("INSERT INTO seeyon_agent_operation(id,owner_id,workspace_id,request_key,kind,state,data) VALUES($1,$2,$3,$4,'export','failed',$5)",[operation,owner.id,workspace.id,op.selection.request_key,JSON.stringify(op)]);
    for (let i=0;i<2;i++) await db.query("INSERT INTO seeyon_agent_conversation(operation_id,attempt,owner_id,workspace_id,session_id,executor_id,runtime_id,task_id,state) VALUES($1,$2,$3,$4,$5,$6,$7,$8,'failed')",[operation,i+1,owner.id,workspace.id,sessions[i],agent,runtime,tasks[i]]);
    const history=await request(owner,workspace.id,`/operations/${operation}/conversations`); expect(history.status).toBe(200);
    const items=(await history.json()).items; expect(items).toHaveLength(2); expect(items[0].can_send).toBe(false); expect(items[1].current).toBe(true);
    expect((await request(admin,workspace.id,`/operations/${operation}/conversations`)).status).toBe(404);
    const before=await db.query("SELECT count(*)::int AS count FROM agent_task_queue WHERE agent_id=$1",[agent]);
    await browserLogin(page,owner); await page.goto(`/${workspace.slug}/agents/plaza?operation=${operation}`);
    const workbench=page.getByRole("region",{name:"Execution workbench",exact:true}); await expect(workbench).toBeVisible();
    await expect(workbench.getByText("Fixture request attempt 2",{exact:true})).toBeVisible();
    await expect(workbench.getByText("Retained execution steps",{exact:true})).toBeVisible();
    await workbench.getByRole("button",{name:/Attempt 1 History/}).click();
    await expect(workbench.getByText("Fixture request attempt 1",{exact:true})).toBeVisible();
    await expect(workbench.getByRole("textbox",{name:"Message for this operation"})).toHaveAttribute("readonly","");
    await page.reload(); await expect(workbench.getByText("Fixture request attempt 1",{exact:true})).toBeVisible();
    await expect(page).toHaveURL(new RegExp(`/agents/plaza\\?`));
    await page.screenshot({path:test.info().outputPath("failed-history.png"),fullPage:true});
    const after=await db.query("SELECT count(*)::int AS count FROM agent_task_queue WHERE agent_id=$1",[agent]);
    expect(after.rows[0].count).toBe(before.rows[0].count);
  } finally { await removeFixtures(db,actors,spaces); }
});

import { test, expect } from "@playwright/test";
import { TestApiClient } from "./fixtures";
import { readFile, writeFile, mkdir, copyFile, chmod } from "node:fs/promises";
import { execFileSync } from "node:child_process";
import pg from "pg";

// Opt-in: real isolated LDAP backend, daemon and task CLI; no external model.
test("accepted nodes allow supplemental work and later team runs receive its context", async ({ page }, info) => {
  test.skip(!process.env.MULTICA_CONFIRMATION_FIXTURE, "Requires the isolated Docker fixture");
  const dir = process.env.MULTICA_CONFIRMATION_FIXTURE!;
  const runtime = `${dir}/runtime`;
  const compose = ["compose", "--env-file", ".env.docker-confirmation", "-f", "docker-compose.ldap.yml", "-f", "deploy/ldap/compose.local-test.yml", "-f", `${dir}/runtime.override.json`];
  const composeEnv = { ...process.env };
  delete composeEnv.DATABASE_URL;
  for (const line of (await readFile(".env.docker-confirmation", "utf8")).split("\n")) {
    const match = line.match(/^([A-Z_]+)=(.*)$/);
    if (match) composeEnv[match[1]!] = match[2]!;
  }
  const api = new TestApiClient();
  const db = new pg.Pool({ connectionString: process.env.DATABASE_URL, max: 1 });
  try {
    const login = await api.loginLDAP("admin", "admin");
    const json = async (path: string, method = "GET", body?: unknown) => {
      const res = await api.request(path, { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
      expect(res.ok, `${method} ${path}: ${res.status} ${res.ok ? "" : await res.text()}`).toBeTruthy();
      return res.json();
    };
    const workspace = await json("/api/workspaces", "POST", { name: "Accepted supplemental work", slug: `supplement-${Date.now().toString(36)}` });
    api.setWorkspaceId(workspace.id);
    api.setWorkspaceSlug(workspace.slug);
    await api.markUserOnboarded();
    const project = await api.createProject("Supplemental work project");
    await json("/api/seeyon/workflows/config", "PATCH", { enabled: true });
    for (const path of ["home/.multica", "bin", "workspaces", "project"]) await mkdir(`${runtime}/${path}`, { recursive: true });
    await writeFile(`${runtime}/home/.multica/config.json`, JSON.stringify({ server_url: "http://backend:8080", app_url: process.env.PLAYWRIGHT_BASE_URL, workspace_id: workspace.id, token: api.getToken() }), { mode: 0o600 });
    await copyFile("server/internal/seeyon/workflows/verification/fake-coordinator.py", `${runtime}/bin/claude`);
    await chmod(`${runtime}/bin/claude`, 0o700);
    await writeFile(`${runtime}/.controlled-workflow-confirmation`, "");
    await writeFile(`${runtime}/trace.jsonl`, "");
    execFileSync("docker", [...compose, "--profile", "runtime", "up", "-d", "--no-deps", "--no-build", "--force-recreate", "runtime"], { stdio: "pipe", env: composeEnv });
    let rt: any;
    await expect.poll(async () => {
      const runtimes = await json("/api/runtimes");
      rt = (Array.isArray(runtimes) ? runtimes : runtimes.runtimes).find((r: any) => r.status === "online");
      return !!rt;
    }, { timeout: 60000 }).toBe(true);
    const worker = await json("/api/agents", "POST", { name: "Supplement worker", runtime_id: rt.id, permission_mode: "private", instructions: "Deliver the assigned work and answer follow-up comments." });
    const parent = await api.createIssue("Supplemental team delivery", { project_id: project.id, assignee_type: "member", assignee_id: login.user.id });
    const graph = {
      description: "Preserve acceptance while allowing additive work.",
      nodes: [
        { id: "design", title: "Frontend design", description: "Write the design", assignee: { type: "agent", id: worker.id }, requires_confirmation: true },
        { id: "develop", title: "Development", description: "Implement with latest team decisions", assignee: { type: "member", id: login.user.id } },
      ],
      edges: [{ id: "design-develop", source: "design", target: "develop", kind: "dependency" }],
    };
    let ref = await json("/api/seeyon/workflows/references", "POST", { name: "Accepted work and supplements", project_id: project.id, issue_id: parent.id, graph });
    ref = await json(`/api/seeyon/workflows/references/${ref.id}/apply`, "POST", { version: ref.version });
    const endpoint = `/api/seeyon/workflows/references/${ref.id}/execution`;
    const state = () => json(endpoint);
    const initial = await state();
    await writeFile(`${runtime}/scenario.json`, JSON.stringify({ worker_id: worker.id, supplemental: true }));
    await json(`${endpoint}/confirm`, "POST", { plan_hash: initial.plan_hash });
    await expect.poll(async () => (await state()).nodes.find((n: any) => n.node_id === "design")?.state, { timeout: 60000 }).toBe("review");
    let current = await state();
    const design = current.nodes.find((n: any) => n.node_id === "design");
    const issue = await json(`/api/issues/${design.issue_id}`);
    await json(`${endpoint}/accept`, "POST", { version: current.version, node_id: "design", round: design.round, issue_revision: issue.revision });
    await expect.poll(async () => (await state()).nodes.find((n: any) => n.node_id === "design")?.state).toBe("accepted");
    await expect.poll(async () => (await state()).nodes.find((n: any) => n.node_id === "develop")?.state, { timeout: 60000 }).toBe("running");
    const baseline = await state();
    const triggerIds: string[] = [];
    for (const content of ["Summarize the accepted design and add mobile validation evidence.", `[@Supplement worker](mention://agent/${worker.id}) Add the remaining implementation detail.`]) {
      const c = await json(`/api/issues/${design.issue_id}/comments`, "POST", { content });
      triggerIds.push(c.id);
      await expect.poll(async () => {
        const result = await db.query<{ status: string }>("SELECT status FROM agent_task_queue WHERE trigger_comment_id=$1 AND issue_id=$2", [c.id, design.issue_id]);
        return result.rows[0]?.status;
      }, { timeout: 60000 }).toBe("completed");
      current = await state();
      expect(current.nodes.map((n: any) => [n.node_id, n.state, n.round, n.dispatch_epoch, n.run_id])).toEqual(baseline.nodes.map((n: any) => [n.node_id, n.state, n.round, n.dispatch_epoch, n.run_id]));
      expect((await json(`/api/issues/${design.issue_id}`)).status).toBe("done");
    }
    const bindings = await db.query<{ supplemental: boolean; facts_text: string }>("SELECT r.supplemental,s.facts_text FROM agent_task_queue t JOIN seeyon_workflow_run r ON r.task_id=t.id JOIN seeyon_workflow_task_snapshot s ON s.task_id=t.id WHERE t.trigger_comment_id=ANY($1::uuid[]) ORDER BY t.created_at", [triggerIds]);
    expect(bindings.rows).toHaveLength(2);
    expect(bindings.rows.every(r => r.supplemental && r.facts_text.includes("<workflow_supplemental_work>"))).toBe(true);
    expect(bindings.rows[1]!.facts_text).toContain("Added mobile validation evidence");
    const teammate = await json("/api/agents", "POST", { name: "Later teammate", runtime_id: rt.id, permission_mode: "private", instructions: "Read current team context." });
    const handoff = await json(`/api/issues/${parent.id}/comments`, "POST", { content: `[@Later teammate](mention://agent/${teammate.id}) Read the team's supplemental decisions before further work.` });
    await expect.poll(async () => {
      const result = await db.query<{ status: string }>("SELECT status FROM agent_task_queue WHERE trigger_comment_id=$1 AND issue_id=$2", [handoff.id, parent.id]);
      return result.rows[0]?.status;
    }, { timeout: 60000 }).toBe("completed");
    const teamContext = await db.query<{ facts_text: string }>("SELECT s.facts_text FROM seeyon_workflow_task_snapshot s JOIN agent_task_queue t ON t.id=s.task_id WHERE t.trigger_comment_id=$1", [handoff.id]);
    expect(teamContext.rows[0]!.facts_text).toContain("Added mobile validation evidence");
    expect(teamContext.rows[0]!.facts_text).toContain("latest_comment_id");
    await page.addInitScript(token => { localStorage.setItem("multica_token", token); localStorage.setItem("multica:chat:isOpen", "false"); }, api.getToken()!);
    const finalIssue = await json(`/api/issues/${design.issue_id}`);
    await page.goto(`/${workspace.slug}/issues/${finalIssue.id}`, { waitUntil: "domcontentloaded" });
    const delivered = page.getByText("Supplemental implementation delivered; preserve the accepted baseline. Added mobile validation evidence.").first();
    await expect(delivered).toBeVisible({ timeout: 20000 });
    await expect(async () => {
      await delivered.scrollIntoViewIfNeeded();
      await expect(delivered).toBeInViewport();
    }).toPass({ timeout: 10000 });
    await page.screenshot({ path: info.outputPath("accepted-node-supplements.png"), fullPage: true });
    const trace = await readFile(`${runtime}/trace.jsonl`, "utf8");
    expect(trace.match(/"supplement_delivered"/g)).toHaveLength(2);
    expect(trace).not.toContain('"fixture_error"');
    await writeFile(info.outputPath("verification.json"), JSON.stringify({ workspace: workspace.slug, reference: ref.id, parent: parent.id, issue: design.issue_id, triggerIds, acceptedRoundPreserved: true, downstreamPreserved: true, supplementalRuns: 2, newRunHasTeamContext: true, model: "controlled fixture; no external model" }, null, 2));
  } finally {
    await db.end();
  }
});

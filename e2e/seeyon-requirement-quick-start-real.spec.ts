// Opt-in companion to the default quick-start form regression.
import { createHash } from "node:crypto";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect } from "@playwright/test";
import { TestApiClient } from "./fixtures";

type Fixture = {
  origin: string;
  api_sha: string;
  web_sha: string;
  runtime_dir: string;
  container_project_dir?: string;
  daemon_id: string;
  workspace: string;
  slug: string;
  mika: string;
  worker: string;
  worker_name: string;
};
type RunNode = {
  node_id: string;
  state: string;
  round: number;
  reason?: string;
  issue_id?: string;
  run_id?: string;
  run_status?: string;
};
type Execution = { state: string; version: number; nodes: RunNode[] };
type ChatMessage = {
  id: string;
  role: string;
  content: string;
  created_at: string;
  task_id?: string;
  workflow_reference_id?: string;
  workflow_revision?: number;
  workflow_requirement_start?: {
    project_id: string;
    project_name: string;
    version: string;
    module: string;
  };
};
const fixturePath = process.env.MULTICA_QUICK_START_FIXTURE;
const enabled =
  process.env.MULTICA_RUN_REAL_AGENT_SMOKE === "1" && !!fixturePath;
test.skip(
  !enabled,
  "Requires the opt-in local LDAP fixture and authenticated model runtime",
);
const version = "V9.41";
const moduleDir = "Dispatch";

for (const mode of ["execute", "plan"] as const) {
  test(`real Mika quick start carries scope and respects ${mode} intent`, async ({
    page,
  }, info) => {
    test.setTimeout((mode === "execute" ? 30 : 15) * 60_000);
    page.setDefaultTimeout(20_000);
    const f: Fixture = JSON.parse(await readFile(fixturePath!, "utf8"));
    expect(new URL(f.origin).hostname).toBe("localhost");
    expect(process.env.NEXT_PUBLIC_API_URL).toBe(f.origin);
    const health = await (await fetch(f.origin + "/health")).json();
    const build = await (await fetch(f.origin + "/build-info.json")).json();
    const config = await (await fetch(f.origin + "/api/config")).json();
    expect([health.commit, build.source_commit, config.auth_provider]).toEqual([
      f.api_sha,
      f.web_sha,
      "ldap",
    ]);

    const api = new TestApiClient();
    await api.loginLDAP("admin", "admin", { waitForRateLimit: true });
    api.setWorkspaceId(f.workspace);
    api.setWorkspaceSlug(f.slug);
    async function json<T>(
      path: string,
      method = "GET",
      body?: unknown,
    ): Promise<T> {
      const r = await api.request(path, {
        method,
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
      });
      expect(r.ok, `${method} ${path} returned ${r.status}`).toBeTruthy();
      return r.json();
    }
    expect(await json("/api/agents/" + f.mika)).toMatchObject({
      system_key: "mika",
    });
    const label = "quick-" + mode + "-" + Date.now().toString(36);
    const dir = join(f.runtime_dir, "project", label);
    await mkdir(dir, { recursive: true, mode: 0o700 });
    // No version, module or project ID in the input. The node must resolve them at execution.
    await writeFile(
      join(dir, "source.json"),
      JSON.stringify([
        { id: "D", rev: 1, cents: 23, status: "open" },
        { id: "B", rev: 2, cents: 8, status: "void" },
        { id: "A", rev: 3, cents: -11, status: "open" },
        { id: "C", rev: 5, cents: 39, status: "open" },
        { id: "A", rev: 1, cents: 21, status: "open" },
        { id: "B", rev: 1, cents: 8, status: "open" },
        { id: "C", rev: 5, cents: 39, status: "open" },
      ]),
    );
    const project = await api.createProject("Quick audit " + label, {
      resources: [
        {
          resource_type: "local_directory",
          resource_ref: {
            local_path: (f.container_project_dir ?? "/fixture/project") + "/" + label,
            daemon_id: f.daemon_id,
            execution_mode: "in_place",
          },
          label: "Delivery directory",
        },
      ],
    });
    const workflow = "/api/seeyon/workflows";
    const templateName = "Delivery " + label;
    const graph = {
      description:
        "Settle the current requirement scope, then verify its actual delivery independently. The member owns both acceptances.",
      nodes: [
        {
          id: "prepare",
          title: "Prepare signed result",
          description: `Read source.json in the project checkout. Keep the highest rev of each id, deduplicate equal rows and exclude void. In the confirmed requirement's module/version directory write delivery.json with project_id, version, module, ids (sorted), cents (integer total), using the quick-start card for all scope values. Publish the relative file path and the full SHA-256 of its actual bytes on the node Issue, then submit it for review. Do not accept any node.`,
          requires_confirmation: true,
          position: { x: 0, y: 0 },
        },
        {
          id: "audit",
          title: "Audit predecessor",
          description: `Read the actual upstream Issue's delivery comment and hash, compare its file to an independent calculation from source.json, and leave the predecessor artifact unchanged. In the confirmed module/version directory write audit.json with source_issue_id, sha256, version, module, cents, matched (boolean). Use actual values. Publish the evidence to this Issue and submit for review; leave final acceptance to the member.`,
          requires_confirmation: true,
          position: { x: 320, y: 0 },
        },
      ],
      edges: [
        {
          id: "prepare-audit",
          source: "prepare",
          target: "audit",
          kind: "dependency",
        },
      ],
    };
    const t = await json<{ id: string; version: number }>(
      workflow + "/templates",
      "POST",
      { name: templateName, graph },
    );
    await json(workflow + "/templates/" + t.id + "/publish", "POST", {
      version: t.version,
    });
    // Browser login verifies the same LDAP origin used for setup and dispatch.
    await page.goto(f.origin + "/login");
    await page.locator('input[autocomplete="username"]').fill("admin");
    await page.locator('input[type="password"]').fill("admin");
    const [login] = await Promise.all([
      page.waitForResponse(
        (r) =>
          r.url().endsWith("/auth/ldap") && r.request().method() === "POST",
      ),
      page.locator('button[type="submit"]').click(),
    ]);
    expect(login.status()).toBe(200);
    await page.goto(f.origin + "/" + f.slug + "/chat");
    await page
      .getByRole("button", { name: "Quick start", exact: true })
      .click();
    await page.getByRole("radio", {name:"Blank workflow", exact:true}).check();
    await page.getByRole("link", {name:"Continue with Mika", exact:true}).click();
    const form = page.getByRole("region", { name: "Requirement details" });
    await form.getByRole("button", { name: "No project" }).click();
    await page
      .locator("[data-picker-item]")
      .filter({ hasText: project.title })
      .click();
    await form.getByRole("textbox", { name: /Release version/ }).fill(version);
    await form.getByTestId("requirement-module-toggle").click();
    await form
      .getByRole("textbox", { name: /Module directory/ })
      .fill(moduleDir);
    await form.getByRole("button", { name: "Add workflow", exact: true }).click();
    const dialog = page.getByRole("dialog").filter({
      has: page.getByRole("heading", { name: "Reference workflow" }),
    });
    await dialog
      .getByRole("button", { name: templateName, exact: true })
      .click();
    for (const [id, name] of [
      ["prepare", f.worker_name],
      ["audit", "Mika"],
    ]) {
      await dialog
        .getByRole("combobox", { name: "Node details" })
        .selectOption(id);
      await dialog
        .getByRole("button", { name: "Assignee", exact: true })
        .click();
      await page
        .locator("[data-picker-item]")
        .filter({ hasText: name })
        .click();
    }
    await dialog
      .getByRole("button", { name: "Save and attach", exact: true })
      .click();
    await expect(dialog).toBeHidden();
    const goal =
      mode === "execute"
        ? "请按已附加的两节点计划直接开始执行。旧草稿写的 V7.1 / Archive 已过期；按上方需求卡确认的项目、版本和模块交付。在我明确验收前不要代我验收。"
        : "先只给我解释这个已附加方案的两个步骤、负责人和验收依据，不要开始、不要安排任务。等我明确批准。";
    async function send(text: string) {
      const editor = page.locator('[contenteditable="true"]').last();
      await editor.fill(text);
      const reply = page.waitForResponse(
        (r) =>
          new URL(r.url()).pathname.match(
            /^\/api\/chat\/sessions\/[^/]+\/messages$/,
          ) !== null && r.request().method() === "POST",
      );
      await page.getByRole("button", { name: "Send", exact: true }).click();
      const response = await reply;
      expect(response.ok()).toBeTruthy();
      return {
        body: response.request().postDataJSON(),
        accepted: await response.json(),
      };
    }
    const kickoff = await send(goal);
    expect(kickoff.body.workflow_requirement_start).toEqual({
      version,
      module: moduleDir,
    });
    await page.waitForURL(/\/chat\?session=/);
    const session = new URL(page.url()).searchParams.get("session")!;
    const sessionPath = "/api/chat/sessions/" + session;
    expect(await json(sessionPath)).toMatchObject({
      agent_id: f.mika,
      project_id: project.id,
    });
    const messages = () => json<ChatMessage[]>(sessionPath + "/messages");
    const first = (await messages()).find((x) => x.role === "user")!;
    expect(first.workflow_requirement_start).toEqual({
      project_id: project.id,
      project_name: project.title,
      version,
      module: moduleDir,
    });
    expect(first.workflow_revision).toBeGreaterThan(0);
    const ref = workflow + "/references/" + first.workflow_reference_id;
    const state = () => json<Execution>(ref + "/execution");
    const node = (e: Execution, id: string) =>
      e.nodes.find((n) => n.node_id === id)!;
    const proof: Record<string, unknown> = {
      mode,
      api_sha: health.commit,
      web_sha: build.source_commit,
      project: project.id,
      mika: f.mika,
      session,
      reference: first.workflow_reference_id,
      revision: first.workflow_revision,
      first_request: kickoff.body,
      first_task: kickoff.accepted.task_id,
      first_message_at: first.created_at,
      first_readback: first.workflow_requirement_start,
    };
    const save = () =>
      writeFile(
        info.outputPath("quick-start-evidence.json"),
        JSON.stringify(proof, null, 2),
      );
    await save();
    await expect
      .poll(
        async () =>
          (await messages()).some((x) => x.role === "assistant" && !!x.content),
        { timeout: 240000 },
      )
      .toBe(true);
    proof.kickoff_reply = (await messages())
      .filter((x) => x.role === "assistant")
      .map((x) => x.content);
    const initial = await state();
    proof.post_reply_state = initial.state;
    await save();
    if (mode === "plan") {
      expect(initial.state).toBe("unconfirmed");
      const issues = await json<{ issues: unknown[]; total: number }>(
        "/api/issues?project_id=" + project.id,
      );
      expect(issues.issues).toHaveLength(0);
      expect(issues.total).toBe(0);
      await expect(
        readFile(join(dir, moduleDir, version, "delivery.json")),
      ).rejects.toMatchObject({ code: "ENOENT" });
      proof.dispatched_issues = 0;
      proof.plan_readback_at = new Date().toISOString();
      await save();
      return;
    }
    // Mika and the worker can share one runtime slot. Queue time is
    // independent of the time allowed to produce and submit the delivery.
    const waitForReview = async (id: "prepare" | "audit") => {
      await expect
        .poll(
          async () => {
            const current = node(await state(), id);
            return (
              current.state === "review" ||
              current.run_status === "running" ||
              current.run_status === "completed"
            );
          },
          { timeout: 300_000, message: `Waiting for ${id} to start` },
        )
        .toBe(true);
      await expect
        .poll(async () => node(await state(), id).state, { timeout: 300_000 })
        .toBe("review");
    };
    await waitForReview("prepare");
    const ready = await state();
    const up = node(ready, "prepare");
    const next = node(ready, "audit");
    expect(ready.state).toBe("active");
    expect(next.state).toBe("waiting");
    expect(next.run_id).toBeFalsy();
    const delivery = await readFile(
      join(dir, moduleDir, version, "delivery.json"),
    );
    expect(JSON.parse(delivery.toString())).toMatchObject({
      project_id: project.id,
      version,
      module: moduleDir,
      ids: ["A", "C", "D"],
      cents: 51,
    });
    const sha = createHash("sha256").update(delivery).digest("hex");
    const comments = await json<{ content: string }[]>(
      "/api/issues/" + up.issue_id + "/comments",
    );
    expect(comments.some((c) => c.content.includes(sha))).toBe(true);
    proof.first_node = {
      observed_at: new Date().toISOString(),
      issue: up.issue_id,
      run: up.run_id,
      state: up.state,
      downstream_state: next.state,
      downstream_run: next.run_id ?? null,
      delivery: JSON.parse(delivery.toString()),
      sha256: sha,
      issue_digest_matched: true,
    };
    await save();
    const approval = await send(
      "我已核对实施节点的文件、金额和校验值，同意验收第一个节点。请你代我在这个工作流记录验收，并让原有的下一节点继续。最后一个节点仍由我验收。",
    );
    proof.approval_task = approval.accepted.task_id;
    proof.approval_request = approval.body;
    proof.approval_sent_at = new Date().toISOString();
    await save();
    await expect
      .poll(async () => node(await state(), "prepare").state, {
        timeout: 240000,
      })
      .toBe("accepted");
    await waitForReview("audit");
    const end = await state();
    const audit = node(end, "audit");
    expect(end.state).toBe("active");
    expect(node(end, "prepare")).toMatchObject({
      issue_id: up.issue_id,
      round: up.round,
      state: "accepted",
    });
    expect(audit).toMatchObject({
      issue_id: next.issue_id,
      round: next.round,
      state: "review",
    });
    const evidence = JSON.parse(
      await readFile(join(dir, moduleDir, version, "audit.json"), "utf8"),
    );
    expect(evidence).toMatchObject({
      source_issue_id: up.issue_id,
      version,
      module: moduleDir,
      cents: 51,
      sha256: sha,
      matched: true,
    });
    expect(
      createHash("sha256")
        .update(await readFile(join(dir, moduleDir, version, "delivery.json")))
        .digest("hex"),
    ).toBe(sha);
    expect(
      (await json<{ assignee_id: string }>("/api/issues/" + audit.issue_id))
        .assignee_id,
    ).toBe(f.mika);
    proof.final = {
      observed_at: new Date().toISOString(),
      workflow_state: end.state,
      upstream_state: node(end, "prepare").state,
      downstream_issue: audit.issue_id,
      downstream_run: audit.run_id,
      downstream_state: audit.state,
      audit: evidence,
    };
    await save();
  });
}

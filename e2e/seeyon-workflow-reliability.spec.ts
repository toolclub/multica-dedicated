import "./env";
import { test, expect } from "@playwright/test";
import { TestApiClient } from "./fixtures";

if (process.env.MULTICA_E2E_REQUIRE_WORKFLOW === "1" &&
    (!process.env.MULTICA_E2E_LDAP_PASSWORD || !process.env.MULTICA_E2E_BOB_PASSWORD)) {
  throw new Error("Required workflow verification needs both isolated LDAP accounts; refusing to skip it.");
}

type Execution = {
  state: string;
  version: number;
  plan_hash: string;
  plan_update_pending?: boolean;
  allowed_actions: string[];
  nodes: { node_id: string; state: string; issue_id: string; round: number; allowed_actions: string[] }[];
  issue_facts: { id: string; revision: number }[];
};

test("workflow controls preserve ownership, recover a round and protect existing work when disabled", async ({ page }, testInfo) => {
  test.skip(!process.env.MULTICA_E2E_LDAP_PASSWORD || !process.env.MULTICA_E2E_BOB_PASSWORD,
    "Requires isolated LDAP verification accounts");
  test.setTimeout(240_000);
  const alice = new TestApiClient();
  const bob = new TestApiClient();
  const identity = await alice.loginLDAP("alice", process.env.MULTICA_E2E_LDAP_PASSWORD!, { waitForRateLimit: true });
  const other = await bob.loginLDAP("bob", process.env.MULTICA_E2E_BOB_PASSWORD!, { waitForRateLimit: true });
  const request = async (api: TestApiClient, path: string, method = "GET", body?: unknown) => {
    const response = await api.request(path, { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
    expect(response.ok, `${method} ${path}: ${response.status} ${response.ok ? "" : await response.text()}`).toBeTruthy();
    return response.status === 204 ? null : response.json();
  };
  const ws = await request(alice, "/api/workspaces", "POST", {
    name: "Workflow recovery verification", slug: `workflow-recovery-${Date.now().toString(36)}`,
  });
  alice.setWorkspaceId(ws.id);
  alice.setWorkspaceSlug(ws.slug);
  let succeeded = false;
  try {
    const invite = await request(alice, `/api/workspaces/${ws.id}/members`, "POST", { email: other.user.email, role: "member" });
    await request(bob, `/api/invitations/${invite.id}/accept`, "POST", {});
    bob.setWorkspaceId(ws.id);
    bob.setWorkspaceSlug(ws.slug);
    await alice.markUserOnboarded();
    await request(alice, "/api/seeyon/workflows/config", "PATCH", { enabled: true });
    const project = await alice.createProject("Workflow reliability");
    const parent = await alice.createIssue("Recover work without losing its history", {
      project_id: project.id, assignee_type: "member", assignee_id: identity.user.id, status: "in_progress",
    });
    const graph = {
      description: "Verify authority, same-round retry, human takeover and disabled-feature recovery.",
      nodes: ["scope", "delivery", "independent"].map((id, index) => ({
        id, title: id, description: `Review the ${id} result`, requires_confirmation: true,
        assignee: { type: "member", id: id === "delivery" ? other.user.id : identity.user.id, name: id === "delivery" ? "Workflow Bob" : "Workflow Alice" },
        position: { x: index * 300, y: index === 2 ? 260 : 0 },
      })),
      edges: [{ id: "scope-delivery", source: "scope", target: "delivery", kind: "dependency" }],
    };
    const ref = await request(alice, "/api/seeyon/workflows/references", "POST", {
      name: "Recovery and human takeover", issue_id: parent.id, project_id: project.id, graph,
    });
    await request(alice, `/api/seeyon/workflows/references/${ref.id}/apply`, "POST", { version: ref.version });
    const path = `/api/seeyon/workflows/references/${ref.id}/execution`;
    const read = (): Promise<Execution> => request(alice, path);
    const command = (action: string, body: unknown) => request(alice, `${path}/${action}`, "POST", body);
    const recoverNode = async (action: "takeover" | "retry", version: number, nodeId: string) => {
      if (!process.env.MULTICA_E2E_CLI) return command(action, { version, node_id: nodeId });
      const { execFileSync } = await import("node:child_process");
      const env = { ...process.env };
      for (const key of ["MULTICA_TASK_ID", "MULTICA_AGENT_ID", "MULTICA_TASK_CONFIG_ROOT", "MULTICA_DAEMON_PORT"]) delete env[key];
      Object.assign(env, {
        MULTICA_TOKEN: alice.getToken()!, MULTICA_WORKSPACE_ID: ws.id,
        MULTICA_SERVER_URL: process.env.NEXT_PUBLIC_API_URL!, MULTICA_APP_URL: process.env.PLAYWRIGHT_BASE_URL!,
      });
      const output = execFileSync(process.env.MULTICA_E2E_CLI, [
        "--profile", "workflow-reliability-e2e", "workflow", "execution", action, ref.id,
        "--version", String(version), "--node", nodeId, "--output", "json",
      ], { env, cwd: process.env.MULTICA_E2E_RUNTIME_DIR, encoding: "utf8", timeout: 20_000 });
      return JSON.parse(output) as Execution;
    };
    await command("confirm", { plan_hash: (await read()).plan_hash });
    const wait = async (nodeId: string, state: string) => {
      await expect.poll(async () => (await read()).nodes.find((n) => n.node_id === nodeId)?.state,
        { timeout: 45_000, intervals: [500, 1000] }).toBe(state);
      return read();
    };
    await wait("scope", "running");
    let state = await wait("independent", "running");
    await expect.poll(async () => (await read()).nodes.filter((n) => n.issue_id).length).toBe(3);
    state = await read();
    const unfinishedParentDelete = await alice.request(`/api/issues/${parent.id}`, { method: "DELETE" });
    expect(unfinishedParentDelete.status).toBe(409);
    expect((await unfinishedParentDelete.json()).code).toBe("workflow_parent_execution_incomplete");
    expect((await request(alice, `/api/issues/${parent.id}`)).id).toBe(parent.id);
    expect((await read()).state).toBe("active");
    const bystander = await request(bob, path) as Execution;
    expect(bystander.allowed_actions).toContain("pause");
    expect(bystander.nodes.find(n => n.node_id === "delivery")?.allowed_actions).toContain("takeover");

    const scope = state.nodes.find((n) => n.node_id === "scope")!;
    const protectedDelete = await alice.request(`/api/issues/${scope.issue_id}`, { method: "DELETE" });
    expect(protectedDelete.status).toBe(409);
    expect((await read()).nodes.find((n) => n.node_id === "scope")!.issue_id).toBe(scope.issue_id);

    const descendant = await request(alice, "/api/issues", "POST", {
      title: "Disposable delegated task", parent_issue_id: scope.issue_id,
      project_id: project.id, status: "backlog",
    });
    await request(alice, `/api/issues/${descendant.id}`, "DELETE");

    await page.addInitScript((token) => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, alice.getToken()!);
    await page.setViewportSize({ width: 1600, height: 1000 });
    await page.goto(`/${ws.slug}/issues/${parent.identifier}`, { waitUntil: "domcontentloaded" });
    await page.getByRole("button", { name: /Workflow: Recovery and human takeover/ }).click();
    const canvas = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "Reference workflow", exact: true }) });
    await canvas.getByRole("combobox", { name: "Node details" }).selectOption("delivery");
    await canvas.getByRole("button", { name: "Take over manually", exact: true }).click();
    await expect(page.getByRole("alertdialog")).toBeVisible();
    await page.getByRole("alertdialog").getByRole("button", { name: "Cancel", exact: true }).click();
    expect((await read()).nodes.find((n) => n.node_id === "delivery")!.state).toBe("waiting");

    const delivery = state.nodes.find((n) => n.node_id === "delivery")!;
    expect(delivery.allowed_actions).toContain("takeover");
    await recoverNode("takeover", state.version, "delivery");
    await wait("delivery", "released");
    const takenOver = await request(alice, `/api/issues/${delivery.issue_id}`);
    expect(takenOver.assignee_type).toBe("member");
    expect(takenOver.assignee_id).toBe(identity.user.id);
    const unfinishedReleasedDelete = await alice.request(`/api/issues/${delivery.issue_id}`, { method: "DELETE" });
    expect(unfinishedReleasedDelete.status).toBe(409);
    expect((await read()).nodes.find((n) => n.node_id === "delivery")!.issue_id).toBe(delivery.issue_id);

    // Human takeover remains a boundary even when an upstream node is reworked.
    const releasedBefore = (await read()).nodes.find((n) => n.node_id === "delivery")!;
    await expect(canvas.getByText(/Under manual control/).first()).toBeVisible({ timeout: 15_000 });
    await canvas.getByRole("combobox", { name: "Node details" }).selectOption("scope");
    await canvas.getByRole("button", { name: "Request rework", exact: true }).click();
    await canvas.getByRole("textbox", { name: "What needs to change?" }).fill("Revise the upstream scope without reclaiming human work");
    await expect(canvas.getByText(/The current owner keeps the task/)).toBeVisible();
    const rework = page.waitForResponse(response => response.url().endsWith(`${path}/rework`));
    await canvas.getByRole("button", { name: "Confirm rework", exact: true }).click();
    expect((await rework).ok()).toBe(true);
    await expect.poll(async () => (await read()).nodes.find(n => n.node_id === "scope")?.round).toBe(scope.round + 1);
    state = await wait("scope", "running");
    expect(state.nodes.find(n => n.node_id === "delivery")).toMatchObject({
      issue_id: delivery.issue_id, round: releasedBefore.round, state: "released",
    });
    expect((await request(alice, `/api/issues/${delivery.issue_id}`)).assignee_id).toBe(takenOver.assignee_id);
    await page.screenshot({ path: testInfo.outputPath("01b-human-takeover-boundary.png"), animations: "disabled" });

    const originalDocument = await request(alice, `/api/seeyon/workflows/references/${ref.id}`);
    const changedDescription = await request(alice, `/api/seeyon/workflows/references/${ref.id}`, "PATCH", {
      version: originalDocument.version, graph: { ...graph, description: "A revised goal cannot reclaim the human-owned delivery" },
    });
    await request(alice, `/api/seeyon/workflows/references/${ref.id}/apply`, "POST", { version: changedDescription.version });
    await expect.poll(async () => !!(await read()).plan_update_pending).toBe(false);
    expect((await read()).nodes.find((n) => n.node_id === "delivery")!.state).toBe("released");
    const changedDocument = await request(alice, `/api/seeyon/workflows/references/${ref.id}`);
    const restored = await request(alice, `/api/seeyon/workflows/references/${ref.id}`, "PATCH", {
      version: changedDocument.version, graph,
    });
    await request(alice, `/api/seeyon/workflows/references/${ref.id}/apply`, "POST", { version: restored.version });
    await command("confirm", { plan_hash: (await read()).plan_hash });

    const independent = state.nodes.find((n) => n.node_id === "independent")!;
    await alice.updateIssue(independent.issue_id, { status: "cancelled" });
    state = await wait("independent", "blocked");
    expect(state.nodes.find((n) => n.node_id === "independent")!.allowed_actions).toContain("retry");
    await canvas.getByRole("combobox", { name: "Node details" }).selectOption("independent");
    await expect(canvas.getByRole("button", { name: "Retry this round", exact: true })).toBeVisible({ timeout: 15_000 });
    await recoverNode("retry", state.version, "independent");
    state = await wait("independent", "running");
    expect(state.nodes.find((n) => n.node_id === "independent")!.round).toBe(independent.round);
    expect(state.nodes.find((n) => n.node_id === "independent")!.issue_id).toBe(independent.issue_id);

    await expect(canvas).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("01-human-takeover-and-retry.png"), animations: "disabled" });

    await request(alice, "/api/seeyon/workflows/config", "PATCH", { enabled: false });
    state = await read();
    await command("pause", { version: state.version });
    expect((await read()).state).toBe("paused");
    await command("resume", { version: (await read()).version });
    expect((await read()).state).toBe("active");
    const disabledCreate = await alice.request("/api/seeyon/workflows/references", {
      method: "POST", body: JSON.stringify({ name: "Not permitted while disabled", project_id: project.id, graph }),
    });
    expect(disabledCreate.status).toBe(403);
    const forbiddenEdit = await alice.request(`/api/seeyon/workflows/references/${ref.id}`, {
      method: "PATCH", body: JSON.stringify({ version: ref.version, name: "Must not change" }),
    });
    expect(forbiddenEdit.status).toBe(403);
    await page.reload({ waitUntil: "domcontentloaded" });
    await page.getByRole("button", { name: /Workflow: Recovery and human takeover/ }).click();
    await expect(canvas.getByRole("textbox", { name: "Workflow name", exact: true })).toBeDisabled();
    await expect(canvas.getByRole("button", { name: "Add node", exact: true })).toHaveCount(0);
    await expect(canvas.getByRole("button", { name: "Pause coordination", exact: true })).toBeVisible();

    for (const id of ["scope", "independent"]) {
      state = await read();
      const node = state.nodes.find((n) => n.node_id === id)!;
      await alice.updateIssue(node.issue_id, { status: "in_review" });
      state = await wait(id, "review");
      const fact = state.issue_facts.find((f) => f.id === node.issue_id)!;
      await command("accept", { version: state.version, node_id: id, round: node.round, issue_revision: fact.revision });
      await wait(id, "accepted");
    }
    await alice.updateIssue(delivery.issue_id, { status: "done" });
    await expect.poll(async () => (await read()).state, { timeout: 45_000 }).toBe("completed");
    const finished = await read();
    const invalidPause = await alice.request(`${path}/pause`, {
      method: "POST", body: JSON.stringify({ version: finished.version }),
    });
    expect(invalidPause.status).toBe(409);
    expect((await read()).state).toBe("completed");

    // Removing a delivered node from the plan must release the original Issue
    // for normal lifecycle operations while preserving its history.
    await request(alice, "/api/seeyon/workflows/config", "PATCH", { enabled: true });
    const document = await request(alice, `/api/seeyon/workflows/references/${ref.id}`);
    const edited = await request(alice, `/api/seeyon/workflows/references/${ref.id}`, "PATCH", {
      version: document.version, graph: { ...graph, nodes: graph.nodes.filter((n) => n.id !== "independent") },
    });
    await request(alice, `/api/seeyon/workflows/references/${ref.id}/apply`, "POST", { version: edited.version });
    await command("confirm", { plan_hash: (await read()).plan_hash });
    await wait("independent", "retired");
    await alice.updateIssue(independent.issue_id, { status: "cancelled" });
    expect((await request(alice, `/api/issues/${independent.issue_id}`)).status).toBe("cancelled");
    await expect.poll(async () => (await read()).state, { timeout: 45_000 }).toBe("completed");
    await page.screenshot({ path: testInfo.outputPath("02-recovery-completed.png"), animations: "disabled" });
    const { writeFile } = await import("node:fs/promises");
    await writeFile(testInfo.outputPath("recovery-evidence.json"), JSON.stringify({
      workspace: ws.slug, parentId: parent.id, referenceId: ref.id, final: await read(),
    }, null, 2));
    succeeded = true;
  } finally {
    if (!succeeded || process.env.MULTICA_E2E_KEEP_DEMO !== "1") await alice.deleteWorkspace();
  }
});

test("two browser tabs retain separate workflow drafts and preserve edits before loading latest", async ({ page, context }, testInfo) => {
  test.skip(!process.env.MULTICA_E2E_LDAP_PASSWORD, "Requires an isolated LDAP verification account");
  test.setTimeout(120_000);
  const api = new TestApiClient();
  const login = await api.loginLDAP("alice", process.env.MULTICA_E2E_LDAP_PASSWORD!, { waitForRateLimit: true });
  const json = async (path: string, method = "GET", body?: unknown) => {
    const response = await api.request(path, { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
    expect(response.ok, `${method} ${path}: ${response.status}`).toBeTruthy();
    return response.json();
  };
  const ws = await json("/api/workspaces", "POST", { name: "Workflow draft isolation", slug: `workflow-drafts-${Date.now().toString(36)}` });
  api.setWorkspaceId(ws.id);
  api.setWorkspaceSlug(ws.slug);
  try {
    await api.markUserOnboarded();
    await json("/api/seeyon/workflows/config", "PATCH", { enabled: true });
    const project = await api.createProject("Draft isolation");
    const parents: string[] = [];
    for (const label of ["A", "B"]) {
      const parent = await api.createIssue(`Draft parent ${label}`, { project_id: project.id });
      parents.push(parent.identifier);
      const ref = await json("/api/seeyon/workflows/references", "POST", {
        name: `Draft ${label}`, issue_id: parent.id, project_id: project.id,
        graph: { nodes: [{ id: "plan", title: "Deliver", description: "Review delivery", assignee: { type: "member", id: login.user.id, name: "Workflow Alice" }, position: { x: 0, y: 0 } }], edges: [] },
      });
      await json(`/api/seeyon/workflows/references/${ref.id}/apply`, "POST", { version: ref.version });
    }
    await context.addInitScript((token) => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken()!);
    const second = await context.newPage();
    for (const [tab, index] of [[page, 0], [second, 1]] as const) {
      await tab.setViewportSize({ width: 1600, height: 1000 });
      await tab.goto(`/${ws.slug}/issues/${parents[index]}`, { waitUntil: "domcontentloaded" });
      await tab.getByRole("button", { name: `Workflow: Draft ${index === 0 ? "A" : "B"}` }).click();
    }
    await Promise.all([
      page.getByRole("textbox", { name: "Workflow name", exact: true }).fill("Unsent draft A"),
      second.getByRole("textbox", { name: "Workflow name", exact: true }).fill("Unsent draft B"),
    ]);
    // Closing flushes pending persistence; a browser reload then proves recovery
    // from storage rather than from the still-mounted editor's React state.
    for (const tab of [page, second]) {
      await tab.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).last().click();
      await expect(tab.getByRole("dialog")).not.toBeVisible();
      await tab.reload({ waitUntil: "domcontentloaded" });
    }
    for (const [tab, label] of [[page, "A"], [second, "B"]] as const) {
      await tab.getByRole("button", { name: new RegExp(`Workflow: (?:Draft ${label}|Unsent draft ${label})`) }).click();
      await expect(tab.getByRole("textbox", { name: "Workflow name", exact: true })).toHaveValue(`Unsent draft ${label}`);
    }
    await page.getByRole("button", { name: "Load latest", exact: true }).click();
    await page.getByRole("alert").getByRole("button", { name: "Load latest", exact: true }).click();
    await expect(page.getByRole("textbox", { name: "Workflow name", exact: true })).toHaveValue("Draft A");
    await page.getByText(/Draft backups \(/).click();
    await expect(page.getByRole("button", { name: /Recover draft: Unsent draft A/ })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("03-reload-preserved-backup.png"), animations: "disabled" });
    await second.close();
  } finally {
    await api.deleteWorkspace();
  }
});

test("the same workflow keeps simultaneous tab edits without inventing reload conflicts", async ({ page, context }, testInfo) => {
  test.skip(!process.env.MULTICA_E2E_LDAP_PASSWORD, "Requires an isolated LDAP verification account");
  test.setTimeout(120_000);
  const api = new TestApiClient();
  const login = await api.loginLDAP("alice", process.env.MULTICA_E2E_LDAP_PASSWORD!, { waitForRateLimit: true });
  const json = async (path: string, method = "GET", body?: unknown) => {
    const response = await api.request(path, { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
    expect(response.ok, `${method} ${path}: ${response.status}`).toBeTruthy();
    return response.json();
  };
  const ws = await json("/api/workspaces", "POST", { name: "Shared workflow draft verification", slug: `workflow-shared-draft-${Date.now().toString(36)}` });
  api.setWorkspaceId(ws.id);
  api.setWorkspaceSlug(ws.slug);
  try {
    await api.markUserOnboarded();
    await json("/api/seeyon/workflows/config", "PATCH", { enabled: true });
    const project = await api.createProject("Shared draft verification");
    const parent = await api.createIssue("One workflow, two editors", { project_id: project.id });
    await context.addInitScript((token) => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken()!);
    let subscribed = false;
    page.on("websocket", (socket) => socket.on("framereceived", ({ payload }) => {
      try { if (JSON.parse(String(payload)).type === "auth_ack") subscribed = true; } catch { /* Non-JSON protocol frames do not acknowledge authentication. */ }
    }));
    await page.goto(`/${ws.slug}/issues/${parent.identifier}`, { waitUntil: "domcontentloaded" });
    await expect(page.getByRole("button", { name: "Workflow", exact: true })).toBeVisible();
    await expect.poll(() => subscribed).toBe(true);
    const ref = await json("/api/seeyon/workflows/references", "POST", {
      name: "Shared plan", issue_id: parent.id, project_id: project.id,
      graph: { nodes: [{ id: "delivery", title: "Delivery", description: "Complete the reviewed plan", assignee: { type: "member", id: login.user.id, name: "Workflow Alice" }, position: { x: 0, y: 0 } }], edges: [] },
    });
    await json(`/api/seeyon/workflows/references/${ref.id}/apply`, "POST", { version: ref.version });
    await expect(page.getByRole("button", { name: /^Workflow: Shared plan/ })).toBeVisible({ timeout: 10_000 });
    await page.getByRole("button", { name: /^Workflow:/ }).click();
    const name = page.getByRole("textbox", { name: "Workflow name", exact: true });
    const close = async (tab: typeof page) => {
      await tab.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).last().click();
      await expect(tab.getByRole("dialog")).not.toBeVisible();
    };
    for (const value of ["Sequential draft one", "Sequential draft two"]) {
      await name.fill(value);
      await close(page);
      await page.reload({ waitUntil: "domcontentloaded" });
      await page.getByRole("button", { name: /^Workflow:/ }).click();
      await expect(name).toHaveValue(value);
      await expect(page.getByText(/^Draft backups \(/)).toHaveCount(0);
    }
    const second = await context.newPage();
    await second.goto(`/${ws.slug}/issues/${parent.identifier}`, { waitUntil: "domcontentloaded" });
    await second.getByRole("button", { name: /^Workflow:/ }).click();
    await expect(second.getByRole("textbox", { name: "Workflow name", exact: true })).toHaveValue("Sequential draft two");
    await Promise.all([
      name.fill("Concurrent alpha"),
      second.getByRole("textbox", { name: "Workflow name", exact: true }).fill("Concurrent beta"),
    ]);
    await close(page);
    await close(second);
    await page.reload({ waitUntil: "domcontentloaded" });
    await page.getByRole("button", { name: /^Workflow:/ }).click();
    const current = await name.inputValue();
    expect(["Concurrent alpha", "Concurrent beta"]).toContain(current);
    const other = current === "Concurrent alpha" ? "Concurrent beta" : "Concurrent alpha";
    await page.getByText(/^Draft backups \(/).click();
    await expect(page.getByRole("button", { name: new RegExp(`^Recover draft: ${other}`) })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("04-same-scope-concurrent-drafts.png"), animations: "disabled" });
    await page.getByRole("button", { name: new RegExp(`^Recover draft: ${other}`) }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Keep draft and restore", exact: true }).click();
    await expect(name).toHaveValue(other);
    await close(page);
    await page.reload({ waitUntil: "domcontentloaded" });
    await page.getByRole("button", { name: /^Workflow:/ }).click();
    await expect(name).toHaveValue(other);
    await second.close();
  } finally {
    await api.deleteWorkspace();
  }
});

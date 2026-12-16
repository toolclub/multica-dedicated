import "./env";
import { readFile, writeFile } from "node:fs/promises";
import { test, expect, type Browser, type Page } from "@playwright/test";
import { TestApiClient } from "./fixtures";

type Fixture = {
  workspaceId: string;
  workspaceSlug: string;
  referenceId: string;
  parentIssueId: string;
  projectId: string;
  nodeCount: number;
  accounts: { owner: { username: string }; viewer: { username: string } };
  stage?: string;
  expectedExecutionState?: string;
  nodes: { id: string; title: string; assigneeType: "member" | "agent" | "squad"; assigneeName: string; expectedState?: string }[];
  probes: { memberNodeId: string; agentNodeId: string; squadNodeId: string };
  // Optional checkpoint: the driver advances this node after live-ready.json.
  liveProbe?: { nodeId: string; expectedState: string; timeoutMs?: number };
};
type Execution = {
  state: string;
  version: number;
  plan_hash: string;
  confirmed_plan_hash: string;
  allowed_actions: string[];
  nodes: { node_id: string; state: string; issue_id: string | null; round: number; allowed_actions: string[] }[];
};
const labels: Record<string, string> = {
  waiting: "Waiting for prerequisites", ready: "Ready", running: "In progress", review: "Awaiting acceptance",
  accepted: "Accepted", blocked: "Blocked", released: "Under manual control", retired: "Retired",
};

test.beforeEach(() => {
  test.skip(process.env.MULTICA_RUN_ULTIMATE_UI !== "1", "Use the explicit local ultimate-workflow configuration");
});

async function fixture(): Promise<Fixture> {
  const data = JSON.parse(await readFile(process.env.MULTICA_ULTIMATE_MANIFEST!, "utf8")) as Fixture;
  for (const key of ["workspaceId", "workspaceSlug", "referenceId", "parentIssueId", "projectId"] as const) {
    expect(typeof data[key], `manifest.${key}`).toBe("string");
    expect(data[key].length).toBeGreaterThan(0);
  }
  expect(data.nodeCount).toBe(15);
  expect(data.nodes).toHaveLength(15);
  expect(new Set(data.nodes.map((node) => node.id)).size).toBe(15);
  for (const type of ["member", "agent", "squad"] as const) {
    expect(data.nodes.some((node) => node.assigneeType === type), `fixture includes ${type}`).toBe(true);
  }
  expect(data.accounts.owner.username).not.toBe(data.accounts.viewer.username);
  for (const [key, type] of [["memberNodeId", "member"], ["agentNodeId", "agent"], ["squadNodeId", "squad"]] as const) {
    expect(data.nodes.find((node) => node.id === data.probes[key])?.assigneeType).toBe(type);
  }
  if (data.liveProbe) expect(labels[data.liveProbe.expectedState]).toBeTruthy();
  return data;
}

async function login(data: Fixture, role: "owner" | "viewer") {
  const client = new TestApiClient();
  const identity = await client.loginLDAP(data.accounts[role].username,
    process.env[role === "owner" ? "MULTICA_E2E_LDAP_PASSWORD" : "MULTICA_E2E_BOB_PASSWORD"]!);
  client.setWorkspaceId(data.workspaceId);
  client.setWorkspaceSlug(data.workspaceSlug);
  return { client, identity };
}

async function json(client: TestApiClient, path: string, method = "GET", body?: unknown) {
  const response = await client.request(path, { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
  expect(response.ok, `${method} ${path}: HTTP ${response.status}`).toBe(true);
  return response.status === 204 ? undefined : response.json();
}

async function openAccount(browser: Browser, client: TestApiClient) {
  const context = await browser.newContext({ viewport: { width: 1720, height: 1080 }, locale: "en-US" });
  await context.addInitScript((token) => {
    localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, client.getToken()!);
  return { context, page: await context.newPage() };
}

async function openCanvas(page: Page, data: Fixture, parent = data.parentIssueId) {
  await page.goto(`${process.env.PLAYWRIGHT_BASE_URL}/${data.workspaceSlug}/issues/${parent}`, { waitUntil: "domcontentloaded" });
  await page.getByRole("button", { name: /^Workflow:/ }).click();
  const dialog = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "Reference workflow", exact: true }) });
  await expect(dialog).toBeVisible();
  return dialog;
}

test("fifteen-node canvas shows the real mixed workforce, links and live execution with restricted viewer controls", async ({ browser }, testInfo) => {
  const data = await fixture();
  const owner = await login(data, "owner");
  const viewer = await login(data, "viewer");
  const session = await openAccount(browser, owner.client);
  const other = await openAccount(browser, viewer.client);
  const executionPath = `/api/seeyon/workflows/references/${data.referenceId}/execution`;
  const read = (): Promise<Execution> => json(owner.client, executionPath);
  try {
    const dialog = await openCanvas(session.page, data);
    const initial = await read();
    if (data.expectedExecutionState) expect(initial.state).toBe(data.expectedExecutionState);
    for (const node of data.nodes) {
      if (node.expectedState) expect(initial.nodes.find((item) => item.node_id === node.id)?.state, node.id).toBe(node.expectedState);
    }
    const canvas = dialog.locator(".react-flow");
    await expect(canvas.locator(".react-flow__node")).toHaveCount(15);
    await expect(dialog.getByRole("combobox", { name: "Node details" }).locator("option")).toHaveCount(16);
    await dialog.getByRole("button", { name: "Fullscreen editor", exact: true }).click();
    await expect(dialog.getByRole("button", { name: "Exit fullscreen", exact: true })).toBeVisible();
    await expect.poll(async () => (await dialog.boundingBox())?.width ?? 0).toBeGreaterThanOrEqual(1700);
    await expect.poll(async () => (await dialog.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(1060);
    await dialog.getByRole("button", { name: "Fit all nodes", exact: true }).click();
    await expect.poll(async () => canvas.evaluate((element) => {
      const bounds = element.getBoundingClientRect();
      return [...element.querySelectorAll(".react-flow__node")].every((node) => {
        const rect = node.getBoundingClientRect();
        return rect.left >= bounds.left - 3 && rect.top >= bounds.top - 3 &&
          rect.right <= bounds.right + 3 && rect.bottom <= bounds.bottom + 3;
      });
    })).toBe(true);
    await session.page.screenshot({ path: testInfo.outputPath("01-fifteen-node-overview.png"), animations: "disabled" });

    for (const nodeId of [data.probes.memberNodeId, data.probes.agentNodeId, data.probes.squadNodeId]) {
      const node = data.nodes.find((item) => item.id === nodeId)!;
      expect(node, `manifest probe ${nodeId}`).toBeTruthy();
      await dialog.getByRole("combobox", { name: "Node details" }).selectOption(nodeId);
      const aside = dialog.locator("aside");
      await expect(aside.getByRole("textbox", { name: "Title", exact: false })).toHaveValue(node.title);
      const assignee = aside.getByRole("button", { name: "Assignee", exact: true });
      await expect(assignee).toContainText(node.assigneeName);
      await expect(assignee.locator('[data-slot="avatar"]')).toBeVisible();
      const state = await read();
      if (node.expectedState) expect(state.nodes.find((item) => item.node_id === nodeId)?.state).toBe(node.expectedState);
      const issueId = state.nodes.find((item) => item.node_id === nodeId)?.issue_id;
      expect(issueId, `${nodeId} automatically has an Issue`).toBeTruthy();
      const link = aside.getByRole("link", { name: /^Open issue:/ });
      await expect(link).toHaveAttribute("href", new RegExp(`/issues/${issueId}$`));
      const popupPromise = session.page.waitForEvent("popup");
      await link.click();
      const issuePage = await popupPromise;
      await issuePage.waitForLoadState("domcontentloaded");
      await expect(issuePage).toHaveURL(new RegExp(`/issues/${issueId}$`));
      const issue = await json(owner.client, `/api/issues/${issueId}`);
      await expect(issuePage.getByText(issue.title, { exact: true }).first()).toBeVisible();
      await issuePage.close();
      await session.page.screenshot({ path: testInfo.outputPath(`02-${node.assigneeType}-details.png`), animations: "disabled" });
    }

    const viewerDialog = await openCanvas(other.page, data);
    const visible = await json(viewer.client, executionPath) as Execution;
    expect(visible.allowed_actions).toEqual([]);
    expect(visible.nodes.every((node) => node.allowed_actions.length === 0)).toBe(true);
    for (const action of ["Confirm this plan", "Pause coordination", "Resume coordination", "Take over manually", "Retry this round", "Accept this round", "Request rework"]) {
      await expect(viewerDialog.getByRole("button", { name: action, exact: true })).toHaveCount(0);
    }
    await other.page.screenshot({ path: testInfo.outputPath("03-viewer-readonly-controls.png"), animations: "disabled" });

    if (data.liveProbe) {
      const probe = data.liveProbe;
      await dialog.getByRole("combobox", { name: "Node details" }).selectOption(probe.nodeId);
      const before = await read();
      expect(before.nodes.find((node) => node.node_id === probe.nodeId)?.state).not.toBe(probe.expectedState);
      await writeFile(testInfo.outputPath("live-ready.json"), JSON.stringify({ referenceId: data.referenceId, nodeId: probe.nodeId, expectedState: probe.expectedState }));
      await expect.poll(async () => (await read()).nodes.find((node) => node.node_id === probe.nodeId)?.state,
        { timeout: probe.timeoutMs ?? 180_000, intervals: [1000] }).toBe(probe.expectedState);
      const current = (await read()).nodes.find((node) => node.node_id === probe.nodeId)!;
      await expect(dialog.locator("aside").getByText(`${labels[probe.expectedState]} · Round ${current.round}`, { exact: true })).toBeVisible({ timeout: 15_000 });
      await session.page.screenshot({ path: testInfo.outputPath("04-live-transition-without-reload.png"), animations: "disabled" });
    }
  } finally {
    await session.context.close();
    await other.context.close();
  }
});

test("isolated human-only editing fixture preserves dirty edits, requires plan confirmation and detects two-account conflicts", async ({ browser }, testInfo) => {
  const data = await fixture();
  const owner = await login(data, "owner");
  const viewer = await login(data, "viewer");
  const name = `Ultimate UI isolation ${Date.now().toString(36)}`;
  // This graph intentionally contains no agent/squad: UI verification must not
  // start a real model task or change the driver's fifteen-node delivery graph.
  const parent = await owner.client.createIssue(name, {
    project_id: data.projectId, assignee_type: "member", assignee_id: owner.identity.user.id, status: "in_progress",
  });
  const source = await json(owner.client, `/api/seeyon/workflows/references/${data.referenceId}`);
  const activeIds = new Set(data.nodes.map((node) => node.id));
  const graph = {
    ...source.graph,
    description: "Isolated human-only fifteen-node UI copy. No model or runtime execution.",
    nodes: source.graph.nodes.filter((node: { id: string }) => activeIds.has(node.id)).map((node: Record<string, unknown>) => ({
      ...node, issue_id: undefined,
      assignee: { type: "member", id: owner.identity.user.id, name: owner.identity.user.name }, requires_confirmation: true,
    })),
    edges: source.graph.edges.filter((edge: { source: string; target: string }) => activeIds.has(edge.source) && activeIds.has(edge.target)),
  };
  expect(graph.nodes).toHaveLength(15);
  const incoming = new Set(graph.edges.filter((edge: { kind: string }) => edge.kind === "dependency").map((edge: { target: string }) => edge.target));
  const probeId = graph.nodes.find((node: { id: string }) => !incoming.has(node.id))?.id as string | undefined;
  expect(probeId, "The copied DAG has a root for human-only state verification").toBeTruthy();
  let reference = await json(owner.client, "/api/seeyon/workflows/references", "POST", {
    name, issue_id: parent.id, project_id: data.projectId, graph,
  });
  reference = await json(owner.client, `/api/seeyon/workflows/references/${reference.id}/apply`, "POST", { version: reference.version });
  const executionPath = `/api/seeyon/workflows/references/${reference.id}/execution`;
  const read = (): Promise<Execution> => json(owner.client, executionPath);
  const probe = async () => (await read()).nodes.find((node) => node.node_id === probeId);
  // Kept for inspection; this manifest contains IDs, never account credentials.
  await writeFile(testInfo.outputPath("isolated-ui-fixture.json"), JSON.stringify({ referenceId: reference.id, parentIssueId: parent.id, workspaceId: data.workspaceId }));
  const session = await openAccount(browser, owner.client);
  const other = await openAccount(browser, viewer.client);
  try {
    let dialog = await openCanvas(session.page, data, parent.id);
    expect((await read()).state).toBe("unconfirmed");
    await dialog.getByRole("button", { name: "Confirm this plan", exact: true }).click();
    await expect(dialog.locator(".react-flow__node")).toHaveCount(15);
    await expect.poll(async () => (await probe())?.state, { timeout: 45_000 }).toBe("running");
    await dialog.getByRole("combobox", { name: "Node details" }).selectOption(probeId!);
    const dirtyTitle = "Human review with preserved local clarification";
    await dialog.locator("aside").getByRole("textbox", { name: "Title", exact: false }).fill(dirtyTitle);
    const child = (await probe())!.issue_id!;
    await owner.client.updateIssue(child, { status: "in_review" });
    await expect.poll(async () => (await probe())?.state, { timeout: 45_000 }).toBe("review");
    await expect(dialog.locator("aside").getByText(/Awaiting acceptance/)).toBeVisible({ timeout: 15_000 });
    await expect(dialog.locator("aside").getByRole("textbox", { name: "Title", exact: false })).toHaveValue(dirtyTitle);
    await session.page.screenshot({ path: testInfo.outputPath("05-dirty-edit-survives-live-update.png"), animations: "disabled" });
    const oldHash = (await read()).plan_hash;
    await dialog.getByRole("button", { name: "Save and attach", exact: true }).click();
    await expect(dialog).not.toBeVisible();
    dialog = await openCanvas(session.page, data, parent.id);
    const changed = await read();
    expect(changed.plan_hash).not.toBe(oldHash);
    expect(changed.confirmed_plan_hash).toBe(oldHash);
    await dialog.getByRole("button", { name: "Confirm this plan", exact: true }).click();
    await expect.poll(async () => (await read()).confirmed_plan_hash).toBe(changed.plan_hash);
    await expect.poll(async () => (await probe())?.round).toBe(2);
    await session.page.screenshot({ path: testInfo.outputPath("06-edited-plan-explicitly-confirmed.png"), animations: "disabled" });

    const otherDialog = await openCanvas(other.page, data, parent.id);
    await dialog.getByRole("textbox", { name: "Workflow name", exact: true }).fill(`${name} owner edit`);
    await otherDialog.getByRole("textbox", { name: "Workflow name", exact: true }).fill(`${name} viewer edit`);
    await dialog.getByRole("button", { name: "Save draft", exact: true }).click();
    await expect.poll(async () => (await json(owner.client, `/api/seeyon/workflows/references/${reference.id}`)).name).toBe(`${name} owner edit`);
    await otherDialog.getByRole("button", { name: "Save draft", exact: true }).click();
    await expect(otherDialog.getByRole("alert")).toContainText("changed elsewhere");
    await expect(otherDialog.getByRole("textbox", { name: "Workflow name", exact: true })).toHaveValue(`${name} viewer edit`);
    await expect(otherDialog.getByRole("alert").getByRole("button", { name: "Load latest", exact: true })).toBeVisible();
    expect((await json(owner.client, `/api/seeyon/workflows/references/${reference.id}`)).name).toBe(`${name} owner edit`);
    await other.page.screenshot({ path: testInfo.outputPath("07-two-account-conflict-preserves-draft.png"), animations: "disabled" });
  } finally {
    await session.context.close();
    await other.context.close();
  }
});

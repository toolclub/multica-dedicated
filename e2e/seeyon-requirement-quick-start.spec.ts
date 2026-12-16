import { readFile } from "node:fs/promises";
import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("Mika quick start sends chat, file, and fixed requirement metadata together", async ({ page }, info) => {
  test.setTimeout(90_000);
  page.setDefaultTimeout(12_000);
  const api = new TestApiClient();
  const stamp = Date.now().toString(36);
  await api.login(`quick-start-${stamp}@example.com`, "Quick Start Tester");
  const request = (path: string, method = "GET", body?: unknown) =>
    api.request(path, { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
  const json = async (path: string, method = "GET", body?: unknown) => {
    const response = await request(path, method, body);
    expect(response.ok, `${method} ${path}: ${response.status} ${response.ok ? "" : await response.text()}`).toBeTruthy();
    return response.json();
  };

  const workspace = await api.ensureWorkspace("Requirement quick start", `quick-start-${stamp}`);
  try {
    await api.markUserOnboarded();
    const project = await api.createProject("Organization");
    const other = await api.createProject("Other");
    const registered = await json("/api/daemon/register", "POST", {
      workspace_id: workspace.id, daemon_id: `quick-start-${stamp}`, device_name: "Local test",
      cli_version: "0.7.0", runtimes: [{ name: "Fixture", type: "claude", version: "fixture", status: "online" }],
    });
    const mika = await json("/api/agents/mika", "POST", { runtime_id: registered.runtimes[0].id, language: "en" });
    const base = "/api/seeyon/workflows";
    expect(await json(base + "/config", "PATCH", { enabled: true })).toMatchObject({ enabled: true });
    const template = JSON.parse(await readFile("server/internal/seeyon/workflows/docs/templates/v8-standard-delivery.json", "utf8"));
    const draft = await json(base + "/templates", "POST", template);
    const published = await json(base + "/templates/" + draft.id + "/publish", "POST", { version: draft.version });
    expect(published.active_graph.nodes).toHaveLength(14);
    expect(published.active_graph.edges).toHaveLength(23);
    expect(published.active_graph.nodes.every((node: { assignee?: unknown }) => !node.assignee)).toBe(true);
    expect(published.active_graph.nodes.find((node: { title: string }) => node.title === "产品设计").deliverable).toContain("组织模型/通讯录/V8.3/");

    await page.addInitScript(token => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken()!);
    await page.setViewportSize({ width: 1450, height: 950 });
    const browserConfig = page.waitForResponse(response => response.url().endsWith(base + "/config") && response.request().method() === "GET");
    await page.goto(`/${workspace.slug}/chat`);
    expect(await (await browserConfig).json()).toMatchObject({ enabled: true });
    await expect(page.getByRole("region", { name: "Requirement details" })).toHaveCount(0);
    await page.getByRole("button", { name: "Quick start", exact: true }).click();
    await page.getByRole("radio", {name:"Blank workflow", exact:true}).check();
    await page.getByRole("link", {name:"Continue with Mika", exact:true}).click();

    const form = page.getByRole("region", { name: "Requirement details" });
    await expect(form).toBeVisible();
    const editor = page.locator('[contenteditable="true"]').last();
    const goal = "Use the attached requirement. The old draft says V8.2.";
    await editor.fill(goal);
    const send = page.getByRole("button", { name: "Send", exact: true });
    await send.click();
    await expect(form.getByRole("alert")).toHaveText("Choose a project.");
    await form.getByRole("button", { name: "No project" }).click();
    await page.locator("[data-picker-item]").filter({ hasText: project.title }).click();
    await send.click();
    await expect(form.getByRole("alert")).toContainText("Enter a release version");
    await form.getByRole("textbox", { name: /Release version/ }).fill("V8.3");
    await form.getByTestId("requirement-module-toggle").click();
    await form.getByRole("textbox", { name: /Module directory/ }).fill("通讯录");
    await send.click();
    // A missing attachment opens the editor directly, keeping the first turn unsent.
    const canvas = page.getByRole("dialog", { name: "Reference workflow", exact: true });
    await expect(canvas.getByRole("button", { name: "Save and attach", exact: true })).toBeVisible();
    await expect(canvas.getByRole("button", { name: project.title })).toBeDisabled();
    await expect(page).toHaveURL(/quickStart=requirement/);
    await expect(editor).toContainText(goal);

    await canvas.getByRole("button", { name: "Start from scratch" }).click();
    await canvas.getByRole("textbox", { name: "Workflow name" }).fill("Quick start test plan");
    await canvas.getByRole("button", { name: "Add node", exact: true }).click();
    await canvas.getByRole("textbox", { name: /^Title/ }).fill("Review requirements");
    await canvas.getByRole("textbox", { name: /^Description/ }).fill("Review requirements and put the accepted spec in the target version directory.");
    await canvas.getByRole("button", { name: "Assignee", exact: true }).click();
    await page.locator("[data-picker-item]").filter({ hasText: "Quick Start Tester" }).click();
    await canvas.getByRole("button", { name: "Save and attach", exact: true }).click();
    await expect(canvas).toBeHidden();
    await expect(form.getByRole("alert")).toHaveCount(0);

    await editor.evaluate(node => {
      const clipboardData = new DataTransfer();
      clipboardData.items.add(new File(["# requirement"], "requirement.txt", { type: "text/plain" }));
      node.dispatchEvent(new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }));
    });
    await expect(page.getByText("requirement.txt", { exact: true })).toBeVisible();
    await expect(send).toBeEnabled();
    await page.screenshot({ path: info.outputPath("01-requirement-composer.png") });
    await send.click();
    await page.waitForURL(/\/chat\?session=/);
    const sessionId = new URL(page.url()).searchParams.get("session");
    const sessionPath = `/api/chat/sessions/${sessionId}`;
    const session = await json(sessionPath);
    expect(session).toMatchObject({ project_id: project.id, agent_id: mika.id });
    const messages = await json(sessionPath + "/messages");
    const first = messages.find((message: { role: string }) => message.role === "user");
    expect(first).toMatchObject({
      workflow_requirement_start: { version: "V8.3", project_id: project.id, project_name: project.title, module: "通讯录" },
      attachments: [expect.objectContaining({ filename: "requirement.txt" })],
    });
    expect(first.content).toContain(goal);
    expect(first.workflow_revision).toBeGreaterThan(0);

    // A conflicting project and an already-started reference cannot be used to
    // create a second kickoff. A plain later message needs no requirement fields.
    const another = await json("/api/chat/sessions", "POST", { agent_id: mika.id, title: "Other chat", project_id: other.id });
    const second = await request(`/api/chat/sessions/${another.id}/messages`, "POST", {
      content: "Duplicate kickoff",
      workflow_reference_id: first.workflow_reference_id,
      workflow_revision: first.workflow_revision,
      workflow_requirement_start: { version: "V8.9" },
    });
    expect(second.status).toBe(409);
    expect(await json(`/api/chat/sessions/${another.id}/messages`)).toHaveLength(0);
    await json(sessionPath + "/messages", "POST", { content: "Follow up without a new card." });

    await page.reload();
    await expect(page.getByText("V8.3", { exact: true })).toBeVisible();
    await expect(page.getByText("requirement.txt", { exact: true })).toBeVisible();
    await expect(page.getByText("Follow up without a new card.", { exact: true })).toBeVisible();
    await expect(form).toHaveCount(0);
    await page.screenshot({ path: info.outputPath("02-sent-requirement.png") });
  } finally {
    await api.deleteWorkspace();
  }
});

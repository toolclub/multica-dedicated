import { writeFile } from "node:fs/promises";
import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test.use({ locale: "en-US", channel: process.env.MULTICA_E2E_BROWSER_CHANNEL });

test("LDAP workflow library opens prior revisions, pins quick start and reuses a completed address-book task", async ({
  page,
  baseURL,
}, info) => {
  const slug = process.env.MULTICA_E2E_LIBRARY_WORKSPACE;
  test.skip(
    !slug || !process.env.MULTICA_E2E_LDAP_USERNAME,
    "Requires an isolated LDAP workflow workspace",
  );
  test.setTimeout(150_000);
  const origin = new URL(baseURL!);
  expect(["localhost", "127.0.0.1"]).toContain(origin.hostname);
  expect(["localhost", "127.0.0.1"]).toContain(
    new URL(process.env.NEXT_PUBLIC_API_URL!).hostname,
  );
  page.setDefaultTimeout(12_000);
  const health = await (await page.request.get("/health")).json();
  const build = await (await page.request.get("/build-info.json")).json();
  const config = await (await page.request.get("/api/config")).json();
  expect(config.auth_provider).toBe("ldap");
  expect(health.commit).toBeTruthy();
  expect(build.source_commit).toBe(health.commit);
  if (process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT)
    expect(health.commit).toBe(process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT);
  const api = new TestApiClient();
  const username = process.env.MULTICA_E2E_LDAP_USERNAME!;
  const password = process.env.MULTICA_E2E_LDAP_PASSWORD!;
  const login = await api.loginLDAP(username, password, {
    waitForRateLimit: true,
  });
  const ws = (await api.getWorkspaces()).find((w) => w.slug === slug);
  expect(ws).toBeDefined();
  api.setWorkspaceId(ws!.id);
  api.setWorkspaceSlug(ws!.slug);
  const base = "/api/seeyon/workflows";
  async function json(path: string, method = "GET", body?: unknown) {
    const response = await api.request(path, {
      method,
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    expect(
      response.ok,
      method +
        " " +
        path +
        " HTTP " +
        response.status +
        (response.ok ? "" : " " + (await response.text()).slice(0, 200)),
    ).toBeTruthy();
    return response.json();
  }
  if (!(await json(base + "/config")).enabled) {
    expect(
      await json(base + "/config", "PATCH", { enabled: true }),
    ).toMatchObject({ enabled: true });
  }
  const stamp = Date.now().toString(36);
  const title = "通讯录范围核对 " + stamp,
    newTitle = title + " v2";
  const node = {
    id: "design",
    title: "核对前后端范围",
    description: "本次需求的临时说明",
    position: { x: 0, y: 0 },
    assignee: { type: "member", id: login.user.id },
    requires_confirmation: true,
    deliverable: "范围对照表",
    acceptance: "前端后端已使用同一部门范围",
  };
  const graph = { nodes: [node], edges: [], description: "本项目的临时目录" };
  let template = await json(base + "/templates", "POST", {
    name: title,
    graph,
  });
  const path = base + "/templates/" + template.id;
  const first = await json(path + "/publish", "POST", {
    version: template.version,
  });
  template = await json(path, "PATCH", {
    version: first.version,
    name: newTitle,
  });
  const published = await json(path + "/publish", "POST", {
    version: template.version,
  });
  const project = await api.createProject(title);
  const projectID = project.id;
  const reference = await json(base + "/references", "POST", {
    name: title,
    template_id: template.id,
    template_revision: first.active_revision,
    graph,
    project_id: projectID,
  });
  const applied = await json(
    base + "/references/" + reference.id + "/apply",
    "POST",
    { version: reference.version },
  );
  const execution = base + "/references/" + reference.id + "/execution";
  const status = await json(execution);
  await json(execution + "/confirm", "POST", {
    version: status.version,
    plan_hash: status.plan_hash,
  });
  let issueID = "";
  await expect
    .poll(
      async () => {
        const run = await json(execution);
        const current = run.nodes.find(
          (n: { node_id: string }) => n.node_id === "design",
        );
        if (current?.state === "running") issueID = current.issue_id;
        return !!issueID;
      },
      { timeout: 40_000 },
    )
    .toBeTruthy();
  await json("/api/issues/" + issueID, "PUT", { status: "done" });
  await expect
    .poll(async () => (await json(execution)).state, { timeout: 35_000 })
    .toBe("completed");

  await page.goto("/login");
  async function submitLDAP() {
    await page.locator("#ldap-username").fill(username);
    await page.locator("#ldap-password").fill(password);
    const result = page.waitForResponse(r => new URL(r.url()).pathname === "/auth/ldap" && r.request().method() === "POST");
    await page.locator('button[form="ldap-login-form"]').click();
    return result;
  }
  let signedIn = await submitLDAP();
  if (signedIn.status() === 429) {
    const seconds = Number((await signedIn.allHeaders())["retry-after"] ?? "60");
    await new Promise(resolve => setTimeout(resolve, (Number.isFinite(seconds) ? Math.min(60,Math.max(1,seconds)) : 60) * 1000 + 150));
    signedIn = await submitLDAP();
  }
  expect(signedIn.status()).toBe(200);
  await expect(page).not.toHaveURL(/\/login/);
  await page.goto("/" + slug + "/issues");
  const quick = page.getByRole("button", { name: "Quick start", exact: true });
  await expect(quick).toHaveCount(1);
  await expect(
    page.getByRole("link", { name: "Workflow management", exact: true }),
  ).toHaveCount(0);
  await quick.click();
  const guide = page.getByRole("dialog", { name: "Quick start" });
  await guide
    .getByRole("button", { name: "Create issue", exact: true })
    .click();
  await expect(guide).toBeHidden();
  await expect(page.getByRole("dialog").first()).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await quick.click();
  await guide
    .getByRole("radio", { name: "Blank workflow", exact: true })
    .check();
  await guide
    .getByRole("link", { name: "Continue with Mika", exact: true })
    .click();
  await expect(
    page.getByRole("region", { name: "Requirement details" }),
  ).toBeVisible();
  expect(new URL(page.url()).searchParams.has("template")).toBe(false);
  await page.goto("/" + slug + "/issues");
  await quick.click();
  await guide
    .getByRole("radio", { name: "Published template", exact: true })
    .check();
  await guide
    .getByRole("combobox")
    .selectOption(template.id + ":" + published.active_revision);
  await expect(guide.getByText("First steps")).toBeVisible();
  await expect(guide.getByText("Human checkpoints")).toBeVisible();
  await expect(
    guide.getByRole("link", { name: "Continue with Mika" }),
  ).toHaveAttribute("href", new RegExp("template=" + template.id));
  await page.screenshot({ path: info.outputPath("00-home-quick-start.png") });
  await guide
    .getByRole("link", { name: "Continue with Mika", exact: true })
    .click();
  await expect(
    page.getByRole("region", { name: "Requirement details" }),
  ).toBeVisible();
  const libraryURL = "/" + slug + "/settings?tab=workflow-orchestration";
  await page.goto("/" + slug + "/settings");
  await page
    .getByRole("link", { name: "Workflow management", exact: true })
    .click();
  await expect(page).toHaveURL(new RegExp("tab=workflow-orchestration"));
  const library = page.getByTestId("workflow-settings");
  const row = library.locator("article").filter({
    has: page.getByRole("heading", { name: newTitle, exact: true }),
  });
  await expect(row).toBeVisible();
  await row.getByText("Preview steps and deliverables").click();
  await page.screenshot({ path: info.outputPath("01-template-library.png") });
  await expect(row.getByText("First steps")).toBeVisible();
  await expect(row.getByText(/范围对照表/)).toBeVisible();
  await row.getByRole("button", { name: "Edit", exact: true }).last().click();
  let dialog = page.getByRole("dialog");
  await dialog.getByRole("button", { name: "Versions", exact: true }).click();
  await dialog
    .getByRole("button", {
      name: "Version " + first.active_revision,
      exact: true,
    })
    .click();
  await expect(page).toHaveURL(/workflowRevision=/);
  await page.reload();
  dialog = page.getByRole("dialog");
  await dialog.getByText(/Compare with current draft/).click();
  await page.screenshot({ path: info.outputPath("02-template-revisions.png") });
  await expect(
    dialog.getByRole("cell", { name: title, exact: true }),
  ).toBeVisible();
  await expect(
    dialog.getByRole("cell", { name: newTitle, exact: true }),
  ).toBeVisible();
  await dialog.getByRole("button", { name: "Restore", exact: true }).click();
  await page
    .getByRole("alertdialog")
    .getByRole("button", { name: "Keep draft and restore", exact: true })
    .click();
  await expect(
    dialog.getByRole("textbox", { name: "Workflow name" }),
  ).toHaveValue(title);
  await dialog.getByRole("button",{name:"Undo",exact:true}).click();
  await expect(dialog.getByRole("textbox",{name:"Workflow name"})).toHaveValue(newTitle);
  await dialog.getByRole("button",{name:"Redo",exact:true}).click();
  await expect(dialog.getByRole("textbox",{name:"Workflow name"})).toHaveValue(title);
  await dialog.getByRole("button", { name: "Save draft", exact: true }).click();
  await expect(dialog).toBeHidden();
  const restored = await json(path);
  expect(restored).toMatchObject({
    name: title,
    active_name: newTitle,
    active_revision: published.active_revision,
  });
  await expect(row.getByText("Unpublished changes")).toBeVisible();
  await row.getByRole("link", { name: "Use this template" }).click();
  await expect(page).toHaveURL(/quickStart=requirement/);
  const afterSelection = await json(path, "PATCH", {
    version: restored.version,
    name: title + " updated after selection",
  });
  const republished = await json(path + "/publish", "POST", {
    version: afterSelection.version,
  });
  expect(republished.active_revision).not.toBe(published.active_revision);
  const form = page.getByRole("region", { name: "Requirement details" });
  await form.getByRole("button", { name: "No project" }).click();
  await page.locator("[data-picker-item]").filter({ hasText: title }).click();
  await form.getByRole("textbox", { name: /Release version/ }).fill("V9.1");
  await form.getByTestId("requirement-module-toggle").click();
  await form.getByRole("textbox", { name: /Module directory/ }).fill("通讯录");
  await page.reload();
  await expect(
    form.getByRole("textbox", { name: /Release version/ }),
  ).toHaveValue("V9.1");
  await expect(form.getByTestId("requirement-module-toggle")).toContainText("通讯录");
  await form.getByTestId("requirement-module-toggle").click();
  await expect(
    form.getByRole("textbox", { name: /Module directory/ }),
  ).toHaveValue("通讯录");
  await form
    .getByRole("button", { name: new RegExp("Workflow: " + newTitle) })
    .click();
  await expect(
    page.getByRole("dialog").getByRole("textbox", { name: "Workflow name" }),
  ).toHaveValue(newTitle);
  dialog = page.getByRole("dialog");
  const editedName = newTitle + " · 临时验收";
  const nameField=dialog.getByRole("textbox",{name:"Workflow name",exact:true});
  await nameField.fill(editedName);
  await dialog.getByRole("button",{name:"Clear canvas",exact:true}).click();
  await dialog.getByRole("button",{name:"Replace canvas",exact:true}).click();
  await expect(dialog.locator(".react-flow__node")).toHaveCount(0);
  await dialog.getByRole("button",{name:"Undo",exact:true}).click();
  await expect(dialog.locator(".react-flow__node")).toHaveCount(1);
  await expect(nameField).toHaveValue(editedName);
  await dialog.getByRole("button",{name:"Redo",exact:true}).click();
  await expect(dialog.locator(".react-flow__node")).toHaveCount(0);
  await dialog.getByRole("button",{name:"Undo",exact:true}).click();
  await dialog.getByRole("button",{name:"Undo",exact:true}).click();
  await expect(nameField).toHaveValue(newTitle);
  await expect(dialog.locator(".react-flow__node")).toHaveCount(1);
  await page.screenshot({path:info.outputPath("02b-undo-restores-selected-template.png")});
  await dialog
    .getByRole("combobox", { name: "Node details" })
    .selectOption(node.id);
  await dialog.getByRole("button", { name: "Assignee", exact: true }).click();
  await page
    .locator("[data-picker-item]")
    .filter({ hasText: login.user.name })
    .first()
    .click();
  const attached = page.waitForResponse(
    (r) =>
      new URL(r.url()).pathname === base + "/references" &&
      r.request().method() === "POST",
  );
  await dialog
    .getByRole("button", { name: "Save and attach", exact: true })
    .click();
  const chosen = await (await attached).json();
  expect(chosen.source_template_revision).toBe(published.active_revision);
  await expect(dialog).toBeHidden();
  let firstSendReceipt:
    | { session: string | null; revision: number; files: string[] }
    | undefined;
  if (process.env.MULTICA_E2E_LIBRARY_CONTROLLED_RUNTIME) {
    const agents = await json("/api/agents");
    const mika = agents.find(
      (agent: { system_key?: string }) => agent.system_key === "mika",
    );
    expect(mika.runtime_id).toBe(
      process.env.MULTICA_E2E_LIBRARY_CONTROLLED_RUNTIME,
    );
    const composer = page.locator('[contenteditable="true"]').last();
    const goal =
      "Only discuss the address-book plan for V9.1. Do not create tasks.";
    await composer.fill(goal);
    await composer.evaluate((node) => {
      const clipboardData = new DataTransfer();
      clipboardData.items.add(
        new File(["Address book acceptance criteria"], "address-book.txt", {
          type: "text/plain",
        }),
      );
      node.dispatchEvent(
        new ClipboardEvent("paste", {
          clipboardData,
          bubbles: true,
          cancelable: true,
        }),
      );
    });
    await expect(
      page.getByText("address-book.txt", { exact: true }),
    ).toBeVisible();
    await page.getByRole("button", { name: "Send", exact: true }).click();
    await page.waitForURL(/\/chat\?session=/);
    const session = new URL(page.url()).searchParams.get("session");
    const firstMessage = (
      await json("/api/chat/sessions/" + session + "/messages")
    ).find((m: { role: string }) => m.role === "user");
    expect(firstMessage).toMatchObject({
      content: expect.stringContaining(goal),
      workflow_requirement_start: {
        project_id: projectID,
        module: "通讯录",
        version: "V9.1",
      },
      attachments: [expect.objectContaining({ filename: "address-book.txt" })],
    });
    expect(firstMessage.workflow_revision).toBeGreaterThan(0);
    firstSendReceipt = {
      session,
      revision: firstMessage.workflow_revision,
      files: firstMessage.attachments.map(
        (item: { filename: string }) => item.filename,
      ),
    };
  }

  await page.goto(
    libraryURL + "&workflowView=completed&sourceTemplate=" + template.id,
  );
  const completed = library.locator("li").filter({ hasText: title });
  await completed
    .getByRole("button", { name: "Save as template draft" })
    .click();
  const derive = page.getByRole("dialog");
  await derive
    .getByRole("textbox", { name: "Workflow name" })
    .fill("可复用通讯录检视 " + stamp);
  await derive
    .getByRole("checkbox", { name: "Include delivery and acceptance text" })
    .check();
  const create = page.waitForResponse(
    (r) =>
      new URL(r.url()).pathname === base + "/templates" &&
      r.request().method() === "POST",
  );
  await derive.getByRole("button", { name: "Save draft", exact: true }).click();
  const saved = await (await create).json();
  expect(saved).toMatchObject({
    published: false,
    graph: {
      nodes: [
        {
          title: node.title,
          assignee: null,
          description: "",
          deliverable: node.deliverable,
        },
      ],
    },
  });
  expect(saved.graph.nodes[0].issue_id).toBeUndefined();
  const reread = await json(base + "/references/" + reference.id);
  expect(reread.active_revision).toEqual(applied.active_revision);
  expect((await json(execution)).state).toBe("completed");
  await expect(
    completed.getByRole("link", { name: "Open saved draft" }),
  ).toBeVisible();
  // Installed clients may connect to an older API with no library capability.
  // Mask only the discovery response; old template editing still uses real HTTP.
  let unsupportedReads = 0;
  page.on("request", (req) => {
    if (new URL(req.url()).pathname === base + "/library") unsupportedReads++;
  });
  await page.route("**/api/seeyon/workflows/config", (route) =>
    route.fulfill({ json: { enabled: true } }),
  );
  await page.goto(libraryURL + "&workflowView=mine");
  await expect(
    library.getByRole("button", { name: "New template", exact: true }),
  ).toBeVisible();
  await expect(
    library.getByRole("link", { name: "Needs my action", exact: true }),
  ).toHaveCount(0);
  expect(unsupportedReads).toBe(0);
  await writeFile(
    info.outputPath("library-evidence.json"),
    JSON.stringify(
      {
        health,
        build,
        workspace: slug,
        template: template.id,
        revisions: [first.active_revision, published.active_revision],
        adoptedReference: reference.id,
        sourceRevision: reread.source_template_revision,
        sourceIssue: issueID,
        savedTemplate: saved.id,
        readback: {
          sourceExecution: "completed",
          publishedAfterRestoring: restored.active_revision,
          selectedForKickoff: chosen.source_template_revision,
          latestAfterSelection: republished.active_revision,
          firstSendReceipt,
          oldServerLibraryReads: unsupportedReads,
        },
      },
      null,
      2,
    ),
  );
});

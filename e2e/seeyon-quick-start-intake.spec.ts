import { expect, test, type Locator } from "@playwright/test";
import { writeFile } from "node:fs/promises";
import { TestApiClient } from "./fixtures";
import zhChat from "../packages/views/locales/zh-Hans/chat.json" with { type: "json" };

test.skip(
  process.env.MULTICA_RUN_QUICK_START_INTAKE !== "1",
  "Requires the isolated LDAP address-book workspace and a published template",
);
test.use({ locale: "zh-CN", channel: process.env.MULTICA_E2E_BROWSER_CHANNEL });

type Workspace = { id: string; slug: string };
type Template = {
  id: string;
  name: string;
  active_name?: string;
  active_revision: number;
  published: boolean;
  active_graph?: { nodes: unknown[] };
};

async function read<T>(api: TestApiClient, path: string): Promise<T> {
  const response = await api.request(path);
  expect(response.ok, `${path} returned ${response.status}`).toBe(true);
  return response.json();
}

async function fitsWidth(element: Locator) {
  await expect(element).toBeInViewport();
  expect(
    await element.evaluate((el) => {
      const box = el.getBoundingClientRect();
      return (
        box.left >= -1 &&
        box.right <= window.innerWidth + 1 &&
        el.scrollWidth <= el.clientWidth + 1
      );
    }),
  ).toBe(true);
}

test("中文快速开始在两个视口打开固定版本的模板，没有 Mika 时仍可直接建任务", async ({
  page,
  baseURL,
}, info) => {
  test.setTimeout(180_000);
  const expectedBuild = process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT;
  const username = process.env.MULTICA_E2E_LDAP_USERNAME;
  const password = process.env.MULTICA_E2E_LDAP_PASSWORD;
  expect(expectedBuild).toMatch(/^[a-f0-9]{40}$/);
  expect(username && password).toBeTruthy();
  for (const target of [baseURL!, process.env.NEXT_PUBLIC_API_URL!]) {
    const url = new URL(target);
    expect(["localhost", "127.0.0.1"]).toContain(url.hostname);
    expect(url.protocol).toBe("http:");
    expect(url.port).toBeTruthy();
  }
  for (const [path, values] of [
    ["/health", { commit: expectedBuild }],
    ["/build-info.json", { source_commit: expectedBuild }],
    ["/api/config", { auth_provider: "ldap" }],
  ] as const) {
    expect(await (await page.request.get(path)).json()).toMatchObject(values);
  }
  const api = new TestApiClient();
  await api.loginLDAP(username!, password!, { waitForRateLimit: true });
  const source = (await api.getWorkspaces()).find(
    (w) =>
      w.slug ===
      (process.env.MULTICA_E2E_LIBRARY_WORKSPACE ?? "addressbook-guided"),
  );
  expect(source).toBeDefined();
  const active = api.forkForWorkspace(source!.id, source!.slug);
  expect(await read(active, "/api/seeyon/workflows/config")).toMatchObject({
    enabled: true,
  });
  const mika = (
    await read<{ id: string; name: string; system_key: string; archived_at?: string }[]>(
      active,
      "/api/agents",
    )
  ).find((agent) => agent.system_key === "mika" && !agent.archived_at);
  expect(mika).toBeDefined();
  const templates = await read<Template[]>(
    active,
    "/api/seeyon/workflows/templates",
  );
  const template = templates
    .filter((t) => t.published && t.active_graph?.nodes.length)
    .sort(
      (a, b) => b.active_graph!.nodes.length - a.active_graph!.nodes.length,
    )[0];
  expect(template).toBeDefined();
  const name = template.active_name || template.name;
  const projectList = await read<{ projects: { title: string }[] }>(
    active,
    "/api/projects",
  );
  const project =
    projectList.projects.find((item) =>
      item.title.startsWith("通讯录工作流"),
    ) ?? projectList.projects[0];
  expect(project).toBeDefined();
  const legacy = `/chat?quickStart=requirement&template=${template.id}&revision=${template.active_revision}`;
  const sends: string[] = [];
  await page.route(
    /\/api\/chat\/sessions(?:\/[^/?]+\/messages)?(?:\?.*)?$/,
    async (route) => {
      if (route.request().method() === "POST") {
        sends.push(new URL(route.request().url()).pathname);
        return route.abort();
      }
      return route.continue();
    },
  );
  await page
    .context()
    .addCookies([{ name: "multica-locale", value: "zh-Hans", url: baseURL! }]);
  await page.goto("/login");
  async function signIn() {
    await page.locator("#ldap-username").fill(username!);
    await page.locator("#ldap-password").fill(password!);
    const login = page.waitForResponse(
      (r) =>
        new URL(r.url()).pathname === "/auth/ldap" &&
        r.request().method() === "POST",
    );
    await page.locator('button[form="ldap-login-form"]').click();
    return login;
  }
  let login = await signIn();
  if (login.status() === 429) {
    const seconds = Math.min(
      60,
      Math.max(1, Number((await login.allHeaders())["retry-after"]) || 60),
    );
    await new Promise((resolve) => setTimeout(resolve, seconds * 1000 + 150));
    login = await signIn();
  }
  expect(login.status()).toBe(200);
  await expect(page).not.toHaveURL(/\/login/);

  const quick = page.getByRole("button", { name: "快速开始", exact: true });
  const guide = page.getByRole("dialog", { name: "快速开始" });
  const form = page.getByRole("region", { name: "需求信息" });
  const composer = page.locator('[data-slot="chat-input-surface"]');
  const chatTitle = zhChat.empty_state.chat_with_named.replace("{{name}}", mika!.name);
  const placeholder = zhChat.input.placeholder_named.replace("{{name}}", mika!.name);
  async function expectNativeChat() {
    await expect(page.getByRole("heading", { name: chatTitle, exact: true })).toBeVisible();
    await expect(page.getByLabel(zhChat.conversation_starters.aria_label)).toBeVisible();
    await expect(composer.locator("[data-placeholder]").first()).toHaveAttribute("data-placeholder", placeholder);
    const box = await composer.boundingBox();
    expect(box).not.toBeNull();
    expect(Math.abs(page.viewportSize()!.height - box!.y - box!.height)).toBeLessThan(80);
  }
  await page.goto(`/${source!.slug}/chat?agent=${mika!.id}`);
  await expectNativeChat();
  await expect(form).toHaveCount(0);
  for (const [viewport, width, height] of [
    ["desktop", 1440, 960],
    ["narrow", 390, 844],
  ] as const) {
    await test.step(`${width}px，从已发布模板进入 Mika 并直接重开旧链接`, async () => {
      await page.setViewportSize({ width, height });
      await page.goto(`/${source!.slug}/issues`);
      await quick.click();
      await guide.getByRole("radio", { name: "用已发布模板" }).check();
      await guide
        .getByRole("combobox")
        .selectOption(`${template.id}:${template.active_revision}`);
      const next = guide.getByRole("link", { name: "继续到 Mika" });
      await expect(next).toHaveAttribute("href", `/${source!.slug}${legacy}`);
      await fitsWidth(guide);
      await expect(next).toBeInViewport();
      await page.screenshot({
        path: info.outputPath(`${viewport}-quick-start.png`),
        animations: "disabled",
      });
      await next.click();
      await expectNativeChat();
      const version = form.getByRole("textbox", { name: /版本号/ });
      await expect(version).toBeEditable();
      const attachment = form.getByTestId("workflow-attachment");
      await expect(attachment.getByRole("button").first()).toContainText(name);
      await expect(attachment.getByRole("button").first()).toContainText(
        `v${template.active_revision}`,
      );
      if (viewport === "desktop") {
        await form.getByRole("button", { name: "无项目" }).click();
        await page
          .locator("[data-picker-item]")
          .filter({ hasText: project.title })
          .first()
          .click();
      }
      await version.fill("V8.1");
      const toggle = form.getByTestId("requirement-module-toggle");
      const moduleField = form.getByRole("textbox", { name: "模块目录" });
      await toggle.click();
      await moduleField.fill("通讯录");
      await toggle.click();
      await expect(toggle).toContainText("通讯录");
      await page.goto(`/${source!.slug}${legacy}`);
      await expect(version).toHaveValue("V8.1");
      await expect(
        form.getByRole("button", { name: project.title, exact: true }),
      ).toBeVisible();
      await expect(toggle).toContainText("通讯录");
      await expect(attachment.getByRole("button").first()).toContainText(name);
      await expect(attachment).toContainText("尚未附加");
      await expect(attachment).toContainText(/待分配 [1-9]\d* 个节点/);
      await expect(attachment.getByRole("button", { name: "补齐并附加" })).toBeVisible();
      await fitsWidth(form);
      await expect(composer.getByRole("region", { name: "需求信息" })).toHaveCount(0);
      const panel = (await form.boundingBox())!;
      const welcome = (await page.getByRole("heading", { name: chatTitle, exact: true }).boundingBox())!;
      expect(welcome.y + welcome.height).toBeLessThanOrEqual(panel.y);
      const input = (await composer.boundingBox())!;
      const gap = input.y - (panel.y + panel.height);
      expect(gap).toBeGreaterThan(0);
      expect(gap).toBeLessThanOrEqual(16);
      expect(Math.abs(panel.x - input.x)).toBeLessThan(2);
      expect(Math.abs(panel.width - input.width)).toBeLessThan(2);
      await page.screenshot({
        path: info.outputPath(`${viewport}-requirement.png`),
        animations: "disabled",
      });
    });
  }

  const slug = `intake-no-mika-${Date.now().toString(36)}`;
  const created = await api.request("/api/workspaces", {
    method: "POST",
    body: JSON.stringify({ name: "无 Mika 验收", slug }),
  });
  expect(created.ok, `create workspace HTTP ${created.status}`).toBe(true);
  const workspace = (await created.json()) as Workspace;
  expect(workspace.slug).toBe(slug);
  const isolated = api.forkForWorkspace(workspace.id, workspace.slug);
  try {
    expect(
      (await read<{ system_key: string }[]>(isolated, "/api/agents")).some(
        (a) => a.system_key === "mika",
      ),
    ).toBe(false);
    expect(
      (
        await isolated.request("/api/seeyon/workflows/config", {
          method: "PATCH",
          body: JSON.stringify({ enabled: true }),
        })
      ).ok,
    ).toBe(true);
    await page.setViewportSize({ width: 1440, height: 960 });
    await page.goto(`/${slug}/issues`);
    await quick.click();
    const ordinary = { name: "创建任务", exact: true };
    const missing = "当前工作区还没有 Mika。";
    await expect(guide.getByText(missing, { exact: true })).toBeVisible();
    await expect(guide.getByRole("link", { name: "继续到 Mika" })).toHaveCount(
      0,
    );
    await page.screenshot({
      path: info.outputPath("no-mika-quick-start.png"),
      animations: "disabled",
    });
    await guide.getByRole("button", ordinary).click();
    const manual = page.getByRole("dialog", { name: "新建任务" });
    await expect(manual).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(manual).toBeHidden();
    await page.goto(`/${slug}/chat?quickStart=requirement`);
    await expect(page.getByText(missing, { exact: true })).toBeVisible();
    await expect(form).toHaveCount(0);
    await expect(page.getByRole("link", { name: "查看运行时" })).toBeVisible();
    await page.screenshot({
      path: info.outputPath("no-mika-direct-link.png"),
      animations: "disabled",
    });
    await page.getByRole("button", ordinary).click();
    await expect(manual).toBeVisible();
    const title = "通讯录 · 人工核对搜索范围";
    await manual.locator('[contenteditable="true"]').first().fill(title);
    const saved = page.waitForResponse(
      (r) =>
        new URL(r.url()).pathname === "/api/issues" &&
        r.request().method() === "POST",
    );
    await manual.getByRole("button", ordinary).click();
    const response = await saved;
    expect(response.ok()).toBe(true);
    const issue = await response.json();
    expect(await read(isolated, `/api/issues/${issue.id}`)).toMatchObject({
      title,
      workspace_id: workspace.id,
      assignee_id: null,
    });
    expect(sends).toEqual([]);
    const receipt = info.outputPath("intake-readback.json");
    await writeFile(
      receipt,
      JSON.stringify(
        {
          sha: expectedBuild,
          source: source!.slug,
          template: name,
          project: project.title,
          templateRevision: template.active_revision,
          viewports: [1440, 390],
          emptyWorkspace: slug,
          ordinaryIssue: issue.id,
          chatWrites: sends.length,
        },
        null,
        2,
      ),
    );
    await info.attach("intake-readback", {
      path: receipt,
      contentType: "application/json",
    });
  } finally {
    await isolated.deleteWorkspace();
  }
});

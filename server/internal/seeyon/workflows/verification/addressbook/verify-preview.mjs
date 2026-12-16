import assert from "node:assert/strict";
import fs from "node:fs/promises";
import path from "node:path";
import { chromium } from "playwright";

const inventory = process.argv[2];
if (!inventory)
  throw new Error("Usage: node verify-preview.mjs /private/path/workers.json");
const config = JSON.parse(await fs.readFile(inventory, "utf8"));
const origin = new URL(config.demo_origin);
if (
  !["localhost", "127.0.0.1"].includes(origin.hostname) ||
  origin.protocol !== "http:"
)
  throw new Error("A loopback demo is required");
const health = await fetch(new URL("/health", origin));
assert.equal(health.status, 200);
const release = await health.json();
assert.equal(release.workspaceId, config.workspace_id);
const chrome = process.env.MULTICA_TEST_CHROME_PATH;
const browser = await chromium.launch(
  chrome ? { executablePath: chrome } : { channel: "chrome" },
);
try {
  const page = await browser.newPage();
  const errors = [];
  page.on("pageerror", (err) => errors.push(err.message));
  await page.goto(
    new URL("/?department=engineering&q=" + encodeURIComponent("林"), origin)
      .href,
  );
  await page.getByRole("heading", { name: "通讯录" }).waitFor();
  assert.deepEqual(await page.locator("[data-person]").allTextContents(), [
    "林甲",
  ]);
  await page.getByRole("checkbox", { name: "包含下级部门" }).check();
  await page.getByRole("button", { name: "搜索" }).click();
  await page.getByText("林乙", { exact: true }).waitFor();
  assert.deepEqual(await page.locator("[data-person]").allTextContents(), [
    "林甲",
    "林乙",
  ]);
  assert.match(
    await page.locator("#search-scope").innerText(),
    /研发部.*包含下级部门/,
  );
  const output = path.join(path.dirname(inventory), "results", release.taskId);
  await fs.mkdir(output, { recursive: true });
  await page.screenshot({ path: path.join(output, "addressbook-search.png") });
  const denied = await page.goto(
    new URL("/?department=sales&q=" + encodeURIComponent("林"), origin).href,
  );
  assert.equal(denied.status(), 403);
  await page.getByRole("alert").waitFor();
  assert.equal(await page.locator("[data-person]").count(), 0);
  assert.deepEqual(errors, []);
  await fs.writeFile(
    path.join(output, "addressbook-browser.json"),
    JSON.stringify(
      {
        workspaceId: release.workspaceId,
        taskId: release.taskId,
        frontend: release.frontend,
        backend: release.backend,
        initial: ["林甲"],
        includingChildren: ["林甲", "林乙"],
        denied: denied.status(),
      },
      null,
      2,
    ),
  );
  console.log(
    "Browser verified actual deployed form, scope label, results, and denied access. " +
      output,
  );
} finally {
  await browser.close();
}

import { test, expect } from "@playwright/test";
import { TestApiClient } from "../../../../../e2e/fixtures";
import pg from "pg";

test("authenticated plaza and export form render through the real application route", async ({ page }) => {
  const api = new TestApiClient();
  const login = await api.login(`plaza-browser-${Date.now()}@example.test`, "Plaza browser test");
  const workspace = await api.ensureWorkspace("Plaza browser test", `plaza-${Date.now()}`);
  await api.markUserOnboarded();
  const token = api.getToken();
  if (!token) throw new Error("test login failed");
  await page.addInitScript((value) => {
    localStorage.setItem("multica_token", value);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, token);
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  try {
    await page.goto(`/${workspace.slug}/agents/plaza`);
    await expect(page.getByRole("heading", { name: "Agent Plaza", exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Publish my agent", exact: true })).toBeVisible();
    await expect.poll(async () => (await page.getByRole("alert").allTextContents()).filter((text) => text.trim())).toEqual([]);
    await page.screenshot({ path: `${test.info().outputDir}/plaza.png`, fullPage: true });
    await page.getByRole("button", { name: "Publish my agent", exact: true }).click();
    await expect(page.getByText("Source agent", { exact: true })).toBeVisible();
    await expect(page.getByText("Workspace directory on the selected machine", { exact: true })).toBeVisible();
    await page.screenshot({ path: `${test.info().outputDir}/publish.png`, fullPage: true });
    await page.getByRole("button", { name: "Back to plaza", exact: true }).click();
    // The catalog fixture exercises the browser install form without running a
    // real employee's agent or cloning any corporate repository.
    await page.route("**/api/seeyon/agents/", (route) => route.fulfill({
      status: 200, contentType: "application/json", body: JSON.stringify({ items: [{
        id: "a70388d9-8326-4e99-8a28-bd597584ba0c", owner_id: "4b4e9181-cb48-4334-8f73-36400caed2a9", author: "Example author",
        name: "Workspace expert", description: "Reusable engineering workflow", role: "backend", product_line: "v8",
        release_id: "0959e466-f551-4a2b-80ac-0a6794f773f1", version: 1, sha256: "a".repeat(64), file_count: 0,
        requirements: { product_line: "v8", compose_version: "2026.09.28.1", node_major: 18, platforms: ["darwin", "linux", "win32"], providers: ["codex", "claude"] },
        created_at: new Date().toISOString(), updated_at: new Date().toISOString(), can_manage: false,
      }] }),
    }));
    await page.reload();
    await page.getByRole("button", { name: "Install agent", exact: true }).click();
    await page.getByRole("combobox", { name: "Workspace installation", exact: true }).selectOption("new");
    await expect(page.getByRole("combobox", { name: "Workspace installation", exact: true })).toHaveValue("new");
    await page.getByRole("combobox", { name: "Workspace installation", exact: true }).selectOption("existing");
    await expect(page.getByRole("combobox", { name: "Workspace installation", exact: true })).toHaveValue("existing");
    await page.getByLabel("GitLab token", { exact: true }).fill("fixture-secret-not-a-real-token");
    expect(await page.locator("body").innerText()).not.toContain("fixture-secret-not-a-real-token");
    await page.screenshot({ path: `${test.info().outputDir}/install.png`, fullPage: true });
    expect(errors).toEqual([]);
  } finally {
    await api.cleanup();
    const response = await fetch(`${process.env.NEXT_PUBLIC_API_URL}/api/workspaces/${workspace.id}`, {
      method: "DELETE",
      headers: { Authorization: `Bearer ${token}`, "X-Workspace-ID": workspace.id },
    });
    expect(response.ok).toBeTruthy();
    const db = new pg.Client(process.env.DATABASE_URL);
    await db.connect();
    try {
      await db.query('DELETE FROM "user" WHERE id=$1 AND NOT EXISTS(SELECT 1 FROM member WHERE user_id=$1)', [login.user.id]);
    } finally { await db.end(); }
  }
});

import { test, expect } from "@playwright/test";
import { loginAsDefault, waitForPageText } from "./helpers";

// Personal-variables E2E: the settings surface lists the caller's variables
// with a hint only and a revoke action. Everything is network-mocked like the
// other settings specs so it runs against a bare stack.

test.describe("My variables settings", () => {
  test("saving lists a variable with a hint only and revoke removes it", async ({
    page,
  }) => {
    const workspaceSlug = await loginAsDefault(page);

    let saved: { name: string; hint: string; status: string } | null = null;

    await page.route("**/api/me/variables", async (route) => {
      if (route.request().method() === "GET") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({ variables: saved ? [saved] : [] }),
        });
        return;
      }
      // PUT save: answer with the write-only view (hint, never the secret).
      saved = { name: "GITLAB_TOKEN", hint: "…4242", status: "active" };
      await route.fulfill({
        status: 201,
        contentType: "application/json",
        body: JSON.stringify(saved),
      });
    });
    await page.route("**/api/me/variables/*", (route) => {
      saved = null;
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ status: "revoked" }),
      });
    });

    await page.goto(`/${workspaceSlug}/settings?tab=variables`, {
      waitUntil: "domcontentloaded",
    });
    await waitForPageText(page, "My variables");

    // Initially empty.
    await expect(page.getByText("No variables yet.")).toBeVisible();

    await page.locator("#variable-name").fill("gitlab_token");
    // The name field uppercases as you type.
    await expect(page.locator("#variable-name")).toHaveValue("GITLAB_TOKEN");
    await page.locator("#variable-value").fill("glpat-e2e-secret-4242");
    await page.getByRole("button", { name: "Save variable" }).click();

    // The list refreshes to the write-only view: name + hint, NEVER the value.
    await expect(page.getByText("GITLAB_TOKEN").first()).toBeVisible({ timeout: 5000 });
    await expect(page.getByText("…4242")).toBeVisible();
    const body = await page.locator("body").innerText();
    expect(body).not.toContain("glpat-e2e-secret-4242");

    // Revoke removes it again.
    await page.getByRole("button", { name: /Revoke variable GITLAB_TOKEN/ }).click();
    await page.getByRole("button", { name: "Revoke", exact: true }).click();
    await expect(page.getByText("No variables yet.")).toBeVisible({ timeout: 5000 });
  });
});

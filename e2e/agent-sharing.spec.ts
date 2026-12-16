import { test, expect } from "@playwright/test";
import { createTestApi, loginAsDefault } from "./helpers";

// Cross-workspace duplicate: the publisher's member/team grants name users of
// the publisher workspace, so the copy must not carry them; the source's
// per-skill enable state must survive the copy. Network-mocked like the other
// settings specs so it runs against a bare stack.

const SOURCE_ID = "11111111-1111-4111-8111-111111111111";
const SOURCE_SKILL_ID = "22222222-2222-4222-8222-222222222222";
const CREATED_ID = "33333333-3333-4333-8333-333333333333";

function sourceAgent() {
  return {
    id: SOURCE_ID,
    workspace_id: "44444444-4444-4444-8444-444444444444",
    workspace_name: "Publisher workspace",
    name: "Shared reviewer",
    description: "Reviews changes",
    instructions: "Review the change.",
    avatar_url: null,
    runtime_id: "55555555-5555-4555-8555-555555555555",
    runtime_mode: "local",
    runtime_config: {},
    custom_args: [],
    has_custom_env: false,
    custom_env_key_count: 0,
    mcp_config: null,
    mcp_config_redacted: false,
    model: "",
    thinking_level: "",
    service_tier: "",
    visibility: "private",
    permission_mode: "public_to",
    invocation_targets: [{ target_type: "member", target_id: "member-1" }],
    status: "idle",
    max_concurrent_tasks: 1,
    owner_id: "user-1",
    skills: [
      { id: SOURCE_SKILL_ID, name: "Review", description: "", enabled: false },
    ],
    conversation_starters: [],
    disabled_runtime_skills: [],
    created_at: "2026-10-01T00:00:00Z",
    updated_at: "2026-10-01T00:00:00Z",
    archived_at: null,
    archived_by: null,
  };
}

test.describe("cross-workspace duplicate", () => {
  let api: Awaited<ReturnType<typeof createTestApi>>;
  let slug: string;

  test.beforeEach(async ({ page }) => {
    api = await createTestApi();
    slug = await loginAsDefault(page);
  });

  test.afterEach(async () => {
    await api.cleanup();
  });

  test("resets foreign grants and keeps disabled skills", async ({ page }) => {
    let createBody: Record<string, unknown> | null = null;

    await page.route(/\/api\/agents(\?.*)?$/, async (route) => {
      if (route.request().method() === "GET") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify([sourceAgent()]),
        });
        return;
      }
      if (route.request().method() === "POST") {
        createBody = JSON.parse(route.request().postData() ?? "{}");
        await route.fulfill({
          status: 201,
          contentType: "application/json",
          body: JSON.stringify({
            ...sourceAgent(),
            id: CREATED_ID,
            workspace_id: "66666666-6666-4666-8666-666666666666",
            workspace_name: undefined,
            permission_mode: "private",
            invocation_targets: [],
            skills: [
              { id: "77777777-7777-4777-8777-777777777777", name: "Review", description: "", enabled: false },
            ],
          }),
        });
        return;
      }
      await route.continue();
    });
    await page.route(/\/api\/runtimes(\?.*)?$/, (route) =>
      route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify([
          {
            id: "55555555-5555-4555-8555-555555555555",
            workspace_id: "66666666-6666-4666-8666-666666666666",
            name: "Runtime",
            provider: "codex",
            status: "online",
            owner_id: "user-1",
            visibility: "public",
          },
        ]),
      }),
    );
    await page.route(/\/api\/skills(\?.*)?$/, (route) =>
      route.fulfill({ status: 200, contentType: "application/json", body: "[]" }),
    );
    await page.route(/\/api\/agents\/[^/]+$/, (route) =>
      route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ ...sourceAgent(), id: CREATED_ID }),
      }),
    );

    await page.goto(`/${slug}/agents/new/manual?duplicate=${SOURCE_ID}`, {
      waitUntil: "domcontentloaded",
    });

    await expect(
      page.getByText(/Those grants can't be copied/i),
    ).toBeVisible();

    await page.getByRole("button", { name: "Create agent", exact: true }).click();
    await expect.poll(() => createBody, { timeout: 10000 }).not.toBeNull();

    expect(createBody).toMatchObject({
      permission_mode: "private",
      invocation_targets: [],
      skill_ids: [SOURCE_SKILL_ID],
      disabled_skill_ids: [SOURCE_SKILL_ID],
    });
  });
});

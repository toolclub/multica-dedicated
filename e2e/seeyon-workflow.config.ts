import "./env";
import { defineConfig } from "@playwright/test";

// This dedicated verification entry point must never report a green run made
// only of skipped LDAP/runtime scenarios. The ordinary suite remains opt-in.
for (const key of [
  "MULTICA_E2E_LDAP_USERNAME", "MULTICA_E2E_LDAP_PASSWORD",
  "MULTICA_E2E_BOB_PASSWORD", "MULTICA_E2E_RUNTIME_DIR",
  "DATABASE_URL", "NEXT_PUBLIC_API_URL", "PLAYWRIGHT_BASE_URL",
]) {
  if (!process.env[key]) throw new Error(`Workflow verification requires ${key}`);
}
process.env.MULTICA_E2E_REQUIRE_WORKFLOW = "1";

export default defineConfig({
  testDir: ".",
  testMatch: ["seeyon-workflow-orchestration.spec.ts", "seeyon-workflow-reliability.spec.ts"],
  workers: 1,
  retries: 0,
  timeout: 240_000,
  outputDir: process.env.MULTICA_E2E_OUTPUT_DIR ?? "../test-results/seeyon-workflows",
  use: {
    baseURL: process.env.PLAYWRIGHT_BASE_URL,
    headless: true,
    locale: "en-US",
    screenshot: "only-on-failure",
    actionTimeout: 15_000,
  },
  projects: [{ name: "chromium", use: {
    browserName: "chromium", channel: process.env.MULTICA_E2E_BROWSER_CHANNEL,
  } }],
});

import "./env";
import { defineConfig } from "@playwright/test";

// The running fifteen-node fixture is owned by the explicit verification run.
// This suite never starts an installed model CLI or an employee runtime.
for (const key of [
  "MULTICA_ULTIMATE_MANIFEST", "MULTICA_E2E_LDAP_PASSWORD",
  "MULTICA_E2E_BOB_PASSWORD", "NEXT_PUBLIC_API_URL", "PLAYWRIGHT_BASE_URL",
]) {
  if (!process.env[key]) throw new Error(`Ultimate workflow verification requires ${key}`);
}
for (const key of ["NEXT_PUBLIC_API_URL", "PLAYWRIGHT_BASE_URL"]) {
  if (!["localhost", "127.0.0.1", "[::1]"].includes(new URL(process.env[key]!).hostname)) {
    throw new Error("Ultimate workflow verification only operates on the local test deployment");
  }
}
process.env.MULTICA_RUN_ULTIMATE_UI = "1";

export default defineConfig({
  testDir: ".",
  testMatch: "seeyon-workflow-ultimate.spec.ts",
  workers: 1,
  retries: 0,
  timeout: 240_000,
  outputDir: process.env.MULTICA_E2E_OUTPUT_DIR ?? "../test-results/seeyon-workflow-ultimate",
  use: {
    baseURL: process.env.PLAYWRIGHT_BASE_URL,
    headless: true,
    locale: "en-US",
    viewport: { width: 1720, height: 1080 },
    screenshot: "only-on-failure",
    actionTimeout: 15_000,
  },
  projects: [{ name: "chromium", use: {
    browserName: "chromium", channel: process.env.MULTICA_E2E_BROWSER_CHANNEL,
  } }],
});

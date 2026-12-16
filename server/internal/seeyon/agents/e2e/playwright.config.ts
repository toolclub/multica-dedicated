import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: ".",
  testMatch: "*.spec.ts",
  timeout: 90000,
  workers: 1,
  retries: 0,
  outputDir: process.env.PLAZA_TEST_OUTPUT || "/tmp/multica-plaza-browser",
  use: {
    baseURL: process.env.FRONTEND_ORIGIN,
    headless: true,
    channel: process.env.PLAYWRIGHT_CHANNEL || undefined,
    viewport: { width: 1440, height: 1024 },
    locale: "en-US",
    actionTimeout: 15000,
  },
});

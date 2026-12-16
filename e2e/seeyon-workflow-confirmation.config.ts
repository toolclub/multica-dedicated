import { defineConfig } from "@playwright/test";
for (const key of ["MULTICA_CONFIRMATION_FIXTURE", "DATABASE_URL", "NEXT_PUBLIC_API_URL", "PLAYWRIGHT_BASE_URL"]) {
  if (!process.env[key]) throw new Error(`Confirmation verification requires ${key}`);
}
for (const key of ["NEXT_PUBLIC_API_URL", "PLAYWRIGHT_BASE_URL"]) {
  if (new URL(process.env[key]!).hostname !== "localhost") throw new Error("Local Docker only");
}
export default defineConfig({
  testDir: ".", testMatch: "seeyon-workflow-confirmation.spec.ts", workers: 1, retries: 0,
  timeout: 300_000, outputDir: `${process.env.MULTICA_CONFIRMATION_FIXTURE}/results`,
  use: { baseURL: process.env.PLAYWRIGHT_BASE_URL, headless: true, channel: process.env.MULTICA_E2E_BROWSER_CHANNEL, locale: "en-US", viewport: {width:1600,height:1000}, screenshot:"only-on-failure", actionTimeout:20000 },
});

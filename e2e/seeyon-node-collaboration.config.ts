import { defineConfig } from "@playwright/test";
import { homedir } from "node:os";

if (process.env.MULTICA_RUN_NODE_COLLABORATION_E2E !== "1") throw new Error("Set MULTICA_RUN_NODE_COLLABORATION_E2E=1 for the isolated Docker fixture");
for (const key of ["NEXT_PUBLIC_API_URL", "PLAYWRIGHT_BASE_URL"]) {
  const target=new URL(process.env[key] ?? "http://invalid");
  if (target.protocol !== "http:" || !["localhost","127.0.0.1"].includes(target.hostname) || !target.port) throw new Error(`${key} must point to an explicit local Docker loopback port`);
}
if (!process.env.MULTICA_NODE_COLLAB_EXPECTED_COMMIT) throw new Error("Set MULTICA_NODE_COLLAB_EXPECTED_COMMIT to the exact deployed product SHA");
const output = process.env.MULTICA_NODE_COLLAB_OUTPUT_DIR ?? `${homedir()}/.multica/dev/deployments/workflow-recovery-20261112/results`;
export default defineConfig({
  testDir: ".", testMatch: ["seeyon-node-collaboration.spec.ts", "seeyon-addressbook-progress.spec.ts", "seeyon-addressbook-multi.spec.ts"], workers: 1, retries: 0, maxFailures: 1,
  timeout: 240000, outputDir: output,
  expect: { timeout: 30000 },
  use: { baseURL: process.env.PLAYWRIGHT_BASE_URL, headless: true, channel: process.env.MULTICA_E2E_BROWSER_CHANNEL, locale: process.env.MULTICA_NODE_COLLAB_LOCALE ?? "en-US", viewport: { width: 1600, height: 1000 }, screenshot: "only-on-failure", actionTimeout: 20000 },
});

import { defineConfig } from "@playwright/test";
import confirmation from "./seeyon-workflow-confirmation.config";

export default defineConfig({
  ...confirmation,
  testMatch: "seeyon-workflow-supplemental.spec.ts",
  outputDir: `${process.env.MULTICA_CONFIRMATION_FIXTURE}/supplemental-results`,
});

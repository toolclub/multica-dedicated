// @vitest-environment node
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

describe("bundle-cli build prerequisite", () => {
  it("fails without Go even when a previous compiled CLI exists", () => {
    const script = fileURLToPath(new URL("./bundle-cli.mjs", import.meta.url));
    const result = spawnSync(process.execPath, [script], {
      env: { ...process.env, PATH: "" },
      encoding: "utf8",
    });
    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain("Go is required");
  });
});

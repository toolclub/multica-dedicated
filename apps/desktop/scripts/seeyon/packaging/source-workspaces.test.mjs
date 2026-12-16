// @vitest-environment node
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, expect, it } from "vitest";
import { assertBundledWorkspaces, sourceWorkspaceDependencies } from "./source-workspaces.mjs";

const roots = [];
afterEach(() => { for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true }); });
function fixture() {
  const root = mkdtempSync(join(tmpdir(), "multica-bundle-"));
  roots.push(root);
  writeFileSync(join(root, "package.json"), JSON.stringify({ dependencies: {
    "@multica/core": "workspace:*", "@multica/views": "workspace:*", electron: "39.8.7",
  }, optionalDependencies: { "@multica/extension": "workspace:*" } }));
  for (const process of ["main", "preload"]) {
    mkdirSync(join(root, "out", process), { recursive: true });
    writeFileSync(join(root, "out", process, "index.js"), 'require("electron");');
  }
  return root;
}

it("bundles source workspaces while retaining external runtime dependencies", () => {
  const root = fixture();
  expect(sourceWorkspaceDependencies(root)).toEqual(["@multica/core", "@multica/views", "@multica/extension"]);
  expect(assertBundledWorkspaces(root)).toHaveLength(2);
});

it.each([
  ["main", 'require("@multica/core/seeyon/agentapps/catalog");'],
  ["preload", 'require("@multica/extension");'],
  ["main", '__require("@multica/core/seeyon/agentapps/catalog");'],
  ["main", 'import("@multica/core");'],
  ["preload", 'import "@multica/views";'],
  ["main", 'export { policy } from "@multica/core/seeyon/agentapps/catalog";'],
])("rejects raw workspace dependencies in %s before packaging", (process, code) => {
  const root = fixture();
  writeFileSync(join(root, "out", process, "index.js"), code);
  expect(() => assertBundledWorkspaces(root)).toThrow("Unbundled source workspace dependency");
});

it("rejects missing preload output", () => {
  const root = fixture();
  rmSync(join(root, "out", "preload", "index.js"));
  expect(() => assertBundledWorkspaces(root)).toThrow("Missing preload JavaScript bundle");
});

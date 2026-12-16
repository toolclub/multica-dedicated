// @vitest-environment node
import { mkdir, mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { resolveDocsRoot } from "./docs-static";

// The export is copied to the image root, but the standalone server runs with
// cwd set to the app directory (e.g. /app/apps/web). Getting this wrong made
// every docs URL 404 with the handler's own "Not found".
describe("resolveDocsRoot", () => {
  it("prefers an explicit DOCS_STATIC_DIR", () => {
    expect(resolveDocsRoot("/anything", "/srv/docs-static")).toBe("/srv/docs-static");
  });

  it("finds docs-static next to cwd", async () => {
    const root = await mkdtemp(join(tmpdir(), "docs-root-"));
    await mkdir(join(root, "docs-static"));
    expect(resolveDocsRoot(root, undefined)).toBe(join(root, "docs-static"));
    await rm(root, { recursive: true, force: true });
  });

  it("walks up when the server runs from the app directory", async () => {
    const root = await mkdtemp(join(tmpdir(), "docs-root-"));
    await mkdir(join(root, "docs-static"));
    const appDir = join(root, "apps", "web");
    await mkdir(appDir, { recursive: true });
    expect(resolveDocsRoot(appDir, undefined)).toBe(join(root, "docs-static"));
    await rm(root, { recursive: true, force: true });
  });

  it("falls back to cwd/docs-static when nothing exists", () => {
    expect(resolveDocsRoot("/nonexistent/a/b", undefined)).toBe(
      "/nonexistent/a/b/docs-static",
    );
  });
});

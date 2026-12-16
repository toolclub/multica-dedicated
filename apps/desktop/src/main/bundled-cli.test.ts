// @vitest-environment node
import { afterEach, describe, expect, it } from "vitest";
import { mkdtemp, mkdir, writeFile, chmod, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { resolveBundledCli } from "./bundled-cli";

const directories: string[] = [];

afterEach(async () => {
  await Promise.all(directories.splice(0).map((path) => rm(path, { recursive: true, force: true })));
});

describe("managed bundled CLI", () => {
  it("does not resolve an ambient CLI when the bundled executable is missing", async () => {
    const root = await mkdtemp(join(tmpdir(), "multica-bundled-cli-"));
    directories.push(root);
    await mkdir(join(root, "path"));
    await writeFile(join(root, "path", "multica"), "ambient CLI must not be executed");
    await expect(resolveBundledCli(join(root, "missing"))).resolves.toBeNull();
  });

  it.skipIf(process.platform === "win32")("accepts the explicit bundled binary and rejects unusable version output", async () => {
    const root = await mkdtemp(join(tmpdir(), "multica-bundled-cli-"));
    directories.push(root);
    const path = join(root, "multica");
    await writeFile(path, '#!/bin/sh\nprintf \'{"version":"ldap-test"}\\n\'\n');
    await chmod(path, 0o755);
    await expect(resolveBundledCli(path)).resolves.toEqual({ path, version: "ldap-test" });
    await writeFile(path, '#!/bin/sh\nprintf \'{"version":null}\\n\'\n');
    await expect(resolveBundledCli(path)).resolves.toBeNull();
  });
});

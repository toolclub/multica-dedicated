// @vitest-environment node
import { execFile } from "node:child_process";
import { createServer, type Server } from "node:http";
import { mkdtemp, mkdir, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const execFileAsync = promisify(execFile);

// The staging step shells out to macOS's ditto, so the staging flow only runs on
// macOS. The pure helpers are covered on every platform by
// mac-payload-update.test.ts.
const itMac = process.platform === "darwin" ? it : it.skip;

const ctx = vi.hoisted(() => ({
  handlers: new Map<string, (...args: unknown[]) => unknown>(),
  quit: vi.fn(),
  relaunch: vi.fn(),
  exit: vi.fn(),
  spawnHelper: vi.fn(),
  // app.getPath(name) values the flow reads: userData, temp and logs.
  paths: {} as Record<string, string>,
  appPath: "",
  currentVersion: "",
  // Forces the download directory delete to fail the way macOS does when
  // Finder or Spotlight re-create entries mid-remove.
  failWorkDirCleanup: false,
}));

// Only the download's own work directory is intercepted; staging lives outside
// multica-mac-update-*.
vi.mock("node:fs/promises", async (importOriginal) => {
  const actual = await importOriginal<typeof import("node:fs/promises")>();
  return {
    ...actual,
    rm: async (
      path: Parameters<typeof actual.rm>[0],
      options?: Parameters<typeof actual.rm>[1],
    ) => {
      const target = String(path);
      if (ctx.failWorkDirCleanup && target.includes("multica-mac-update-")) {
        const error = new Error(
          `ENOTEMPTY: directory not empty, rmdir '${target}'`,
        ) as NodeJS.ErrnoException;
        error.code = "ENOTEMPTY";
        throw error;
      }
      return actual.rm(path, options);
    },
  };
});

vi.mock("electron", () => ({
  app: {
    getAppPath: () => ctx.appPath,
    getVersion: () => ctx.currentVersion,
    getPath: (name: string) => ctx.paths[name] ?? "",
    relaunch: ctx.relaunch,
    exit: ctx.exit,
    quit: ctx.quit,
  },
  ipcMain: {
    handle: (name: string, handler: (...args: unknown[]) => unknown) => {
      ctx.handlers.set(name, handler);
    },
  },
  net: {
    // Node's global fetch is what Electron's net.fetch behaves like in tests;
    // in production this is Chromium's network stack (proxy-aware).
    fetch: (url: string) => globalThis.fetch(url),
  },
}));

import { net } from "electron";
import { macPayloadMetadataUrl, setupMacPayloadUpdater } from "./mac-payload-flow";
import { setMacPayloadFetch, sha256File, type MacPayloadMetadata } from "./mac-payload-update";

// Wire the fetch to the same stub the main process uses in production; without
// this, the updater correctly refuses to fetch anything.
setMacPayloadFetch(net.fetch);

const NEW_VERSION = "0.4.44-ldap.20260924.14";

interface Harness {
  server: Server;
  feedBaseUrl: string;
  installedBundleDir: string;
  installedResourcesDir: string;
  currentVersion: string;
  stagingBasePath: string;
  zipName: string;
  metadata: MacPayloadMetadata;
}

async function buildHarness(options: { withChecksumMismatch?: boolean } = {}): Promise<Harness> {
  const root = await mkdtemp(join(tmpdir(), "mac-payload-flow-"));
  const installedBundleDir = join(root, "installed", "Multica.app");
  const installedResourcesDir = join(installedBundleDir, "Contents", "Resources");
  await mkdir(installedResourcesDir, { recursive: true });
  await writeFile(join(installedResourcesDir, "app.asar"), "old payload");

  // Build a payload that looks like the published macOS zip.
  const payloadRoot = join(root, "payload");
  const payloadContents = join(payloadRoot, "Multica.app", "Contents");
  const payloadResources = join(payloadContents, "Resources");
  await mkdir(payloadResources, { recursive: true });
  await writeFile(join(payloadContents, "Info.plist"), "<plist/>");
  await writeFile(join(payloadResources, "app.asar"), "new payload");
  const zipName = `multica-desktop-${NEW_VERSION}-mac-arm64.zip`;
  const zipPath = join(root, zipName);
  await execFileAsync("/usr/bin/ditto", ["-c", "-k", payloadRoot, zipPath]);

  const digest = await sha256File(zipPath);
  const metadata: MacPayloadMetadata = {
    version: NEW_VERSION,
    platform: "darwin",
    arch: process.arch,
    electronVersion: "test-electron",
    payload: {
      file: zipName,
      sha256: options.withChecksumMismatch ? "0".repeat(64) : digest,
      size: 1234,
    },
  };

  const server = createServer(async (req, res) => {
    if (req.url === macPayloadMetadataUrl("", process.arch)) {
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify(metadata));
      return;
    }
    if (req.url === `/${zipName}`) {
      res.end(await readFile(zipPath));
      return;
    }
    res.statusCode = 404;
    res.end("not found");
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  const port = typeof address === "object" && address ? address.port : 0;

  return {
    server,
    feedBaseUrl: `http://127.0.0.1:${port}`,
    installedBundleDir,
    installedResourcesDir,
    currentVersion: "0.4.44-ldap.20260924.13",
    stagingBasePath: join(root, "pending-update"),
    zipName,
    metadata,
  };
}

async function startUpdater(harness: Harness): Promise<void> {
  const userData = await mkdtemp(join(tmpdir(), "mac-payload-prefs-"));
  ctx.paths = {
    userData,
    temp: await mkdtemp(join(tmpdir(), "mac-payload-temp-")),
    logs: await mkdtemp(join(tmpdir(), "mac-payload-logs-")),
  };
  ctx.appPath = join(harness.installedResourcesDir, "app.asar");
  ctx.currentVersion = harness.currentVersion;

  setupMacPayloadUpdater({
    getMainWindow: () => null,
    feedBaseUrl: harness.feedBaseUrl,
    preferencesFilePath: join(userData, "updater.json"),
    electronVersion: "test-electron",
    stagingBasePath: harness.stagingBasePath,
    spawnHelper: ctx.spawnHelper,
    quitApp: ctx.quit,
    requireUpdateSignature: false,
  });
}

function handler(name: string): (...args: unknown[]) => unknown {
  const found = ctx.handlers.get(name);
  if (!found) throw new Error(`no ${name} handler registered`);
  return found;
}

describe("macOS whole-bundle update flow", () => {
  let harness: Harness | null = null;

  beforeEach(() => {
    ctx.handlers.clear();
    ctx.quit.mockClear();
    ctx.spawnHelper.mockClear();
    ctx.failWorkDirCleanup = false;
  });

  afterEach(async () => {
    if (harness) await new Promise<void>((resolve) => harness!.server.close(() => resolve()));
    harness = null;
  });

  itMac("stages the verified payload without touching the running app", async () => {
    harness = await buildHarness();
    await startUpdater(harness);

    // A check only reports availability; nothing is downloaded or replaced.
    const check = (await handler("updater:check")({})) as Record<string, unknown>;
    expect(check).toMatchObject({
      ok: true,
      available: true,
      currentVersion: harness.currentVersion,
      latestVersion: NEW_VERSION,
    });
    expect(await readFile(join(harness.installedResourcesDir, "app.asar"), "utf8")).toBe(
      "old payload",
    );

    const download = (await handler("updater:download")({})) as Record<string, unknown>;
    expect(download).toMatchObject({ ok: true, available: true, version: NEW_VERSION });

    // The running app is still the old payload; the new one is only staged.
    expect(await readFile(join(harness.installedResourcesDir, "app.asar"), "utf8")).toBe(
      "old payload",
    );
    expect(
      await readFile(
        join(harness.stagingBasePath, NEW_VERSION, "Multica.app", "Contents", "Resources", "app.asar"),
        "utf8",
      ),
    ).toBe("new payload");

    // Install hands the staged bundle to the helper and quits.
    const install = (await handler("updater:install")({})) as Record<string, unknown>;
    expect(install).toMatchObject({ ok: true, version: NEW_VERSION });
    expect(ctx.quit).toHaveBeenCalledTimes(1);
    expect(ctx.spawnHelper).toHaveBeenCalledTimes(1);

    const scriptPath = ctx.spawnHelper.mock.calls[0][0] as string;
    const script = await readFile(scriptPath, "utf8");
    expect(script).toContain(join(harness.stagingBasePath, NEW_VERSION));
    expect(script).toContain(join(harness.stagingBasePath, NEW_VERSION, "Multica.app"));
    expect(script).toContain(harness.installedBundleDir);
    expect(script).toContain(NEW_VERSION);
  });

  itMac("refuses to install when nothing was downloaded", async () => {
    harness = await buildHarness();
    await startUpdater(harness);

    const install = (await handler("updater:install")({})) as Record<string, unknown>;
    expect(install.ok).toBe(false);
    expect(ctx.quit).not.toHaveBeenCalled();
    expect(ctx.spawnHelper).not.toHaveBeenCalled();
  });

  itMac("leaves the app untouched when the digest does not match", async () => {
    harness = await buildHarness({ withChecksumMismatch: true });
    await startUpdater(harness);

    const result = (await handler("updater:download")({})) as { ok: boolean; error?: string };
    expect(result.ok).toBe(false);
    expect(result.error).toContain("checksum mismatch");
    expect(await readFile(join(harness.installedResourcesDir, "app.asar"), "utf8")).toBe(
      "old payload",
    );
  });

  itMac("keeps a staged update when the download directory cannot be removed", async () => {
    harness = await buildHarness();
    await startUpdater(harness);

    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    ctx.failWorkDirCleanup = true;
    try {
      const result = (await handler("updater:download")({})) as { ok: boolean };
      // The cleanup is best-effort, so it cannot mask a staged payload.
      expect(result).toMatchObject({ ok: true });
      expect(
        await readFile(
          join(harness.stagingBasePath, NEW_VERSION, "Multica.app", "Contents", "Resources", "app.asar"),
          "utf8",
        ),
      ).toBe("new payload");
      expect(warn).toHaveBeenCalled();
    } finally {
      ctx.failWorkDirCleanup = false;
      warn.mockRestore();
    }
  });
});

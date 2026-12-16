// @vitest-environment node
import { execFile } from "node:child_process";
import { mkdtemp, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { promisify } from "node:util";
import { generateKeyPairSync, sign } from "node:crypto";
import { describe, expect, it } from "vitest";

import {
  buildUpdateHelperScript,
  parseUpdateStartupRequest,
  reconcileUpdateStatus,
  verifyMacPayloadMetadataSignature,
  downloadToFile,
  setMacPayloadFetch,
  isNewerLdapVersion,
  macPayloadDecision,
  parseLdapVersion,
  parseMacPayloadMetadata,
  resolveAppBundlePath,
  sha256File,
  stageAppBundle,
  type MacPayloadMetadata,
} from "./mac-payload-update";

const execFileAsync = promisify(execFile);

// The staging step shells out to macOS's ditto.
const itMac = process.platform === "darwin" ? it : it.skip;

function metadata(overrides: Partial<MacPayloadMetadata> = {}): MacPayloadMetadata {
  return {
    version: "0.4.44-ldap.20260924.14",
    platform: "darwin",
    arch: "arm64",
    electronVersion: "39.8.7",
    payload: {
      file: "multica-desktop-0.4.44-ldap.20260924.14-mac-arm64.zip",
      sha256: "a".repeat(64),
      size: 10,
    },
    ...overrides,
  };
}

describe("parseLdapVersion", () => {
  it("accepts upstream and LDAP shapes and rejects everything else", () => {
    expect(parseLdapVersion("0.4.44")).toMatchObject({ major: 0, minor: 4, patch: 44, ldap: false });
    expect(parseLdapVersion("v0.4.44-ldap.20260921.2")).toMatchObject({
      ldap: true,
      date: 20260921,
      seq: 2,
    });
    for (const rejected of [
      "",
      "0.4",
      "0.4.44.1",
      "0.4.44-235-gabcdef0",
      "0.4.44-rc.1",
      "0.4.44-ldap.20260921",
      "0.4.44-ldap.20260921.01",
      "0.4.44-ldap.20261321.1",
    ]) {
      expect(parseLdapVersion(rejected), rejected).toBeNull();
    }
  });
});

describe("isNewerLdapVersion", () => {
  it("orders same-triple batches by date then sequence", () => {
    expect(isNewerLdapVersion("0.4.44-ldap.20260921.2", "0.4.44-ldap.20260921.1")).toBe(true);
    expect(isNewerLdapVersion("0.4.44-ldap.20260922.1", "0.4.44-ldap.20260921.2")).toBe(true);
    expect(isNewerLdapVersion("0.4.44-ldap.20260921.1", "0.4.44-ldap.20260921.2")).toBe(false);
    expect(isNewerLdapVersion("0.4.45-ldap.20260921.1", "0.4.44-ldap.20260922.2")).toBe(true);
  });

  it("never treats an upstream build as an upgrade of a sealed build", () => {
    expect(isNewerLdapVersion("0.4.44", "0.4.44-ldap.20260921.1")).toBe(false);
    expect(isNewerLdapVersion("0.4.44-ldap.20260921.1", "0.4.44")).toBe(true);
  });

  it("fails closed on unparseable input", () => {
    expect(isNewerLdapVersion("0.4.44-ldap.20260921.4", "garbage")).toBe(false);
    expect(isNewerLdapVersion("garbage", "0.4.44-ldap.20260921.1")).toBe(false);
  });
});

describe("macPayloadDecision", () => {
  const base = {
    currentVersion: "0.4.44-ldap.20260924.13",
    electronVersion: "39.8.7",
    platform: "darwin" as const,
    arch: "arm64",
  };

  it("applies a newer payload", () => {
    expect(macPayloadDecision({ ...base, metadata: metadata() })).toMatchObject({ apply: true });
  });

  it("applies a payload built against another Electron, since the whole bundle is replaced", () => {
    expect(
      macPayloadDecision({ ...base, metadata: metadata({ electronVersion: "40.0.0" }) }).apply,
    ).toBe(true);
  });

  it("refuses the wrong architecture, a non-macOS payload, and a non-newer version", () => {
    expect(macPayloadDecision({ ...base, metadata: metadata({ arch: "x64" }) }).apply).toBe(false);
    expect(
      macPayloadDecision({ ...base, metadata: metadata({ platform: "win32" as never }) }).apply,
    ).toBe(false);
    expect(
      macPayloadDecision({
        ...base,
        metadata: metadata({ version: "0.4.44-ldap.20260924.12" }),
      }).apply,
    ).toBe(false);
    expect(
      macPayloadDecision({
        ...base,
        metadata: metadata({ version: base.currentVersion }),
      }).reason,
    ).toContain("up to date");
  });
});

describe("parseMacPayloadMetadata", () => {
  it("accepts a well-formed document", () => {
    expect(parseMacPayloadMetadata(metadata())).toMatchObject({ version: metadata().version });
  });

  it("rejects a missing field, a bad digest, a non-zip payload and a bad size", () => {
    expect(parseMacPayloadMetadata({ ...metadata(), version: undefined })).toBeNull();
    expect(
      parseMacPayloadMetadata({ ...metadata(), payload: { ...metadata().payload, sha256: "zz" } }),
    ).toBeNull();
    expect(
      parseMacPayloadMetadata({
        ...metadata(),
        payload: { ...metadata().payload, file: "payload.tar.gz" },
      }),
    ).toBeNull();
    expect(
      parseMacPayloadMetadata({ ...metadata(), payload: { ...metadata().payload, size: 0 } }),
    ).toBeNull();
    expect(parseMacPayloadMetadata("not an object")).toBeNull();
  });
});

describe("resolveAppBundlePath", () => {
  it("derives the bundle from an app.asar path", () => {
    expect(resolveAppBundlePath("/Applications/Multica.app/Contents/Resources/app.asar")).toBe(
      "/Applications/Multica.app",
    );
  });

  it("rejects a path that is not an app.asar", () => {
    expect(() => resolveAppBundlePath("/Applications/Multica.app/Contents/MacOS/Multica")).toThrow();
  });
});

describe("buildUpdateHelperScript", () => {
  it("waits for the app, backs it up, strips quarantine and relaunches reliably", () => {
    const script = buildUpdateHelperScript({
      pid: 4242,
      // A space in the path proves arguments stay quoted.
      installedAppPath: "/Applications/Multica App.app",
      stagedAppPath: "/Users/x/Library/Application Support/Multica/pending-update/1.2.3/Multica.app",
      stagingRoot: "/Users/x/Library/Application Support/Multica/pending-update/1.2.3",
      version: "0.4.44-ldap.20260924.14",
      logPath: "/Users/x/Library/Logs/Multica/update-helper.log",
      launchId: "test-launch-id",
      receiptPath: "/Users/x/Library/Application Support/Multica/update-startup-receipt.json",
      statusPath: "/Users/x/Library/Application Support/Multica/update-status.txt",
    });

    expect(script.startsWith("#!/bin/sh")).toBe(true);
    expect(script).toContain("while kill -0 4242 2>/dev/null");
    expect(script).toContain("installed='/Applications/Multica App.app'");
    expect(script).toContain(
      "staged='/Users/x/Library/Application Support/Multica/pending-update/1.2.3/Multica.app'",
    );
    expect(script).toContain('backup="$installed.previous-0.4.44-ldap.20260924.14-test-launch-id"');
    expect(script).toContain('mv "$installed" "$backup"');
    expect(script).toContain('mv "$staged" "$installed"');
    expect(script).toContain("xattr -dr com.apple.quarantine");
    expect(script).toContain('/usr/bin/open -n "$installed"');
    expect(script).toContain('receiptLaunchId=$(/usr/bin/plutil -extract launchId raw -o - "$receipt"');
    expect(script).toContain('new version did not send startup receipt');
    expect(script).toContain("bundle version=");
    expect(script).toContain("--multica-update-launch-id");
    expect(script).toContain("--multica-update-receipt");
    expect(script).toContain("startup receipt received");
    expect(script).toContain("rolling back");
  });
});

describe("macOS update startup receipt", () => {
  it("parses the helper launch arguments and rejects incomplete input", () => {
    expect(
      parseUpdateStartupRequest([
        "Multica",
        "--multica-update-launch-id",
        "launch-1",
        "--multica-update-receipt",
        "/tmp/receipt.json",
      ]),
    ).toEqual({ launchId: "launch-1", receiptPath: "/tmp/receipt.json" });
    expect(parseUpdateStartupRequest(["Multica", "--multica-update-launch-id", "launch-1"])).toBeNull();
  });

  it("fails closed when a signed manifest is required", () => {
    expect(() => verifyMacPayloadMetadataSignature(metadata(), "", true)).toThrow(/missing/);
  });

  it("verifies an Ed25519 manifest signature and rejects another key id", () => {
    const keys = generateKeyPairSync("ed25519");
    const signed = metadata();
    const message = [
      signed.version,
      signed.platform,
      signed.arch,
      signed.payload.file,
      signed.payload.sha256,
      String(signed.payload.size),
    ].join("\n");
    signed.signature = {
      algorithm: "ed25519",
      keyId: "multica-update-v1",
      value: sign(null, Buffer.from(message), keys.privateKey).toString("base64"),
    };
    const publicKey = keys.publicKey.export({ type: "spki", format: "pem" }).toString();
    expect(() => verifyMacPayloadMetadataSignature(signed, publicKey, true)).not.toThrow();
    signed.signature.keyId = "other-key";
    expect(() => verifyMacPayloadMetadataSignature(signed, publicKey, true)).toThrow(/unexpected/);
  });
});

describe("stageAppBundle", () => {
  itMac("unpacks the payload and returns its bundle", async () => {
    const dir = await mkdtemp(join(tmpdir(), "mac-stage-"));
    const payload = join(dir, "payload");
    const contents = join(payload, "Multica.app", "Contents");
    const resources = join(contents, "Resources");
    await mkdir(resources, { recursive: true });
    await writeFile(join(contents, "Info.plist"), "<plist/>");
    await writeFile(join(resources, "app.asar"), "new payload");
    const zip = join(dir, "payload.zip");
    await execFileAsync("/usr/bin/ditto", ["-c", "-k", payload, zip]);

    const stagingRoot = join(dir, "staging");
    const staged = await stageAppBundle(zip, stagingRoot);

    expect(staged.stagingRoot).toBe(stagingRoot);
    expect(staged.stagedAppPath).toBe(join(stagingRoot, "Multica.app"));
    expect(
      await readFile(join(staged.stagedAppPath, "Contents", "Resources", "app.asar"), "utf8"),
    ).toBe("new payload");

    await rm(dir, { recursive: true, force: true });
  });

  itMac("rejects a payload that is not an app bundle", async () => {
    const dir = await mkdtemp(join(tmpdir(), "mac-stage-"));
    const payload = join(dir, "payload");
    // Resources without Info.plist is not a launchable bundle.
    await mkdir(join(payload, "Multica.app", "Contents", "Resources"), { recursive: true });
    const zip = join(dir, "payload.zip");
    await execFileAsync("/usr/bin/ditto", ["-c", "-k", payload, zip]);

    await expect(stageAppBundle(zip, join(dir, "staging"))).rejects.toThrow(/app bundle/);

    await rm(dir, { recursive: true, force: true });
  });
});

describe("downloadToFile", () => {
  function response(
    body: ReadableStream<Uint8Array> | null,
    headers: Record<string, string> = {},
  ) {
    return {
      ok: true,
      status: 200,
      body,
      headers: { get: (name: string) => headers[name] ?? null },
      json: async () => ({}),
    };
  }

  function bodyStream(chunks: Uint8Array[], close = true): ReadableStream<Uint8Array> {
    return new ReadableStream({
      start(controller) {
        for (const chunk of chunks) controller.enqueue(chunk);
        if (close) controller.close();
      },
    });
  }

  it("writes every byte, reports progress and resolves", async () => {
    const dir = await mkdtemp(join(tmpdir(), "mac-download-"));
    const dest = join(dir, "payload.zip");
    setMacPayloadFetch(async () =>
      response(bodyStream([new Uint8Array(60), new Uint8Array(40)]), { "content-length": "100" }),
    );

    const seen: number[] = [];
    await downloadToFile("http://feed/payload.zip", dest, (percent) => seen.push(percent));

    expect((await readFile(dest)).byteLength).toBe(100);
    expect(seen.at(-1)).toBe(100);
    await rm(dir, { recursive: true, force: true });
  });

  it("rejects a truncated download", async () => {
    const dir = await mkdtemp(join(tmpdir(), "mac-download-"));
    setMacPayloadFetch(async () =>
      response(bodyStream([new Uint8Array(40)]), { "content-length": "100" }),
    );

    await expect(downloadToFile("http://feed/payload.zip", join(dir, "payload.zip"))).rejects.toThrow(
      /truncated/,
    );
    await rm(dir, { recursive: true, force: true });
  });

  it("fails a stalled transfer instead of hanging", async () => {
    const dir = await mkdtemp(join(tmpdir(), "mac-download-"));
    // The stream never yields a chunk and never closes, which is how Electron's
    // net.fetch body once left the previous pipeline pending forever.
    setMacPayloadFetch(async () => response(bodyStream([], false)));

    await expect(
      downloadToFile("http://feed/payload.zip", join(dir, "payload.zip"), undefined, 50),
    ).rejects.toThrow(/stalled/);
    await rm(dir, { recursive: true, force: true });
  });
});

describe("sha256File", () => {
  it("hashes file contents", async () => {
    const dir = await mkdtemp(join(tmpdir(), "mac-payload-hash-"));
    const path = join(dir, "payload");
    await writeFile(path, "abc");
    expect(await sha256File(path)).toBe(
      "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
    );
    await rm(dir, { recursive: true, force: true });
  });
});

describe("reconcileUpdateStatus", () => {
  async function setup(status: string, version: string) {
    const dir = await mkdtemp(join(tmpdir(), "mac-reconcile-"));
    const statusPath = join(dir, "update-status.txt");
    await writeFile(
      statusPath,
      `status=${status}\nversion=${version}\nlaunch_id=test-launch\ntimestamp=2026-10-13T06:00:00Z\n`,
    );
    const appsDir = join(dir, "Applications");
    await mkdir(appsDir);
    const backup = join(appsDir, "Multica.app.previous-0.6.0-x-test-launch");
    await mkdir(backup);
    await writeFile(join(backup, "marker"), "old");
    const removed: string[] = [];
    return {
      statusPath,
      installedAppPath: join(appsDir, "Multica.app"),
      removed,
      async removeDir(path: string) {
        removed.push(path);
        await rm(path, { recursive: true, force: true });
      },
      async readdir(path: string) {
        const { readdir } = await import("node:fs/promises");
        return (await readdir(path, { withFileTypes: true }))
          .filter((entry) => entry.isDirectory())
          .map((entry) => entry.name);
      },
    };
  }

  it("marks an applying update succeeded when the installed version matches", async () => {
    const ctx = await setup("applying", "0.6.0-x");
    const result = await reconcileUpdateStatus({
      statusPath: ctx.statusPath,
      currentVersion: "0.6.0-x",
      installedAppPath: ctx.installedAppPath,
      isHelperRunning: () => false,
      removeDir: ctx.removeDir,
      readdir: ctx.readdir,
    });
    expect(result).toMatchObject({ reconciled: true, status: "succeeded" });
    const healed = await readFile(ctx.statusPath, "utf8");
    expect(healed).toContain("status=succeeded");
    expect(ctx.removed.length).toBe(1);
    await rm(dirname(ctx.statusPath), { recursive: true, force: true });
  });

  it("marks an applying update rolled_back when the installed version differs", async () => {
    const ctx = await setup("applying", "0.6.0-new");
    const result = await reconcileUpdateStatus({
      statusPath: ctx.statusPath,
      currentVersion: "0.6.0-old",
      installedAppPath: ctx.installedAppPath,
      isHelperRunning: () => false,
      removeDir: ctx.removeDir,
      readdir: ctx.readdir,
    });
    expect(result).toMatchObject({ reconciled: true, status: "rolled_back" });
    const healed = await readFile(ctx.statusPath, "utf8");
    expect(healed).toContain("status=rolled_back");
    await rm(dirname(ctx.statusPath), { recursive: true, force: true });
  });

  it("never races a live helper for the same launch", async () => {
    const ctx = await setup("applying", "0.6.0-x");
    const result = await reconcileUpdateStatus({
      statusPath: ctx.statusPath,
      currentVersion: "0.6.0-x",
      installedAppPath: ctx.installedAppPath,
      isHelperRunning: () => true,
      removeDir: ctx.removeDir,
      readdir: ctx.readdir,
    });
    expect(result).toMatchObject({ reconciled: false, status: "left-alone" });
    const untouched = await readFile(ctx.statusPath, "utf8");
    expect(untouched).toContain("status=applying");
    expect(ctx.removed).toHaveLength(0);
    await rm(dirname(ctx.statusPath), { recursive: true, force: true });
  });

  it("leaves terminal statuses and missing files alone", async () => {
    const dir = await mkdtemp(join(tmpdir(), "mac-reconcile-"));
    const donePath = join(dir, "done-status.txt");
    await writeFile(donePath, "status=succeeded\nversion=0.6.0-x\n");
    const done = await reconcileUpdateStatus({
      statusPath: donePath,
      currentVersion: "0.6.0-x",
      installedAppPath: join(dir, "Multica.app"),
      isHelperRunning: () => false,
      removeDir: async () => undefined,
      readdir: async () => [],
    });
    expect(done.reconciled).toBe(false);
    const missing = await reconcileUpdateStatus({
      statusPath: join(dir, "absent.txt"),
      currentVersion: "0.6.0-x",
      installedAppPath: join(dir, "Multica.app"),
      isHelperRunning: () => false,
      removeDir: async () => undefined,
      readdir: async () => [],
    });
    expect(missing.reconciled).toBe(false);
    await rm(dir, { recursive: true, force: true });
  });
});

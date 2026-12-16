// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { mkdtemp, readFile, readdir, rm, stat, writeFile } from "fs/promises";
import { join } from "path";
import { tmpdir } from "os";
import { switchServer, serverSwitchRelaunchArgs, type ServerSwitchDependencies } from "./server-switch";
import { stageRuntimeConfigFile } from "./runtime-config-loader";
import { configFromServerAddress } from "../shared/server-address";

vi.mock("electron", () => ({ app: { getPath: () => tmpdir() } }));

function dependencies() {
  const commit = vi.fn().mockResolvedValue(undefined);
  const discard = vi.fn().mockResolvedValue(undefined);
  const deps = {
    stage: vi.fn().mockResolvedValue({ commit, discard }),
    clearDaemon: vi.fn().mockResolvedValue(undefined),
    revokeSession: vi.fn().mockResolvedValue(undefined),
    clearBrowserSession: vi.fn().mockResolvedValue(undefined),
    relaunch: vi.fn(),
  } satisfies ServerSwitchDependencies;
  return { deps, commit, discard };
}
const settings = { address: "new.example:8080", https: false };

describe("server switch transaction", () => {
  it("stages a default-port HTTPS origin through the same credential cleanup transaction", async () => {
    const { deps } = dependencies();
    await switchServer({ address: "https://multica.example.invalid", https: false }, deps);
    expect(deps.stage).toHaveBeenCalledWith({
      schemaVersion: 1,
      apiUrl: "https://multica.example.invalid",
      appUrl: "https://multica.example.invalid",
      wsUrl: "wss://multica.example.invalid/ws",
    });
    expect(deps.clearBrowserSession).toHaveBeenCalledOnce();
    expect(deps.relaunch).toHaveBeenCalledOnce();
  });
  it("clears both credential stores before activating the new server", async () => {
    const { deps, commit, discard } = dependencies();
    await switchServer(settings, deps);
    const calls = [deps.stage, deps.clearDaemon, deps.revokeSession, deps.clearBrowserSession, commit, deps.relaunch, discard];
    for (const call of calls) expect(call).toHaveBeenCalledOnce();
    const order = calls.map((call) => call.mock.invocationCallOrder[0]);
    expect(order).toEqual([...order].sort((a, b) => a - b));
  });
  it("does not log out when staging cannot write the configuration", async () => {
    const { deps } = dependencies();
    deps.stage.mockRejectedValue(new Error("permission denied"));
    await expect(switchServer(settings, deps)).rejects.toThrow("permission denied");
    expect(deps.clearDaemon).not.toHaveBeenCalled();
  });
  it.each(["clearDaemon", "clearBrowserSession"] as const)("keeps the old server if %s fails", async (step) => {
    const { deps, commit, discard } = dependencies();
    deps[step].mockRejectedValue(new Error("cleanup failed"));
    await expect(switchServer(settings, deps)).rejects.toThrow("cleanup failed");
    expect(commit).not.toHaveBeenCalled();
    expect(deps.relaunch).not.toHaveBeenCalled();
    expect(discard).toHaveBeenCalledOnce();
  });
  it("rejects malformed input before making any changes", async () => {
    const { deps } = dependencies();
    await expect(switchServer({ address: "bad:70000", https: true }, deps)).rejects.toThrow();
    expect(deps.stage).not.toHaveBeenCalled();
  });
  it("stages privately and atomically replaces an existing file", async () => {
    const dir = await mkdtemp(join(tmpdir(), "multica-switch-"));
    try {
      const path = join(dir, "desktop.json");
      await writeFile(path, "old configuration");
      const config = configFromServerAddress(settings);
      const staged = await stageRuntimeConfigFile(path, config);
      expect(await readFile(path, "utf-8")).toBe("old configuration");
      await staged.commit();
      await staged.discard();
      expect(JSON.parse(await readFile(path, "utf-8"))).toEqual(config);
      if (process.platform !== "win32") expect((await stat(path)).mode & 0o777).toBe(0o600);
      expect(await readdir(dir)).toEqual(["desktop.json"]);
    } finally { await rm(dir, { recursive: true, force: true }); }
  });
  it("discards an incomplete switch without overwriting the original file", async () => {
    const dir = await mkdtemp(join(tmpdir(), "multica-switch-"));
    try {
      const path = join(dir, "desktop.json");
      await writeFile(path, "original");
      const staged = await stageRuntimeConfigFile(path, configFromServerAddress(settings));
      await staged.discard();
      expect(await readFile(path, "utf-8")).toBe("original");
      expect(await readdir(dir)).toEqual(["desktop.json"]);
    } finally { await rm(dir, { recursive: true, force: true }); }
  });
});

it("never replays an old auth or invite link on the new server", () => {
  expect(serverSwitchRelaunchArgs(["/path/Multica", "--user-data-dir=/test", "multica://auth/callback?token=old", "multica://invite/old"]))
    .toEqual(["--user-data-dir=/test"]);
});

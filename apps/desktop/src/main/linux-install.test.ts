// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { EventEmitter } from "node:events";
import { installLinuxPackageAsync } from "./linux-install";

// Stub spawn: capture the command, hand back a controllable fake child.
const spawnMock = vi.hoisted(() => vi.fn());
vi.mock("node:child_process", () => ({
  spawn: spawnMock,
}));
vi.mock("node:fs", () => ({
  existsSync: (path: string) => path === "/usr/bin/pkexec",
}));

class FakeChild extends EventEmitter {
  stdout = new EventEmitter();
  stderr = new EventEmitter();
  killed = false;
  kill() {
    this.killed = true;
  }
}

describe("installLinuxPackageAsync", () => {
  afterEach(() => {
    spawnMock.mockReset();
  });

  it("runs pkexec dpkg -i for a .deb and resolves ok on exit 0", async () => {
    const child = new FakeChild();
    spawnMock.mockReturnValue(child);
    const result = await new Promise((resolve) => {
      installLinuxPackageAsync("/cache/pending/multica.deb", resolve);
      expect(spawnMock).toHaveBeenCalledWith(
        "/usr/bin/pkexec",
        ["--disable-internal-agent", "dpkg", "-i", "/cache/pending/multica.deb"],
        expect.anything(),
      );
      child.emit("close", 0);
    });
    expect(result).toEqual({ ok: true });
  });

  it("uses rpm -Uvh for an .rpm installer", async () => {
    const child = new FakeChild();
    spawnMock.mockReturnValue(child);
    await new Promise((resolve) => {
      installLinuxPackageAsync("/cache/pending/multica.rpm", resolve);
      expect(spawnMock.mock.calls[0][1]).toEqual([
        "--disable-internal-agent",
        "rpm",
        "-Uvh",
        "--replacepkgs",
        "/cache/pending/multica.rpm",
      ]);
      child.emit("close", 0);
    });
  });

  it("reports a declined elevation (exit 126) as manual-install", async () => {
    const child = new FakeChild();
    spawnMock.mockReturnValue(child);
    const result = await new Promise<{ ok: boolean; manualInstall?: boolean; error?: string }>((resolve) => {
      installLinuxPackageAsync("/cache/pending/multica.deb", resolve);
      child.stderr.emit("data", Buffer.from("dismissed"));
      child.emit("close", 126);
    });
    expect(result.ok).toBe(false);
    expect(result.manualInstall).toBe(true);
    expect(result.error).toContain("declined");
  });

  it("reports installer failure with stderr tail", async () => {
    const child = new FakeChild();
    spawnMock.mockReturnValue(child);
    const result = await new Promise<{ ok: boolean; error?: string }>((resolve) => {
      installLinuxPackageAsync("/cache/pending/multica.deb", resolve);
      child.stderr.emit("data", Buffer.from("dpkg: dependency problems"));
      child.emit("close", 100);
    });
    expect(result.ok).toBe(false);
    expect(result.error).toContain("dependency problems");
  });

  it("rejects unsupported installer extensions", async () => {
    const result: { ok: boolean; error?: string } = await new Promise((resolve) => {
      installLinuxPackageAsync("/cache/pending/multica.AppImage", resolve);
    });
    expect(result.ok).toBe(false);
    expect(result.error).toContain("unsupported installer");
  });
});

// @vitest-environment node
import { describe, expect, it } from "vitest";
import { managedDesktopRelease } from "./managed-release";

describe("managed desktop release", () => {
  it("leaves unconfigured deployments on their existing release source", () => {
    expect(managedDesktopRelease({})).toBeNull();
  });
  it("maps all twelve signed-off file names including prerelease version segments", () => {
    const managed = managedDesktopRelease({ DESKTOP_DOWNLOAD_BASE_URL: "/desktop-downloads/", DESKTOP_DOWNLOAD_VERSION: "0.0.0-g33e4500" });
    expect(managed?.baseUrl).toBe("/desktop-downloads");
    const assets = managed!.release.assets;
    expect(Object.keys(assets)).toHaveLength(12);
    expect(assets.macX64Dmg).toBe("/desktop-downloads/multica-desktop-0.0.0-g33e4500-mac-x64.dmg");
    expect(assets.winArm64Exe).toBe("/desktop-downloads/multica-desktop-0.0.0-g33e4500-windows-arm64.exe");
    expect(Object.values(assets).every((url) => url?.startsWith("/desktop-downloads/"))).toBe(true);
    expect(assets.linuxAmd64AppImage).toBe("/desktop-downloads/multica-desktop-0.0.0-g33e4500-linux-x86_64.AppImage");
    expect(assets.linuxAmd64Deb).toBe("/desktop-downloads/multica-desktop-0.0.0-g33e4500-linux-amd64.deb");
    expect(assets.linuxArm64Rpm).toBe("/desktop-downloads/multica-desktop-0.0.0-g33e4500-linux-aarch64.rpm");
  });
  it.each([undefined, "bad/version"])("does not invent filenames or fall back to Cloud without a valid version", (version) => {
    const managed = managedDesktopRelease({ DESKTOP_DOWNLOAD_BASE_URL: "/desktop-downloads", DESKTOP_DOWNLOAD_VERSION: version });
    expect(managed?.release.version).toBeNull();
    expect(managed?.release.assets).toEqual({});
  });
});

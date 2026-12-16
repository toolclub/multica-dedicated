import type { LatestRelease } from "./github-release";

// Resolve at request time so a prebuilt frontend can use a mounted release.
// A partial managed configuration stays local instead of selecting Cloud.
export function managedDesktopRelease(env: Record<string, string | undefined>): {
  baseUrl: string;
  release: LatestRelease;
} | null {
  const baseUrl = env.DESKTOP_DOWNLOAD_BASE_URL?.trim().replace(/\/+$/, "");
  if (!baseUrl) return null;
  const version = env.DESKTOP_DOWNLOAD_VERSION?.trim();
  if (!version || !/^\d+\.\d+\.\d+(?:-[a-zA-Z0-9.-]+)?$/.test(version)) {
    return { baseUrl, release: { version: null, publishedAt: null, htmlUrl: null, assets: {}, sizes: {} } };
  }
  const asset = (platform: string, arch: string, ext: string) =>
    `${baseUrl}/multica-desktop-${version}-${platform}-${arch}.${ext}`;
  return {
    baseUrl,
    release: {
      version, publishedAt: null, htmlUrl: null,
      sizes: {},
      assets: {
        macArm64Dmg: asset("mac", "arm64", "dmg"),
        macArm64Zip: asset("mac", "arm64", "zip"),
        macX64Dmg: asset("mac", "x64", "dmg"),
        macX64Zip: asset("mac", "x64", "zip"),
        winArm64Exe: asset("windows", "arm64", "exe"),
        winX64Exe: asset("windows", "x64", "exe"),
        linuxAmd64AppImage: asset("linux", "x86_64", "AppImage"),
        linuxAmd64Deb: asset("linux", "amd64", "deb"),
        linuxAmd64Rpm: asset("linux", "x86_64", "rpm"),
        linuxArm64AppImage: asset("linux", "arm64", "AppImage"),
        linuxArm64Deb: asset("linux", "arm64", "deb"),
        linuxArm64Rpm: asset("linux", "aarch64", "rpm"),
      },
    },
  };
}

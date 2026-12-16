// electron-builder `beforePack` hook: publish a macOS floor in the update
// metadata (latest-mac.yml / latest-x64-mac.yml).
//
// Why this exists: Electron 44+ cannot launch on macOS 12. Installed clients
// decide whether to download an update with the code they ALREADY run, so a
// runtime check inside the new app can never protect a macOS 12 user — only
// the published metadata can. electron-updater skips an update when
// `os.release()` (the Darwin kernel version, not the marketing version) is
// below `minimumSystemVersion`, but electron-builder 26 never writes that field
// and its config schema rejects it under `mac.releaseInfo`.
//
// electron-builder spreads `packager.platformSpecificBuildOptions.releaseInfo`
// into every update-info file it generates for that platform, and reads it
// after config validation. Setting it here, before packing, puts the floor
// into both macOS channels before anything is uploaded.
//
// Seeyon pin: this fork still ships Electron 39, which starts on macOS 12, so
// the Electron 44 floor must not be published yet — it would strand macOS 12
// machines on an update they can launch. The hook is a no-op until the pin
// moves.
//
// Darwin 22 = macOS 13 Ventura. Do NOT write "13.0.0": it is compared against
// the kernel version, so Darwin 21 (macOS 12) would pass a 13.0.0 floor.
const MAC_UPDATE_MIN_DARWIN_VERSION = "22.0.0";
// The floor exists because Electron 44 requires macOS 13. Electron 39 runs on
// macOS 12, so publishing it early would block those clients from updating.
const MAC_UPDATE_FLOOR_FROM_ELECTRON_MAJOR = 44;

function applyMacUpdateFloor(context, electronVersion) {
  if (context.electronPlatformName !== "darwin") return;
  const major = Number.parseInt(
    // eslint-disable-next-line @typescript-eslint/no-require-imports -- electron-builder loads this hook as CommonJS.
    String(electronVersion ?? require("electron/package.json").version),
    10,
  );
  if (!Number.isFinite(major) || major < MAC_UPDATE_FLOOR_FROM_ELECTRON_MAJOR) return;
  const options = context.packager && context.packager.platformSpecificBuildOptions;
  if (options == null || typeof options !== "object") {
    // Fail the build rather than silently publishing metadata without the floor.
    throw new Error(
      "[mac-update-floor] packager.platformSpecificBuildOptions is unavailable; " +
        "electron-builder internals changed — cannot publish minimumSystemVersion",
    );
  }
  options.releaseInfo = {
    ...(options.releaseInfo || {}),
    minimumSystemVersion: MAC_UPDATE_MIN_DARWIN_VERSION,
  };
}

module.exports = applyMacUpdateFloor;
module.exports.default = applyMacUpdateFloor;
module.exports.applyMacUpdateFloor = applyMacUpdateFloor;
module.exports.MAC_UPDATE_MIN_DARWIN_VERSION = MAC_UPDATE_MIN_DARWIN_VERSION;

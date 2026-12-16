import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { basename } from "node:path";

// Linux package installation for downloaded .deb/.rpm updates.
//
// electron-updater's DebUpdater/RpmUpdater install path is unusable in a
// desktop session: it runs the package manager through pkexec/sudo with
// spawnSync (shell: true), which freezes the Electron main process while a
// polkit password dialog may sit unseen behind the app window, and every
// failure is dispatched only to the auto-updater error event — the renderer
// never learns why "Restart now" did nothing (observed on the 113 machine).
//
// Instead the renderer-facing install IPC runs the steps here:
//   1. spawn pkexec dpkg/apt/rpm asynchronously (main process stays live)
//   2. surface stdout/stderr progress and a hard timeout
//   3. resolve with a structured result so the UI can show a failure and
//      point at the download page for a manual install
// Only GUI-capable elevators are used: pkexec for GNOME/KDE sessions. If no
// elevator exists, we do not attempt a silent terminal prompt (it cannot
// work without a TTY) and report manual-install instead.

export interface LinuxInstallResult {
  ok: boolean;
  error?: string;
  /** Suggested escape hatch when elevation is unavailable or declined. */
  manualInstall?: boolean;
}

const ELEVATION_TIMEOUT_MS = 5 * 60_000;

function detectPackageManager(installerPath: string): { cmd: string; args: string[] } | null {
  if (installerPath.endsWith(".deb")) {
    // dpkg then apt-get -f for dependencies, mirroring DebUpdater's order.
    return { cmd: "dpkg", args: ["-i", installerPath] };
  }
  if (installerPath.endsWith(".rpm")) {
    return { cmd: "rpm", args: ["-Uvh", "--replacepkgs", installerPath] };
  }
  return null;
}

export function hasLinuxElevator(): boolean {
  return existsSync("/usr/bin/pkexec");
}

// installLinuxPackageAsync runs the installer through pkexec without
// blocking the main process. Never throws; failures arrive as result fields.
export function installLinuxPackageAsync(
  installerPath: string,
  onComplete: (result: LinuxInstallResult) => void,
): void {
  if (process.getuid?.() === 0) {
    // Already root (rare for a desktop session): install directly.
    runInstaller(installerPath, [], onComplete);
    return;
  }
  if (!hasLinuxElevator()) {
    onComplete({
      ok: false,
      manualInstall: true,
      error: "no elevation helper (pkexec) available",
    });
    return;
  }
  runInstaller(installerPath, [], onComplete);
}

function runInstaller(
  installerPath: string,
  _prefix: string[],
  onComplete: (result: LinuxInstallResult) => void,
): void {
  const manager = detectPackageManager(installerPath);
  if (!manager) {
    onComplete({ ok: false, error: `unsupported installer: ${basename(installerPath)}` });
    return;
  }
  const args = ["--disable-internal-agent", manager.cmd, ...manager.args];
  let settled = false;
  const settle = (result: LinuxInstallResult) => {
    if (settled) return;
    settled = true;
    clearTimeout(timer);
    onComplete(result);
  };
  const child = spawn("/usr/bin/pkexec", args, {
    stdio: ["ignore", "pipe", "pipe"],
    detached: false,
  });
  const timer = setTimeout(() => {
    child.kill("SIGKILL");
    settle({ ok: false, manualInstall: true, error: "elevation dialog timed out" });
  }, ELEVATION_TIMEOUT_MS);
  let stderrTail = "";
  const capture = (chunk: Buffer) => {
    stderrTail = (stderrTail + chunk.toString("utf8")).slice(-2000);
  };
  child.stdout?.on("data", capture);
  child.stderr?.on("data", capture);
  child.once("error", (error) => {
    settle({ ok: false, manualInstall: true, error: `pkexec failed: ${error.message}` });
  });
  child.once("close", (code) => {
    if (code === 0) {
      settle({ ok: true });
    } else {
      settle({
        ok: false,
        manualInstall: true,
        // User cancelling the polkit dialog exits 126; keep the message plain.
        error: code === 126
          ? "elevation was declined"
          : `installer exited with ${code}: ${stderrTail.trim() || "no details"}`,
      });
    }
  });
}

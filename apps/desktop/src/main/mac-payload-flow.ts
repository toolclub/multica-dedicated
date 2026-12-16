// The macOS half of the updater.
//
// electron-updater cannot be used here: its macOS path delegates to
// Squirrel.Mac, which validates a downloaded bundle against the running app's
// code signature, and this distribution is ad-hoc signed. Instead the client
// reads this deployment's own mac-<arch>.json, verifies the payload against the
// SHA-256 we published, stages the bundle, and hands the replacement to a
// detached helper when the user restarts. See mac-payload-update.ts for the
// mechanics and why a whole-bundle swap is safe.

import { app, ipcMain, type BrowserWindow } from "electron";
import { randomUUID } from "node:crypto";
import { mkdtemp, readdir, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, dirname, join } from "node:path";

import {
  DEPLOYMENT_UPDATE_FEED,
  DEPLOYMENT_UPDATE_SIGNING_KEY_ID,
  DEPLOYMENT_UPDATE_SIGNING_PUBLIC_KEY,
} from "../shared/distribution-policy";
import type { AutoUpdaterController } from "./updater";
import { classifyUpdaterError } from "./updater-errors";
import type { UpdaterDownloadState, ManualUpdateCheckResult, UpdaterPreferences } from "../shared/updater-types";
import {
  downloadToFile,
  fetchJson,
  macPayloadDecision,
  parseMacPayloadMetadata,
  verifyMacPayloadMetadataSignature,
  removeDir,
  resolveAppBundlePath,
  sha256File,
  spawnUpdateHelper,
  stageAppBundle,
  writeUpdateHelperJob,
  writeUpdateHelperScript,
  type MacPayloadDecision,
  type MacPayloadMetadata,
  type StagedBundle,
} from "./mac-payload-update";
import {
  loadUpdaterPreferences,
  saveUpdaterPreferences,
  updaterPreferencesPath,
} from "./updater-preferences";

// The release check runs once per launch, shortly after startup. A long-running
// session deliberately does not poll: an update that is not taken now is
// offered again on the next launch, so the app never replaces itself mid-use.
const STARTUP_CHECK_DELAY_MS = 5_000;

// A staged update older than this is treated as abandoned (the helper never
// ran) and removed on startup, so a failed attempt cannot fill the disk.
const STALE_STAGING_MS = 60 * 60 * 1000;
const STALE_BACKUP_MS = 7 * 24 * 60 * 60 * 1000;

type RendererChannel =
  | "updater:update-available"
  | "updater:download-progress"
  | "updater:update-downloaded";

export interface MacPayloadUpdaterOptions {
  getMainWindow: () => BrowserWindow | null;
  onDownloadStateChange?: (state: UpdaterDownloadState) => void;
  preferencesFilePath?: string;
  feedBaseUrl?: string;
  // electronVersion defaults to the running Electron. Informational only: a
  // whole-bundle replacement may cross Electron versions.
  electronVersion?: string;
  // Where a verified payload is staged until the app restarts.
  stagingBasePath?: string;
  // Injected so tests can observe the hand-off without replacing a bundle.
  spawnHelper?: (scriptPath: string) => void;
  quitApp?: () => void;
  updateSigningPublicKey?: string;
  requireUpdateSignature?: boolean;
}

function sendToLiveRenderer(
  win: BrowserWindow | null,
  channel: RendererChannel,
  payload: unknown,
): void {
  if (!win || win.isDestroyed()) return;
  try {
    const { webContents } = win;
    if (webContents.isDestroyed()) return;
    webContents.send(channel, payload);
  } catch {
    // The window went away between the checks; nothing to report to.
  }
}

export function macPayloadMetadataUrl(feedBaseUrl: string, arch: string): string {
  return `${feedBaseUrl.replace(/\/+$/, "")}/mac-${arch}.json`;
}

export async function fetchMacPayloadMetadata(
  feedBaseUrl: string,
  arch: string,
): Promise<MacPayloadMetadata> {
  const url = macPayloadMetadataUrl(feedBaseUrl, arch);
  const metadata = parseMacPayloadMetadata(await fetchJson(url));
  if (!metadata) throw new Error(`unusable update metadata at ${url}`);
  return metadata;
}

// downloadAndStagePayload fetches the published payload, verifies it against
// the SHA-256 in the metadata, and unpacks it into stagingRoot. The staged
// bundle must outlive this process — the helper consumes it after the app exits
// — so only the downloaded archive lives in temp and is cleaned here.
export async function downloadAndStagePayload(
  metadata: MacPayloadMetadata,
  feedBaseUrl: string,
  stagingRoot: string,
  onProgress?: (percent: number) => void,
): Promise<StagedBundle> {
  const workDir = await mkdtemp(join(tmpdir(), "multica-mac-update-"));
  try {
    const zipPath = join(workDir, metadata.payload.file);
    const zipUrl = `${feedBaseUrl.replace(/\/+$/, "")}/${metadata.payload.file}`;
    await downloadToFile(zipUrl, zipPath, onProgress);

    const digest = await sha256File(zipPath);
    if (digest !== metadata.payload.sha256) {
      throw new Error(
        `payload checksum mismatch: expected ${metadata.payload.sha256}, got ${digest}`,
      );
    }
    return await stageAppBundle(zipPath, stagingRoot);
  } finally {
    await removeDir(workDir).catch((error) => {
      console.warn("[updater] could not remove the download directory:", error);
    });
  }
}

// cleanupStaleStaging drops staging trees a previous run never consumed, but
// leaves anything recent alone: a helper may still be waiting to apply it.
async function cleanupStaleStaging(basePath: string, maxAgeMs: number): Promise<void> {
  try {
    const entries = await readdir(basePath, { withFileTypes: true });
    const now = Date.now();
    await Promise.all(
      entries
        .filter((entry) => entry.isDirectory())
        .map(async (entry) => {
          const path = join(basePath, entry.name);
          try {
            const info = await stat(path);
            if (now - info.mtimeMs > maxAgeMs) await removeDir(path);
          } catch {
            // Raced with the helper; nothing to do.
          }
        }),
    );
  } catch {
    // No staging directory yet.
  }
}

async function cleanupStaleBundleBackups(installedAppPath: string, maxAgeMs: number): Promise<void> {
  const parent = dirname(installedAppPath);
  const prefix = `${basename(installedAppPath)}.`;
  try {
    const entries = await readdir(parent, { withFileTypes: true });
    const now = Date.now();
    await Promise.all(
      entries
        .filter(
          (entry) =>
            entry.isDirectory() &&
            (entry.name.startsWith(`${prefix}previous-`) || entry.name.startsWith(`${prefix}failed-`)),
        )
        .map(async (entry) => {
          const path = join(parent, entry.name);
          try {
            const info = await stat(path);
            if (now - info.mtimeMs > maxAgeMs) await removeDir(path);
          } catch {
            // A concurrent helper may be completing or rolling back this backup.
          }
        }),
    );
  } catch {
    // The installed app may be in a read-only or unusual location.
  }
}

export function setupMacPayloadUpdater(options: MacPayloadUpdaterOptions): AutoUpdaterController {
  const feedBaseUrl = options.feedBaseUrl ?? DEPLOYMENT_UPDATE_FEED;
  const electronVersion = options.electronVersion ?? process.versions.electron;
  const preferencesFilePath =
    options.preferencesFilePath ?? updaterPreferencesPath(app.getPath("userData"));
  const stagingBasePath =
    options.stagingBasePath ?? join(app.getPath("userData"), "pending-update");
  const spawnHelper = options.spawnHelper ?? spawnUpdateHelper;
  const quitApp = options.quitApp ?? (() => app.quit());
  const updateSigningPublicKey = options.updateSigningPublicKey ?? DEPLOYMENT_UPDATE_SIGNING_PUBLIC_KEY;
  const requireUpdateSignature = options.requireUpdateSignature ?? Boolean(updateSigningPublicKey);

  let automaticUpdatesEnabled = true;
  let startupTimer: ReturnType<typeof setTimeout> | null = null;
  let startupCheckElapsed = false;
  // The verified bundle waiting for a restart, if any.
  let pending: (StagedBundle & { version: string }) | null = null;

  const preferencesReady = loadUpdaterPreferences(preferencesFilePath).then((preferences) => {
    automaticUpdatesEnabled = preferences.automaticUpdates;
  });

  void cleanupStaleStaging(stagingBasePath, STALE_STAGING_MS);
  try {
    void cleanupStaleBundleBackups(resolveAppBundlePath(app.getAppPath()), STALE_BACKUP_MS);
  } catch {
    // Development paths and unpacked Electron apps do not always resolve to a bundle.
  }

  // A check only reports availability and notifies the renderer — it never
  // downloads. The transfer happens on the user's explicit "Download" action
  // (updater:download), so nothing is pulled silently.
  const checkAvailability = async (): Promise<{
    metadata: MacPayloadMetadata;
    decision: MacPayloadDecision;
  }> => {
    const metadata = await fetchMacPayloadMetadata(feedBaseUrl, process.arch);
    verifyMacPayloadMetadataSignature(
      metadata,
      updateSigningPublicKey,
      requireUpdateSignature,
      DEPLOYMENT_UPDATE_SIGNING_KEY_ID,
    );
    const decision = macPayloadDecision({
      metadata,
      currentVersion: app.getVersion(),
      electronVersion,
      platform: process.platform,
      arch: process.arch,
    });
    if (decision.apply) {
      sendToLiveRenderer(options.getMainWindow(), "updater:update-available", {
        version: metadata.version,
      });
    }
    return { metadata, decision };
  };

  const runAutomaticCheck = async (): Promise<void> => {
    if (!automaticUpdatesEnabled) return;
    try {
      const { decision } = await checkAvailability();
      if (decision.apply) console.info(`[updater] update available: ${decision.reason}`);
    } catch (error) {
      console.error("[updater] automatic update check failed:", error);
    }
  };

  const cancelBackgroundChecks = (): void => {
    if (startupTimer !== null) {
      clearTimeout(startupTimer);
      startupTimer = null;
    }
  };

  const scheduleBackgroundChecks = (): void => {
    if (startupTimer === null && !startupCheckElapsed) {
      startupTimer = setTimeout(() => {
        startupTimer = null;
        startupCheckElapsed = true;
        void runAutomaticCheck();
      }, STARTUP_CHECK_DELAY_MS);
    }
  };

  ipcMain.handle("updater:get-preferences", async (): Promise<UpdaterPreferences> => {
    await preferencesReady;
    return { automaticUpdates: automaticUpdatesEnabled };
  });

  ipcMain.handle(
    "updater:set-automatic-updates",
    async (_event, enabled: unknown): Promise<UpdaterPreferences> => {
      if (typeof enabled !== "boolean") {
        throw new TypeError("automaticUpdates must be a boolean");
      }
      await preferencesReady;
      const wasEnabled = automaticUpdatesEnabled;
      const preferences = { automaticUpdates: enabled };
      await saveUpdaterPreferences(preferencesFilePath, preferences);
      automaticUpdatesEnabled = enabled;

      if (!enabled) {
        cancelBackgroundChecks();
      } else if (!wasEnabled) {
        if (startupCheckElapsed) void runAutomaticCheck();
        scheduleBackgroundChecks();
      }
      return preferences;
    },
  );

  // A manual check reports availability only. Downloading is a separate,
  // explicit action.
  const getDownloadState = (): UpdaterDownloadState =>
    pending ? { status: "downloaded", version: pending.version } : { status: "idle" };
  ipcMain.handle("updater:get-download-state", getDownloadState);
  const checkForUpdates = async (): Promise<ManualUpdateCheckResult> => {
    try {
      const currentVersion = app.getVersion();
      const { metadata, decision } = await checkAvailability();
      if (!decision.apply && metadata.version !== currentVersion) {
        console.info(`[updater] payload not applied: ${decision.reason}`);
      }
      return {
        ok: true,
        currentVersion,
        latestVersion: metadata.version,
        available: decision.apply,
        downloadState: getDownloadState(),
      };
    } catch (error) {
      return { ok: false, reason: classifyUpdaterError(error), error: error instanceof Error ? error.message : String(error) };
    }
  };
  ipcMain.handle("updater:check", checkForUpdates);

  // The user's explicit download: fetch and verify the payload, then stage it
  // for the next restart. Nothing is replaced while the app is running.
  ipcMain.handle("updater:download", async () => {
    try {
      const { metadata, decision } = await checkAvailability();
      if (!decision.apply) return { ok: true, available: false, version: metadata.version };
      const staged = await downloadAndStagePayload(
        metadata,
        feedBaseUrl,
        join(stagingBasePath, metadata.version),
        (percent) => {
          sendToLiveRenderer(options.getMainWindow(), "updater:download-progress", {
            percent,
          });
        },
      );
      pending = { ...staged, version: metadata.version };
      options.onDownloadStateChange?.(getDownloadState());
      sendToLiveRenderer(options.getMainWindow(), "updater:update-downloaded", {
        version: metadata.version,
      });
      return { ok: true, available: true, version: metadata.version };
    } catch (error) {
      return { ok: false, error: error instanceof Error ? error.message : String(error) };
    }
  });

  // Installing means handing the staged bundle to a detached helper and
  // quitting: the helper waits for this process to exit, replaces the bundle,
  // and starts the new version.
  const install = async () => {
    if (!pending) {
      return { ok: false, error: "no downloaded update to install" };
    }
    try {
      const scriptPath = join(app.getPath("temp"), `multica-update-${pending.version}.sh`);
      const launchId = randomUUID();
      const receiptPath = join(app.getPath("userData"), "update-startup-receipt.json");
      const statusPath = join(app.getPath("userData"), "update-status.txt");
      await writeUpdateHelperScript({
        scriptPath,
        pid: process.pid,
        installedAppPath: resolveAppBundlePath(app.getAppPath()),
        stagedAppPath: pending.stagedAppPath,
        stagingRoot: pending.stagingRoot,
        version: pending.version,
        logPath: join(app.getPath("logs"), "update-helper.log"),
        launchId,
        receiptPath,
        statusPath,
      });
      await writeUpdateHelperJob(scriptPath, {
        pid: process.pid,
        installedAppPath: resolveAppBundlePath(app.getAppPath()),
        stagedAppPath: pending.stagedAppPath,
        stagingRoot: pending.stagingRoot,
        version: pending.version,
        logPath: join(app.getPath("logs"), "update-helper.log"),
        launchId,
        receiptPath,
        statusPath,
      });
      spawnHelper(scriptPath);
      quitApp();
      return { ok: true, version: pending.version };
    } catch (error) {
      return { ok: false, error: error instanceof Error ? error.message : String(error) };
    }
  };
  ipcMain.handle("updater:install", install);

  scheduleBackgroundChecks();
  return {
    checkForUpdates,
    installUpdate: async () => {
      const result = await install();
      if (!result.ok) throw new Error(result.error);
    },
    getDownloadState,
  };
}

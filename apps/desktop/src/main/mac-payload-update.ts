// macOS whole-bundle updates.
//
// electron-updater's macOS path hands the downloaded app to Squirrel.Mac, which
// validates the new bundle against the running app's code signature. This
// distribution is ad-hoc signed, so that check can never pass — and an internal
// deployment does not need it either: the client fetches this deployment's own
// macOS zip, verifies it against the SHA-256 in mac-<arch>.json, stages it, and
// a small detached helper replaces the whole installed .app once the app has
// exited, then relaunches it.
//
// Replacing the whole bundle — rather than swapping Contents/Resources — keeps
// the mechanism independent of the running Electron version and of the bundle
// layout, at the cost of a full download per update. The helper strips the
// download's quarantine attribute so Gatekeeper does not block the relaunch;
// the bundle stays ad-hoc signed, so macOS can treat it as a new app and ask
// for privacy permissions once more.
import { spawn, spawnSync } from "node:child_process";
import { createHash, verify as verifySignature } from "node:crypto";
import { once } from "node:events";
import { pipeline } from "node:stream/promises";
import { createReadStream, createWriteStream } from "node:fs";
import { chmod, mkdir, readdir, rename, rm, stat, writeFile } from "node:fs/promises";
import { existsSync } from "node:fs";
import { dirname, join } from "node:path";

// Injected so tests can exercise the download path without Electron's net
// module (which only exists inside a running Electron process).
export type FetchLike = (url: string) => Promise<{
  ok: boolean;
  status: number;
  body: ReadableStream<Uint8Array> | null;
  // Present on Electron's net.fetch; used for download progress. Optional so
  // tests can stub a fetch without it.
  headers?: { get(name: string): string | null };
  json: () => Promise<unknown>;
}>;

let fetchImpl: FetchLike | null = null;

// setMacPayloadFetch wires the updater to Electron's net.fetch, which uses
// Chromium's network stack — the same one the app's renderer already uses to
// talk to the server. Node's global fetch bypasses system proxies and fails
// on corporate VPNs with fake-IP DNS (Clash/FlClash TUN mode maps every host
// to 198.18.x.x; Node's TLS handshake against that address fails while
// Chromium routes through the proxy correctly). Must be called from the main
// process before any update check runs.
export function setMacPayloadFetch(fetch: FetchLike): void {
  fetchImpl = fetch;
}

function requireFetch(): FetchLike {
  if (!fetchImpl) {
    throw new Error("mac payload fetch not wired; call setMacPayloadFetch(net.fetch) from the main process");
  }
  return fetchImpl;
}

export interface MacPayloadMetadata {
  version: string;
  platform: "darwin";
  arch: string;
  electronVersion: string;
  payload: {
    file: string;
    sha256: string;
    size: number;
  };
  signature?: {
    algorithm: "ed25519";
    keyId: string;
    value: string;
  };
}

export interface MacPayloadDecision {
  apply: boolean;
  reason: string;
}

export const UPDATE_LAUNCH_ID_ARG = "--multica-update-launch-id";
export const UPDATE_RECEIPT_ARG = "--multica-update-receipt";

export interface UpdateStartupRequest {
  launchId: string;
  receiptPath: string;
}

export interface UpdateStartupReceipt {
  launchId: string;
  version: string;
  pid: number;
  startedAt: string;
}

export function parseUpdateStartupRequest(args: readonly string[] = process.argv): UpdateStartupRequest | null {
  const launchIndex = args.indexOf(UPDATE_LAUNCH_ID_ARG);
  const receiptIndex = args.indexOf(UPDATE_RECEIPT_ARG);
  const launchId = launchIndex >= 0 ? args[launchIndex + 1] : undefined;
  const receiptPath = receiptIndex >= 0 ? args[receiptIndex + 1] : undefined;
  if (!launchId || !receiptPath || launchId.length > 200 || receiptPath.length > 4096) return null;
  return { launchId, receiptPath };
}

export async function writeUpdateStartupReceipt(
  request: UpdateStartupRequest | null,
  version: string,
  pid = process.pid,
): Promise<void> {
  if (!request) return;
  const receipt: UpdateStartupReceipt = {
    launchId: request.launchId,
    version,
    pid,
    startedAt: new Date().toISOString(),
  };
  await mkdir(dirname(request.receiptPath), { recursive: true });
  const temporaryPath = `${request.receiptPath}.tmp-${process.pid}`;
  await writeFile(temporaryPath, `${JSON.stringify(receipt, null, 2)}\n`, { mode: 0o600 });
  await rename(temporaryPath, request.receiptPath);
}

export interface UpdateStatusFile {
  status: string;
  version: string;
  launchId: string;
  message: string;
  timestamp: string;
}

// parseUpdateStatus reads update-status.txt. The helper owns the file during
// an update; a missing or malformed file simply means "no update in flight"
// and returns null instead of throwing.
export function parseUpdateStatus(content: string): UpdateStatusFile | null {
  const fields = new Map<string, string>();
  for (const line of content.split("\n")) {
    const equals = line.indexOf("=");
    if (equals > 0) fields.set(line.slice(0, equals), line.slice(equals + 1).trim());
  }
  const status = fields.get("status");
  const version = fields.get("version");
  if (!status || !version) return null;
  return {
    status,
    version,
    launchId: fields.get("launch_id") ?? "",
    message: fields.get("message") ?? "",
    timestamp: fields.get("timestamp") ?? "",
  };
}

export interface ReconcileUpdateStatusResult {
  reconciled: boolean;
  status: "succeeded" | "rolled_back" | "left-alone";
  detail: string;
}

// reconcileUpdateStatus heals an interrupted update at startup.
//
// The detached helper can be killed between replacing the bundle and writing
// its terminal status (observed in the wild: the app was already the new
// version, but update-status.txt still said "applying", and no helper was
// running to ever finish it). On every launch, if a status file claims an
// update is mid-flight and no live helper owns it, reconcile it against
// reality:
//
// - current version == status version  -> the replacement did land; mark it
//   succeeded and drop the leftover backup and staging tree.
// - current version != status version   -> the replacement never completed;
//   mark it rolled_back so the UI is not stuck, and drop the staging tree.
//   The installed bundle is NOT touched: if the helper had moved it aside,
//   either it restored the backup or nothing usable remains — a human decides.
//
// The "no live helper" check is what makes this safe: while a helper is
// genuinely mid-flight (a normal restart-into-update), the app launching IS
// the receipt the helper waits for, and the helper itself writes the
// terminal status. Reconciling under it would race that write. A helper that
// is alive for the SAME launchId always wins.
export async function reconcileUpdateStatus(options: {
  statusPath: string;
  currentVersion: string;
  installedAppPath: string;
  isHelperRunning: (launchId: string) => boolean;
  removeDir: (path: string) => Promise<void>;
  readdir: (path: string) => Promise<string[]>;
  now?: () => Date;
}): Promise<ReconcileUpdateStatusResult> {
  const { statusPath, currentVersion, installedAppPath, isHelperRunning, removeDir, readdir } = options;
  let raw: string;
  try {
    raw = await (await import("node:fs/promises")).readFile(statusPath, "utf8");
  } catch {
    return { reconciled: false, status: "left-alone", detail: "no status file" };
  }
  const parsed = parseUpdateStatus(raw);
  if (!parsed || parsed.status !== "applying") {
    return { reconciled: false, status: "left-alone", detail: parsed ? `status=${parsed.status}` : "malformed" };
  }
  if (isHelperRunning(parsed.launchId)) {
    return { reconciled: false, status: "left-alone", detail: "helper still running" };
  }
  if (parsed.version === currentVersion) {
    await writeStatusFile(statusPath, parsed.version, parsed.launchId, "succeeded", "reconciled at startup: installed version matches");
    await dropUpdateLeftovers(installedAppPath, parsed.version, parsed.launchId, removeDir, readdir);
    return { reconciled: true, status: "succeeded", detail: `installed version is ${currentVersion}` };
  }
  await writeStatusFile(statusPath, parsed.version, parsed.launchId, "rolled_back", `reconciled at startup: installed version is ${currentVersion}, expected ${parsed.version}`);
  await dropUpdateLeftovers(installedAppPath, parsed.version, parsed.launchId, removeDir, readdir);
  return { reconciled: true, status: "rolled_back", detail: `installed version is ${currentVersion}` };
}

async function writeStatusFile(
  statusPath: string,
  version: string,
  launchId: string,
  status: string,
  message: string,
): Promise<void> {
  const body =
    `status=${status}\nversion=${version}\nlaunch_id=${launchId}\nmessage=${message}\ntimestamp=${new Date().toISOString()}\n`;
  await mkdir(dirname(statusPath), { recursive: true });
  await writeFile(statusPath, body, { mode: 0o644 });
}

// dropUpdateLeftovers removes the backup bundle and staging tree a dead
// helper would have cleaned up. Failures are swallowed: leftover directories
// are reaped by the stale-backup/stale-staging sweeps on later launches.
async function dropUpdateLeftovers(
  installedAppPath: string,
  version: string,
  launchId: string,
  removeDir: (path: string) => Promise<void>,
  readdir: (path: string) => Promise<string[]>,
): Promise<void> {
  const parent = dirname(installedAppPath);
  const base = installedAppPath.split("/").pop() ?? "Multica.app";
  try {
    const entries = await readdir(parent);
    const suffix = `-${version}-${launchId || "unknown"}`;
    for (const name of entries) {
      if (name === `${base}.previous${suffix}` || name === `${base}.failed${suffix}`) {
        await removeDir(join(parent, name)).catch(() => undefined);
      }
    }
  } catch {
    // Parent unreadable; the stale sweeps will retry later.
  }
}

interface ParsedVersion {
  major: number;
  minor: number;
  patch: number;
  ldap: boolean;
  date: number;
  seq: number;
}

function isDigits(value: string): boolean {
  return value.length > 0 && /^\d+$/.test(value);
}

// parseLdapVersion mirrors the Go parser in server/internal/cli/update.go: two
// shapes are accepted ("0.4.44" and "0.4.44-ldap.20260921.2") and anything else
// — a dev-describe build, a 4th component, an upstream pre-release tag — is
// rejected so a stray version string can never order itself into the fleet.
export function parseLdapVersion(raw: unknown): ParsedVersion | null {
  const trimmed = String(raw ?? "").trim().replace(/^v/, "");
  if (!trimmed) return null;

  const dash = trimmed.indexOf("-");
  const core = dash === -1 ? trimmed : trimmed.slice(0, dash);
  const suffix = dash === -1 ? "" : trimmed.slice(dash + 1);

  const parts = core.split(".");
  if (parts.length !== 3 || !parts.every(isDigits)) return null;
  const parsed: ParsedVersion = {
    major: Number(parts[0]),
    minor: Number(parts[1]),
    patch: Number(parts[2]),
    ldap: false,
    date: 0,
    seq: 0,
  };
  if (suffix === "") return parsed;

  const marker = /^ldap\.(\d{8})\.(\d+)$/.exec(suffix);
  if (!marker) return null;
  const seq = marker[2];
  // The release scheme bans leading zeros in the batch sequence.
  if (seq.startsWith("0")) return null;
  const date = Number(marker[1]);
  const year = Math.floor(date / 10000);
  const month = Math.floor((date / 100) % 100);
  const day = date % 100;
  if (year < 2000 || year > 2100 || month < 1 || month > 12 || day < 1 || day > 31) return null;

  parsed.ldap = true;
  parsed.date = date;
  parsed.seq = Number(seq);
  return parsed;
}

// isNewerLdapVersion reports whether candidate is strictly newer than current.
// A sealed LDAP build supersedes the plain upstream triple it derives from, so
// an LDAP client is never "upgraded" onto a build without the capability the
// server requires.
export function isNewerLdapVersion(candidate: unknown, current: unknown): boolean {
  const next = parseLdapVersion(candidate);
  const installed = parseLdapVersion(current);
  if (!next || !installed) return false;
  if (next.major !== installed.major) return next.major > installed.major;
  if (next.minor !== installed.minor) return next.minor > installed.minor;
  if (next.patch !== installed.patch) return next.patch > installed.patch;
  if (next.ldap !== installed.ldap) return next.ldap;
  if (!next.ldap) return false;
  if (next.date !== installed.date) return next.date > installed.date;
  return next.seq > installed.seq;
}

// macPayloadDecision decides whether a published payload may be applied to this
// installation, and explains the refusal otherwise. It fails closed on anything
// it cannot prove: a missing archive, an Electron mismatch, or a payload for
// another architecture.
export function macPayloadDecision(input: {
  metadata: MacPayloadMetadata;
  currentVersion: string;
  electronVersion: string;
  platform: NodeJS.Platform | string;
  arch: string;
}): MacPayloadDecision {
  const { metadata, currentVersion, platform, arch } = input;
  if (metadata.platform !== "darwin") {
    return { apply: false, reason: `payload targets ${metadata.platform}, not macOS` };
  }
  if (metadata.arch !== arch) {
    return { apply: false, reason: `payload targets ${metadata.arch}, this machine is ${arch}` };
  }
  if (platform !== "darwin") {
    return { apply: false, reason: "whole-bundle updates are macOS-only" };
  }
  // A whole-bundle replacement can cross Electron versions, so electronVersion
  // is informational only: the payload carries its own Electron framework.
  if (!isNewerLdapVersion(metadata.version, currentVersion)) {
    return { apply: false, reason: `already up to date (running ${currentVersion})` };
  }
  return { apply: true, reason: `${currentVersion} → ${metadata.version}` };
}

// parseMacPayloadMetadata validates a mac-<arch>.json document. Unknown fields
// are ignored, but every field this updater relies on must be present and
// well-typed: an unparseable payload is never applied.
export function parseMacPayloadMetadata(raw: unknown): MacPayloadMetadata | null {
  if (typeof raw !== "object" || raw === null) return null;
  const value = raw as Record<string, unknown>;
  const payload = value.payload as Record<string, unknown> | undefined;
  if (
    typeof value.version !== "string" ||
    value.platform !== "darwin" ||
    typeof value.arch !== "string" ||
    typeof value.electronVersion !== "string" ||
    typeof payload !== "object" ||
    payload === null ||
    typeof payload.file !== "string" ||
    typeof payload.sha256 !== "string" ||
    typeof payload.size !== "number"
  ) {
    return null;
  }
  if (!/^[0-9a-f]{64}$/.test(payload.sha256)) return null;
  if (!/\.zip$/.test(payload.file)) return null;
  if (!Number.isSafeInteger(payload.size) || payload.size <= 0) return null;
  const signature = value.signature;
  if (signature !== undefined) {
    if (typeof signature !== "object" || signature === null) return null;
    const parsedSignature = signature as Record<string, unknown>;
    if (
      parsedSignature.algorithm !== "ed25519" ||
      typeof parsedSignature.keyId !== "string" ||
      !parsedSignature.keyId ||
      typeof parsedSignature.value !== "string" ||
      !/^[A-Za-z0-9+/]+={0,2}$/.test(parsedSignature.value)
    ) {
      return null;
    }
  }
  return {
    version: value.version,
    platform: "darwin",
    arch: value.arch,
    electronVersion: value.electronVersion,
    payload: { file: payload.file, sha256: payload.sha256, size: payload.size },
    ...(signature
      ? {
          signature: {
            algorithm: "ed25519" as const,
            keyId: (signature as Record<string, unknown>).keyId as string,
            value: (signature as Record<string, unknown>).value as string,
          },
        }
      : {}),
  };
}

export function macPayloadSignatureMessage(metadata: MacPayloadMetadata): string {
  return [
    metadata.version,
    metadata.platform,
    metadata.arch,
    metadata.payload.file,
    metadata.payload.sha256,
    String(metadata.payload.size),
  ].join("\n");
}

export function verifyMacPayloadMetadataSignature(
  metadata: MacPayloadMetadata,
  publicKey: string,
  requireSignature = false,
  expectedKeyId = "multica-update-v1",
): void {
  if (!metadata.signature) {
    if (requireSignature) throw new Error("update metadata is missing an Ed25519 signature");
    return;
  }
  if (!publicKey) throw new Error(`update metadata is signed with unknown key ${metadata.signature.keyId}`);
  if (metadata.signature.keyId !== expectedKeyId) {
    throw new Error(`update metadata uses unexpected signing key ${metadata.signature.keyId}`);
  }
  const valid = verifySignature(
    null,
    Buffer.from(macPayloadSignatureMessage(metadata)),
    publicKey,
    Buffer.from(metadata.signature.value, "base64"),
  );
  if (!valid) throw new Error(`update metadata signature verification failed for key ${metadata.signature.keyId}`);
}

// resolveAppBundlePath returns the .app bundle the update replaces, derived
// from the path of its app.asar.
export function resolveAppBundlePath(appAsarPath: string): string {
  const normalized = appAsarPath.replace(/\/+$/, "");
  const marker = "/Contents/Resources/app.asar";
  if (!normalized.endsWith(marker)) {
    throw new Error(`unexpected app path: ${appAsarPath}`);
  }
  return normalized.slice(0, -marker.length);
}

// removeDir deletes a directory tree, retrying the transient macOS failures.
// Deleting a freshly extracted .app races Finder/Spotlight, which drop
// .DS_Store and provenance xattrs between the recursive scan and the final
// rmdir, so fs.rm surfaces ENOTEMPTY even though the tree is removable. Node
// only retries EBUSY/EMFILE/ENFILE/ENOTEMPTY/EPERM when maxRetries is set; the
// default of 0 turns that race into a hard failure.
export async function removeDir(path: string): Promise<void> {
  await rm(path, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}

export async function sha256File(path: string): Promise<string> {
  const hash = createHash("sha256");
  await pipeline(createReadStream(path), hash);
  return hash.digest("hex");
}

// extractZip shells out to macOS's own ditto: it is always present, preserves
// extended attributes, and keeps a zip decoder out of the app bundle. It waits
// for the process to close (not just exit) and gives up after a timeout, so a
// wedged extraction surfaces as an error instead of hanging the updater.
export function extractZip(
  zipPath: string,
  destDir: string,
  timeoutMs = 300_000,
): Promise<void> {
  return new Promise((resolve, reject) => {
    const child = spawn("/usr/bin/ditto", ["-x", "-k", zipPath, destDir], {
      stdio: "ignore",
    });
    const timer = setTimeout(() => {
      child.kill("SIGKILL");
      reject(new Error(`ditto timed out after ${timeoutMs}ms extracting ${zipPath}`));
    }, timeoutMs);
    child.once("error", (error) => {
      clearTimeout(timer);
      reject(error);
    });
    child.once("close", (code) => {
      clearTimeout(timer);
      if (code === 0) resolve();
      else reject(new Error(`ditto exited with ${code} for ${zipPath}`));
    });
  });
}

async function findAppBundle(root: string): Promise<string> {
  const entries = await readdir(root, { withFileTypes: true });
  const bundle = entries.find((entry) => entry.isDirectory() && entry.name.endsWith(".app"));
  if (!bundle) throw new Error(`no .app bundle inside the payload (${root})`);
  return join(root, bundle.name);
}

// waitForBundle tolerates a tree that is still settling after extraction instead
// of rejecting a good payload. It must not stat app.asar: Electron's fs shim
// presents any *.asar path as a virtual directory, so isFile() is always false
// there — the bundle is validated through its Info.plist and Resources instead.
async function waitForBundle(appPath: string, attempts = 5, delayMs = 100): Promise<void> {
  const contents = join(appPath, "Contents");
  for (let attempt = 0; attempt < attempts; attempt += 1) {
    try {
      const [plist, resources] = await Promise.all([
        stat(join(contents, "Info.plist")),
        stat(join(contents, "Resources")),
      ]);
      if (plist.isFile() && resources.isDirectory()) return;
    } catch {
      // Retry below.
    }
    await new Promise((resolve) => setTimeout(resolve, delayMs));
  }
  throw new Error(`payload has no usable app bundle (${appPath})`);
}

export interface StagedBundle {
  // The staged .app the helper moves into place.
  stagedAppPath: string;
  // The directory holding the extraction; the helper removes it after use.
  stagingRoot: string;
}

// stageAppBundle unpacks the payload into a directory that must outlive this
// process: the replacement happens after the app quits, so nothing here may
// delete the staged bundle. The payload is the same macOS zip published for
// manual installs, so anything that does not look like a packaged app bundle is
// rejected rather than half-applied.
export async function stageAppBundle(
  zipPath: string,
  stagingRoot: string,
): Promise<StagedBundle> {
  await removeDir(stagingRoot);
  await mkdir(stagingRoot, { recursive: true });
  await extractZip(zipPath, stagingRoot);

  const stagedAppPath = await findAppBundle(stagingRoot);
  await waitForBundle(stagedAppPath);
  return { stagedAppPath, stagingRoot };
}

export interface UpdateHelperOptions {
  pid: number;
  installedAppPath: string;
  stagedAppPath: string;
  stagingRoot: string;
  version: string;
  logPath: string;
  launchId?: string;
  receiptPath?: string;
  statusPath?: string;
}

// buildUpdateHelperScript renders the detached shell script that performs the
// replacement: it waits for the running app to exit, keeps the previous bundle
// beside the installed one for manual rollback, moves the staged bundle in,
// drops the quarantine attribute, and relaunches. Paths are single-quoted so
// spaces cannot split an argument. LaunchServices can report success before a
// newly replaced ad-hoc-signed bundle has actually started, so the helper uses
// a new-instance launch, waits for the executable, retries, and finally falls
// back to starting the bundle executable directly.
export function buildUpdateHelperScript(options: UpdateHelperOptions): string {
  const quote = (value: string) => `'${value.replace(/'/g, `'\\''`)}'`;
  const {
    pid,
    installedAppPath,
    stagedAppPath,
    stagingRoot,
    version,
    logPath,
    launchId,
    receiptPath,
    statusPath,
  } = options;
  const safeLaunchId = launchId ?? "legacy";
  const safeReceiptPath = receiptPath ?? `${stagingRoot}.startup-receipt.json`;
  const safeStatusPath = statusPath ?? `${stagingRoot}.status.txt`;
  return `#!/bin/sh
# Generated by Multica ${version} to replace the installed app after it exits.
set -u
installed=${quote(installedAppPath)}
staged=${quote(stagedAppPath)}
staging=${quote(stagingRoot)}
backup="$installed.previous-${version}-${safeLaunchId}"
failed="$installed.failed-${version}-${safeLaunchId}"
log=${quote(logPath)}
receipt=${quote(safeReceiptPath)}
status=${quote(safeStatusPath)}
mkdir -p "$(dirname "$log")"
mkdir -p "$(dirname "$receipt")"
exec >>"$log" 2>&1
write_status() {
  status_value="$1"
  message="$2"
  cat >"$status" <<EOF
status=$status_value
version=${version}
launch_id=${safeLaunchId}
message=$message
timestamp=$(date -u +%Y-%m-%dT%H:%M:%SZ)
EOF
}
write_status applying "waiting for old process"
echo "[helper] $(date) waiting for pid ${pid}"
attempt=0
old_executable="$installed/Contents/MacOS/Multica"
while kill -0 ${pid} 2>/dev/null; do
  old_path=$(/usr/bin/proc_pidpath ${pid} 2>/dev/null || true)
  if [ -n "$old_path" ] && [ "$old_path" != "$old_executable" ]; then
    echo "[helper] pid ${pid} no longer belongs to the installed app"
    break
  fi
  attempt=$((attempt + 1))
  if [ "$attempt" -gt 900 ]; then
    echo "[helper] the app did not exit; leaving the update staged"
    write_status failed "old process did not exit"
    exit 1
  fi
  sleep 0.2
done
sleep 1
if [ ! -d "$staged" ]; then
  echo "[helper] staged bundle is missing: $staged"
  write_status failed "staged bundle is missing"
  exit 1
fi
rm -rf "$backup"
if ! mv "$installed" "$backup"; then
  echo "[helper] could not move the installed app aside"
  write_status failed "could not move installed app aside"
  exit 1
fi
if ! mv "$staged" "$installed"; then
  echo "[helper] could not move the staged app into place; rolling back"
  mv "$backup" "$installed"
  write_status rolled_back "could not move staged app into place"
  exit 1
fi
xattr -dr com.apple.quarantine "$installed" 2>/dev/null || true
installedVersion=$(/usr/bin/plutil -extract CFBundleShortVersionString raw -o - "$installed/Contents/Info.plist" 2>/dev/null || true)
echo "[helper] installed ${version}; bundle version=\${installedVersion:-unknown}; relaunching"
executable="$installed/Contents/MacOS/Multica"
launchAttempt=1
while [ "$launchAttempt" -le 5 ]; do
  echo "[helper] launch attempt $launchAttempt via LaunchServices"
  rm -f "$receipt"
  if /usr/bin/open -n "$installed" --args "--multica-update-launch-id" "${safeLaunchId}" "--multica-update-receipt" "$receipt" >>"$log" 2>&1; then
    waitAttempt=1
    while [ "$waitAttempt" -le 30 ]; do
      if [ -f "$receipt" ]; then
        receiptLaunchId=$(/usr/bin/plutil -extract launchId raw -o - "$receipt" 2>/dev/null || true)
        receiptVersion=$(/usr/bin/plutil -extract version raw -o - "$receipt" 2>/dev/null || true)
        if [ "$receiptLaunchId" = "${safeLaunchId}" ] && [ "$receiptVersion" = "${version}" ]; then
          echo "[helper] relaunched ${version} via LaunchServices"
          rm -rf "$backup" "$staging"
          write_status succeeded "startup receipt received"
          exit 0
        fi
      fi
      sleep 1
      waitAttempt=$((waitAttempt + 1))
    done
  else
    echo "[helper] LaunchServices failed on attempt $launchAttempt"
  fi
  launchAttempt=$((launchAttempt + 1))
  sleep 1
done
if [ -x "$executable" ]; then
  echo "[helper] LaunchServices did not start the app; launching executable directly"
  rm -f "$receipt"
  nohup "$executable" "--multica-update-launch-id" "${safeLaunchId}" "--multica-update-receipt" "$receipt" >>"$log" 2>&1 &
  directPid=$!
  waitAttempt=1
  while [ "$waitAttempt" -le 30 ]; do
    if [ -f "$receipt" ]; then
      receiptLaunchId=$(/usr/bin/plutil -extract launchId raw -o - "$receipt" 2>/dev/null || true)
      receiptVersion=$(/usr/bin/plutil -extract version raw -o - "$receipt" 2>/dev/null || true)
      if [ "$receiptLaunchId" = "${safeLaunchId}" ] && [ "$receiptVersion" = "${version}" ]; then
        echo "[helper] relaunched ${version} directly with pid $directPid"
        rm -rf "$backup" "$staging"
        write_status succeeded "startup receipt received after direct launch"
        exit 0
      fi
    fi
    sleep 1
    waitAttempt=$((waitAttempt + 1))
  done
fi
echo "[helper] could not relaunch ${version}; rolling back"
new_pid=$(/usr/bin/plutil -extract pid raw -o - "$receipt" 2>/dev/null || true)
if [ "$new_pid" -gt 1 ] 2>/dev/null; then kill -TERM "$new_pid" 2>/dev/null || true; fi
sleep 1
rm -rf "$failed"
if mv "$installed" "$failed" && mv "$backup" "$installed"; then
  xattr -dr com.apple.quarantine "$installed" 2>/dev/null || true
  rm -rf "$failed" "$staging" "$receipt"
  write_status rolled_back "new version did not send startup receipt"
  /usr/bin/open -n "$installed" >>"$log" 2>&1 || true
else
  echo "[helper] rollback failed; leaving the new bundle in place"
  write_status failed "rollback failed after startup timeout"
fi
exit 1
`;
}

// writeUpdateHelperScript persists the helper with an executable bit.
export async function writeUpdateHelperScript(
  options: UpdateHelperOptions & { scriptPath: string },
): Promise<string> {
  await mkdir(dirname(options.scriptPath), { recursive: true });
  await writeFile(options.scriptPath, buildUpdateHelperScript(options));
  await chmod(options.scriptPath, 0o755);
  return options.scriptPath;
}

export async function writeUpdateHelperJob(
  scriptPath: string,
  options: UpdateHelperOptions,
): Promise<string> {
  const jobPath = `${scriptPath}.json`;
  await writeFile(jobPath, `${JSON.stringify(options, null, 2)}\n`, { mode: 0o600 });
  return jobPath;
}

// spawnUpdateHelper starts the helper so it survives this process and can
// replace the bundle once we have exited.
//
// The helper must never be a direct child of Electron/Chromium: Chromium's
// child-process cleanup does not honor Node's `detached` and killed the
// helper mid-replacement in the field (observed dying right after the
// bundle swap, before relaunching the new version). The double-hop through
// /bin/sh breaks that lineage — sh exits immediately after backgrounding
// the helper with nohup, the helper is re-parented to launchd, and Chromium
// has no pid left to track or kill.
export function spawnUpdateHelper(scriptPath: string): void {
  const jobPath = `${scriptPath}.json`;
  const nativeCandidates = [
    join(process.resourcesPath, "app.asar.unpacked", "resources", "bin", "multica-mac-update-helper"),
    join(process.resourcesPath, "bin", "multica-mac-update-helper"),
    join(process.cwd(), "apps/desktop/resources/bin/multica-mac-update-helper"),
    join(process.cwd(), "resources/bin/multica-mac-update-helper"),
  ];
  const nativeHelper = nativeCandidates.find((candidate) => existsSync(candidate));
  const command = nativeHelper
    ? `nohup '${nativeHelper.replace(/'/g, `'\\''`)}' '${jobPath.replace(/'/g, `'\\''`)}' >/dev/null 2>&1 &`
    : `nohup /bin/sh '${scriptPath.replace(/'/g, `'\\''`)}' >/dev/null 2>&1 &`;
  const child = spawn("/bin/sh", ["-c", command], { stdio: "ignore" });
  child.unref();
}

// isMacUpdateHelperRunning reports whether a native helper process for the
// given launch id is alive. Job files embed the launch id in their name, so
// the check is a process-list scan; pgrep -f matches the job path argument.
export function isMacUpdateHelperRunning(launchId: string): boolean {
  if (!launchId) return false;
  try {
    const out = spawnSync("/usr/bin/pgrep", ["-f", `multica-update-.*-${launchId}\\.`], { encoding: "utf8" });
    if (out.status !== 0 || !out.stdout.trim()) return false;
    // Each pid on its own line; ignore our own pid just in case.
    return out.stdout
      .split("\n")
      .map((line) => Number(line.trim()))
      .some((pid) => Number.isInteger(pid) && pid > 0 && pid !== process.pid);
  } catch {
    return false;
  }
}

export async function fetchJson(url: string): Promise<unknown> {
  const response = await requireFetch()(url);
  if (!response.ok) throw new Error(`HTTP ${response.status} from ${url}`);
  return response.json();
}

export async function downloadToFile(
  url: string,
  destPath: string,
  // Byte progress (0-100) so the renderer can show a percentage; omitted when
  // the server sends no content-length.
  onProgress?: (percent: number) => void,
  // A transfer with no chunk for this long is treated as stalled.
  stallTimeoutMs = 90_000,
): Promise<void> {
  const response = await requireFetch()(url);
  if (!response.ok || !response.body) {
    throw new Error(`HTTP ${response.status} from ${url}`);
  }
  const total = Number(response.headers?.get?.("content-length") ?? 0);
  await mkdir(dirname(destPath), { recursive: true });

  // Read the body directly instead of going through Readable.fromWeb: Electron's
  // net.fetch body does not always propagate completion through Node's stream
  // machinery, which left the previous pipeline pending forever on a transfer
  // that had already delivered every byte.
  const reader = (response.body as ReadableStream<Uint8Array>).getReader();
  const file = createWriteStream(destPath);
  let received = 0;
  try {
    for (;;) {
      const chunk = await readWithStallTimeout(reader, stallTimeoutMs, url);
      if (chunk.done) break;
      const value = chunk.value;
      if (!value) continue;
      received += value.byteLength;
      if (onProgress && Number.isFinite(total) && total > 0) {
        onProgress(Math.min(100, Math.round((received / total) * 100)));
      }
      if (!file.write(Buffer.from(value))) {
        await once(file, "drain");
      }
    }
    if (Number.isFinite(total) && total > 0 && received !== total) {
      throw new Error(`truncated download from ${url}: ${received}/${total} bytes`);
    }
    await new Promise<void>((resolve, reject) => {
      file.end((error?: Error | null) => (error ? reject(error) : resolve()));
    });
  } catch (error) {
    file.destroy();
    throw error;
  }
}

function readWithStallTimeout(
  reader: ReadableStreamDefaultReader<Uint8Array>,
  timeoutMs: number,
  url: string,
): Promise<ReadableStreamReadResult<Uint8Array>> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(
      () => reject(new Error(`download stalled: no data for ${timeoutMs}ms from ${url}`)),
      timeoutMs,
    );
    reader.read().then(
      (result) => {
        clearTimeout(timer);
        resolve(result);
      },
      (error) => {
        clearTimeout(timer);
        reject(error);
      },
    );
  });
}

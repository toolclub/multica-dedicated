import { app } from "electron";
import { MANAGED_DISTRIBUTION } from "../shared/distribution-policy";
import { configFromServerAddress, DEFAULT_SERVER_ADDRESS } from "../shared/server-address";
import { mkdir, open, readFile, rename, rm } from "fs/promises";
import { randomUUID } from "crypto";
import { dirname, join } from "path";
import {
  DEFAULT_RUNTIME_CONFIG,
  parseRuntimeConfig,
  runtimeConfigFromDevEnv,
  type RuntimeConfig,
  type RuntimeConfigEnv,
  type RuntimeConfigResult,
} from "../shared/runtime-config";

export async function loadRuntimeConfig(options: {
  isDev: boolean;
  env: RuntimeConfigEnv;
  configPath?: string;
}): Promise<RuntimeConfigResult> {
  if (options.isDev) {
    try {
      return { ok: true, config: runtimeConfigFromDevEnv(options.env) };
    } catch (err) {
      return { ok: false, error: { message: errorMessage(err) } };
    }
  }

  const configPath = options.configPath ?? desktopConfigPath();
  try {
    const raw = await readFile(configPath, "utf-8");
    return { ok: true, config: parseRuntimeConfig(raw) };
  } catch (err) {
    if (isMissingFileError(err)) {
      if (MANAGED_DISTRIBUTION) return { ok: true, config: configFromServerAddress(DEFAULT_SERVER_ADDRESS) };
      return { ok: true, config: { ...DEFAULT_RUNTIME_CONFIG } };
    }
    return {
      ok: false,
      error: {
        message: `Invalid ${configPath}: ${errorMessage(err)}`,
      },
    };
  }
}

// Stage first so a write/permission failure cannot sign the user out. The old
// file remains intact until credential cleanup succeeds and rename commits it.
export async function stageRuntimeConfigFile(configPath: string, config: RuntimeConfig) {
  const validated = parseRuntimeConfig(JSON.stringify(config));
  await mkdir(dirname(configPath), { recursive: true, mode: 0o700 });
  const temporaryPath = `${configPath}.${randomUUID()}.tmp`;
  try {
    const file = await open(temporaryPath, "wx", 0o600);
    try {
      await file.writeFile(`${JSON.stringify(validated, null, 2)}\n`, "utf-8");
      await file.sync();
    } finally { await file.close(); }
  } catch (error) {
    await rm(temporaryPath, { force: true });
    throw error;
  }
  return {
    commit: () => rename(temporaryPath, configPath),
    discard: () => rm(temporaryPath, { force: true }),
  };
}

export function desktopConfigPath(): string {
  return join(app.getPath("home"), ".multica", "desktop.json");
}

function isMissingFileError(err: unknown): boolean {
  return Boolean(
    err &&
      typeof err === "object" &&
      "code" in err &&
      (err as NodeJS.ErrnoException).code === "ENOENT",
  );
}

function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

export type { RuntimeConfig, RuntimeConfigResult };

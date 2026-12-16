import { configFromServerAddress } from "../shared/server-address";
import type { RuntimeConfig } from "../shared/runtime-config";

export interface ServerSwitchDependencies {
  stage: (config: RuntimeConfig) => Promise<{ commit: () => Promise<void>; discard: () => Promise<void> }>;
  clearDaemon: () => Promise<void>;
  revokeSession: () => Promise<void>;
  clearBrowserSession: () => Promise<void>;
  relaunch: () => void;
}

// No endpoint is made active until both the daemon and browser credentials
// have been cleared. In particular, an offline old server cannot send its
// credentials to the new endpoint, or prevent correcting a mistyped address.
export async function switchServer(value: unknown, deps: ServerSwitchDependencies): Promise<void> {
  const config = configFromServerAddress(value);
  const staged = await deps.stage(config);
  try {
    await deps.clearDaemon();
    await deps.revokeSession();
    await deps.clearBrowserSession();
    await staged.commit();
    deps.relaunch();
  } finally {
    await staged.discard();
  }
}

// Electron otherwise replays a cold-start auth link against the new server.
export function serverSwitchRelaunchArgs(argv: string[]): string[] {
  return argv.slice(1).filter((arg) => !arg.toLowerCase().startsWith("multica://"));
}

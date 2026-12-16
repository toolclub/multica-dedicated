import { execFile } from "node:child_process";

// Probe only the explicit bundled executable. Managed clients must never
// recover by executing a different cached, downloaded, or ambient CLI.
export async function resolveBundledCli(
  path: string,
): Promise<{ path: string; version: string } | null> {
  try {
    const stdout = await new Promise<string>((resolve, reject) => {
      execFile(path, ["version", "--output", "json"], { timeout: 5_000 }, (error, output) => {
        if (error) reject(error);
        else resolve(output);
      });
    });
    const result: unknown = JSON.parse(stdout);
    if (result && typeof result === "object" && "version" in result &&
        typeof result.version === "string" && result.version.trim()) {
      return { path, version: result.version };
    }
  } catch {
    // The caller reports cli_not_found and offers reinstall guidance.
  }
  return null;
}

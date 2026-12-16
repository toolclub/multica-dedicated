import { execFileSync } from "node:child_process";
import { chmodSync, mkdirSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const scriptDir = dirname(fileURLToPath(import.meta.url));
const desktopRoot = resolve(scriptDir, "..");
const source = resolve(desktopRoot, "src/main/mac-update-helper.swift");
const output = resolve(desktopRoot, "resources/bin/multica-mac-update-helper");
const arch = process.argv[2] ?? "arm64";
const target = arch === "x64" ? "x86_64-apple-macos12.0" : "arm64-apple-macos12.0";

mkdirSync(dirname(output), { recursive: true });
try { chmodSync(output, 0o644); } catch { /* absent on a clean tree */ }
try {
  execFileSync("swiftc", ["-O", "-target", target, "-o", output, source], { stdio: "inherit" });
  chmodSync(output, 0o755);
  console.log(`[package] built native macOS update helper → ${output}`);
} catch (error) {
  if (arch !== "x64") throw error;
  try { await import("node:fs/promises").then(({ rm }) => rm(output, { force: true })); } catch { /* best effort cleanup */ }
  console.warn(
    "[package] could not cross-build the x64 native helper on this host; " +
      "the Intel release runner must build it. The shell helper remains the local fallback.",
  );
}

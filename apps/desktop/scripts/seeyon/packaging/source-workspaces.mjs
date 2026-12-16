import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";

export function sourceWorkspaceDependencies(desktopRoot) {
  const manifest = JSON.parse(readFileSync(join(desktopRoot, "package.json"), "utf8"));
  return Object.entries({ ...manifest.dependencies, ...manifest.optionalDependencies })
    .filter(([, version]) => typeof version === "string" && version.startsWith("workspace:"))
    .map(([name]) => name);
}

export function assertBundledWorkspaces(desktopRoot) {
  const workspaces = sourceWorkspaceDependencies(desktopRoot);
  const files = [];
  function inspect(directory) {
    for (const entry of readdirSync(directory, { withFileTypes: true })) {
      const path = join(directory, entry.name);
      if (entry.isDirectory()) inspect(path);
      else if (/\.(?:c|m)?js$/.test(entry.name)) {
        files.push(path);
        const code = readFileSync(path, "utf8");
        const references = /\b(?:require|__require|import)\s*\(\s*["']([^"']+)["']|\b(?:from|import)\s*["']([^"']+)["']/g;
        for (const match of code.matchAll(references)) {
          const id = match[1] ?? match[2];
          if (workspaces.some((name) => id === name || id.startsWith(`${name}/`))) {
            throw new Error(`Unbundled source workspace dependency ${id} in ${path}`);
          }
        }
      }
    }
  }
  for (const process of ["main", "preload"]) {
    const previous = files.length;
    inspect(join(desktopRoot, "out", process));
    if (files.length === previous) throw new Error(`Missing ${process} JavaScript bundle`);
  }
  return files;
}

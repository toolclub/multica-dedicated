import { existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";

// The docs export is baked into the image at an absolute path (see
// Dockerfile.web), but the standalone server runs with its cwd set to the app
// directory (e.g. /app/apps/web), not the image root -- resolving against cwd
// alone made every docs URL 404. Prefer an explicit DOCS_STATIC_DIR, then walk
// up a few levels to find the directory, and only then fall back.
export function resolveDocsRoot(
  cwd = process.cwd(),
  configured = process.env.DOCS_STATIC_DIR,
): string {
  const explicit = configured?.trim();
  if (explicit) return resolve(explicit);
  let dir = cwd;
  for (let depth = 0; depth < 4; depth += 1) {
    const candidate = join(dir, "docs-static");
    if (existsSync(candidate)) return candidate;
    const parent = dirname(dir);
    if (parent === dir) break;
    dir = parent;
  }
  return join(cwd, "docs-static");
}

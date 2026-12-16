import { prefersMarkdown } from "@multica/core/ai-traffic";
import { existsSync, statSync } from "node:fs";
import { readFile } from "node:fs/promises";
import { extname, join, normalize, resolve } from "node:path";
import type { NextRequest } from "next/server";

import { resolveDocsRoot } from "../../../lib/docs-static";

// The docs site is a static export (apps/docs, basePath /docs) baked into this
// image at ./docs-static. Next serves public/ by exact path — it does no
// directory-index or trailing-slash handling — so a mounted export 308s and
// 404s. This handler resolves the file itself.
export const runtime = "nodejs";
export const dynamic = "force-dynamic";

const ROOT = resolveDocsRoot();

const CONTENT_TYPES: Record<string, string> = {
  ".md": "text/markdown; charset=utf-8",
  ".html": "text/html; charset=utf-8",
  ".txt": "text/plain; charset=utf-8",
  ".json": "application/json; charset=utf-8",
  ".xml": "application/xml; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".mjs": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".map": "application/json; charset=utf-8",
  ".svg": "image/svg+xml",
  ".png": "image/png",
  ".jpg": "image/jpeg",
  ".jpeg": "image/jpeg",
  ".gif": "image/gif",
  ".webp": "image/webp",
  ".ico": "image/x-icon",
  ".woff": "font/woff",
  ".woff2": "font/woff2",
  ".ttf": "font/ttf",
  ".wasm": "application/wasm",
};

// Resolve a request path to a file inside ROOT, trying the common static-export
// shapes: the literal file, "<name>.html", and a directory index. Refuses any
// path that escapes ROOT.
function resolveFile(relative: string): string | null {
  const cleaned = normalize(relative).replace(/^(\.\.[/\\])+/, "").replace(/^[/\\]+/, "");
  const target = resolve(ROOT, cleaned);
  if (target !== ROOT && !target.startsWith(ROOT + "/")) return null;
  for (const candidate of [
    target,
    `${target}.html`,
    join(target, "index.html"),
    join(target, "index.txt"),
  ]) {
    if (existsSync(candidate) && statSync(candidate).isFile()) return candidate;
  }
  return null;
}

export async function GET(
  request: NextRequest,
  context: { params: Promise<{ path?: string[] }> },
) {
  const { path } = await context.params;
  const parts = [...(path ?? [])];
  const filename = parts.at(-1) ?? "";
  const markdown = /\.mdx?$/.test(filename) ||
    (!filename.includes(".") && prefersMarkdown(request.headers.get("accept")));
  const localized = ["en", "zh", "zh-Hant", "ko", "ja", "fr", "pt-BR"].includes(parts[0] ?? "");
  const relative = parts.join("/");
  let exported = relative;
  if (markdown) {
    const lang = localized ? parts.shift() : "en";
    if (parts.length) parts[parts.length - 1] = filename.replace(/\.mdx?$/, "");
    if (parts.at(-1) === "index") parts.pop();
    exported = [lang, "llms.mdx", ...parts, "index.md"].join("/");
  }
  // The export has no root index (i18n puts the home under /en); send the
  // bare /docs to the English home.
  if (relative === "" && !markdown) {
    // A relative Location: the request URL this handler sees carries the
    // container's bind address, so an absolute redirect would leak
    // http://0.0.0.0:3000 to the browser.
    return new Response(null, { status: 308, headers: { location: "/docs/en/", vary: "Accept" } });
  }
  const file = resolveFile(exported) ?? (!localized && !markdown ? resolveFile(`en/${relative}`) : null);
  if (!file) {
    return new Response("Not found", { status: 404 });
  }
  const body = await readFile(file);
  const type = CONTENT_TYPES[extname(file).toLowerCase()] ?? "application/octet-stream";
  // Hashed _next assets are immutable; pages get a short cache so a rebuild
  // lands promptly.
  const cacheControl = file.includes("/_next/")
    ? "public, max-age=31536000, immutable"
    : "public, max-age=300";
  return new Response(new Uint8Array(body), {
    headers: { "content-type": type, "cache-control": cacheControl, vary: "Accept" },
  });
}

// @vitest-environment node
import { describe, expect, it } from "vitest";
import { packageImagePreview } from "./package-image";
import { packageSchema } from "./schema";
const content = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a1ioAAAAASUVORK5CYII=";
const image = { path: "skills/example/assets/diagram.png", content, encoding: "base64" as const, sha256: "sha" };
const base = { format: "seeyon.agent-package/v2", agent: { description: "", instructions: "", recommended_provider: "codex" }, requirements: { product_line: "v8", compose_version: "1", node_major: 18 }, files: [image] };
describe("raster package contract", () => {
  const raster = (path: string, bytes: number[]) => ({ ...image, path, content: Buffer.from(bytes).toString("base64") });
  const ascii = (text: string) => Array.from(text, (c) => c.charCodeAt(0));
  const fixtures = [
    { path: "diagram.png", bytes: [...Buffer.from(content, "base64")], corrupt: 12 },
    { path: "diagram.jpeg", bytes: [255, 216, 255, 255, 217], corrupt: 4 },
    { path: "diagram.gif", bytes: [...ascii("GIF89a"), 0, 0, 0, 0, 0, 0, 0, 59], corrupt: 13 },
    { path: "diagram.webp", bytes: [...ascii("RIFF"), 12, 0, 0, 0, ...ascii("WEBPVP8L"), 0, 0, 0, 0], corrupt: 4 },
  ];
  it.each(fixtures)("accepts required raster structure for $path and rejects corruption", ({ path, bytes, corrupt }) => {
    expect(packageImagePreview(raster(path, bytes))).not.toBeNull();
    const invalid = [...bytes]; invalid[corrupt] = 1;
    expect(packageImagePreview(raster(path, invalid))).toBeNull();
    expect(packageImagePreview(raster(path, bytes.slice(0, 4)))).toBeNull();
  });
  it("accepts v2 image and preserves its encoding", () => {
    expect(packageSchema.parse(base).files[0]?.encoding).toBe("base64");
    expect(packageImagePreview(image)?.url).toBe(`data:image/png;base64,${content}`);
  });
  it("preserves old text and rejects v1 binary and unknown encoding", () => {
    expect(packageSchema.safeParse({ ...base, format: "seeyon.agent-package/v1", files: [{ path: "skills/example/SKILL.md", content: "text", sha256: "sha" }] }).success).toBe(true);
    expect(packageSchema.safeParse({ ...base, format: "seeyon.agent-package/v1" }).success).toBe(false);
    expect(packageSchema.safeParse({ ...base, files: [{ ...image, encoding: "gzip" }] }).success).toBe(false);
  });
  it.each(["diagram.svg", "run.js", "wrong.jpg"])("rejects dangerous or mismatched extension %s", (path) => {
    expect(packageImagePreview({ ...image, path })).toBeNull();
  });
  it("rejects malformed, noncanonical and oversized base64", () => {
    for (const value of ["<svg/>", content + "\n", "iVBORw0KGgp=", "AAAA".repeat(1398102)]) expect(packageImagePreview({ ...image, content: value })).toBeNull();
  });
});

it("accepts separate workspace entry and capability file budgets", () => {
  const file = { content: "# Reviewed entry", sha256: "sha" };
  const entries = Array.from({ length: 1024 }, (_, i) => ({ ...file, path: `knowledge/entries/${i.toString(16).padStart(64, "0")}.md` }));
  const others = Array.from({ length: 200 }, (_, i) => ({ ...file, path: `skills/example/${i}.md` }));
  const accepts = (files: typeof entries) => packageSchema.safeParse({ ...base, files }).success;
  expect(accepts([...entries, ...others])).toBe(true);
  expect(accepts([...entries, entries[0]!])).toBe(false);
  expect(accepts([...others, { ...file, path: "knowledge/entries/arbitrary.md" }])).toBe(false);
});

// @vitest-environment node
import { describe, expect, it } from "vitest";
import { existingDocumentMemory, memoryDocumentInput, memoryImportFailure, parseMemoryDocument } from "./memory-document";
import type { AgentMemory } from "./memory";

const bytes = (value: string) => new TextEncoder().encode(value);
describe("memory documents", () => {
  it("preserves UTF-8 Markdown content and derives only the title", () => {
    const result = parseMemoryDocument("经验.MD", bytes("# 方法\r\n\r\n  original  \n"));
    expect(result.document).toEqual({ filename: "经验.MD", title: "经验", content: "# 方法\r\n\r\n  original  \n" });
    expect(memoryDocumentInput(result.document!)).toMatchObject({ kind: "experience", loadMode: "on_demand", status: "active" });
  });
  it.each(["test.skill", "archive.zip", "script.sh", "notes.md.exe", "notes.pdf"])("rejects non-document %s", (filename) => {
    expect(parseMemoryDocument(filename, bytes("hello"))).toEqual({ error: "unsupported" });
  });
  it("checks byte limits without truncating multibyte content", () => {
    expect(parseMemoryDocument("a.txt", bytes("a".repeat(32768))).document?.content.length).toBe(32768);
    expect(parseMemoryDocument("a.md", bytes("中".repeat(11000)))).toEqual({ error: "too_large" });
  });
  it("rejects invalid UTF-8, binary controls, empty files and invalid titles", () => {
    expect(parseMemoryDocument("a.txt", new Uint8Array([0xff]))).toEqual({ error: "invalid_utf8" });
    expect(parseMemoryDocument("a.md", bytes("a\0b"))).toEqual({ error: "invalid_text" });
    expect(parseMemoryDocument("a.md", bytes(" \n\t"))).toEqual({ error: "empty" });
    expect(parseMemoryDocument(".md", bytes("body"))).toEqual({ error: "invalid_title" });
    expect(parseMemoryDocument("🧠".repeat(161) + ".md", bytes("body"))).toEqual({ error: "invalid_title" });
    expect(parseMemoryDocument("🧠".repeat(160) + ".md", bytes("body")).error).toBeUndefined();
  });
  it("does not reconcile an inherited public entry as a private import", () => {
    const document = { filename: "Guide.md", title: "Guide", content: "Body" };
    const publicEntry = { scope: "listing", listingId: "listing", title: "Guide", content: "Body", kind: "experience" } as AgentMemory;
    expect(existingDocumentMemory([publicEntry], { agentId: "agent" }, document)).toBeUndefined();
    expect(existingDocumentMemory([publicEntry], { listingId: "listing" }, document)).toBe(publicEntry);
  });
  it("keeps ambiguous saves on the request recovery path", () => {
    expect(memoryImportFailure({ status: 400 })).toBe("failed");
    for (const error of [new Error("network"), { status: 408 }, { status: 429 }, { status: 500 }, new Error("invalid_memory_response")]) {
      expect(memoryImportFailure(error)).toBe("uncertain");
    }
  });
});

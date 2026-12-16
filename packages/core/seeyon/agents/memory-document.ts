import type { AgentMemory, MemoryInput, MemoryScope } from "./memory";

export const memoryDocumentByteLimit = 32 * 1024;
export const memoryDocumentBatchLimit = 20;
export type MemoryDocumentError =
  | "unsupported"
  | "too_large"
  | "invalid_utf8"
  | "empty"
  | "invalid_text"
  | "invalid_title";

export type MemoryDocument = {
  filename: string;
  title: string;
  content: string;
};

export function parseMemoryDocument(
  filename: string,
  bytes: Uint8Array,
): { document: MemoryDocument; error?: never } | { error: MemoryDocumentError; document?: never } {
  if (!/\.(?:md|markdown|txt)$/i.test(filename)) return { error: "unsupported" };
  if (bytes.byteLength > memoryDocumentByteLimit) return { error: "too_large" };
  let content: string;
  try {
    content = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    return { error: "invalid_utf8" };
  }
  if (!content.trim()) return { error: "empty" };
  if ([...content].some((character) => {
    const code = character.charCodeAt(0);
    return code < 32 && code !== 9 && code !== 10 && code !== 13;
  })) {
    return { error: "invalid_text" };
  }
  const title = filename.replace(/\.(?:md|markdown|txt)$/i, "").trim();
  if (!title || [...title].length > 160) return { error: "invalid_title" };
  return { document: { filename, title, content } };
}

export function memoryDocumentInput(document: MemoryDocument): MemoryInput {
  return {
    kind: "experience",
    title: document.title,
    content: document.content,
    summary: "",
    category: "",
    tags: [],
    projectId: "",
    taskType: "",
    loadMode: "on_demand",
    status: "active",
  };
}

export function memoryInScope(memory: AgentMemory, scope: MemoryScope) {
  return scope.listingId
    ? memory.scope === "listing" && memory.listingId === scope.listingId
    : memory.scope === "agent" && memory.agentId === scope.agentId;
}

export function existingDocumentMemory(
  items: AgentMemory[],
  scope: MemoryScope,
  document: MemoryDocument,
) {
  return items.find(
    (item) => memoryInScope(item, scope) && item.kind === "experience" &&
      item.title === document.title && item.content === document.content,
  );
}

// A transport failure may have committed. Keep the original request ID on retry.
export function memoryImportFailure(error: unknown): "failed" | "uncertain" {
  if (error && typeof error === "object" && "status" in error &&
    typeof error.status === "number" && error.status >= 400 && error.status < 500 &&
    error.status !== 408 && error.status !== 429) return "failed";
  return "uncertain";
}

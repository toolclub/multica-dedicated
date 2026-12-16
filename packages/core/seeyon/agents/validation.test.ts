// @vitest-environment node
import { describe, it, expect, vi } from "vitest";
import {
  selectionError,
  suggestAgentName,
  operationAction,
} from "./validation";
import {
  operationSchema,
  listingListSchema,
  type PlazaSelection,
} from "./schema";
import { parseWithFallback, setSchemaLogger } from "../../api/schema";
const selection: PlazaSelection = {
  workspaceId: "w",
  runtimeId: "r",
  sourceAgentId: "a",
  name: "Helper",
  localRoot: "/workspace/product",
  productLine: "v8",
  requestKey: "id",
  installMode: "existing",
};
describe("plaza input validation", () => {
  it.each(["/workspace/中文", "C:\\Work\\project", "D:/workspace"])(
    "allows target-machine absolute paths: %s",
    (localRoot) =>
      expect(selectionError({ ...selection, localRoot }, "install")).toBeNull(),
  );
  it.each([".", "~/project", "relative/path", "/", "/workspace\nsecret"])(
    "rejects ambiguous path: %s",
    (localRoot) =>
      expect(selectionError({ ...selection, localRoot }, "install")).toBe(
        "absolute_workspace_root_required",
      ),
  );
  it("requires new-workspace identity but permits reuse in existing workspaces", () => {
    expect(
      selectionError({ ...selection, installMode: "new" }, "install"),
    ).toBe("gitlab_identity_required");
    expect(selectionError(selection, "install")).toBeNull();
    expect(
      selectionError(selection, "install", {
        server: "https://git.example",
        user: "me",
        token: "",
      }),
    ).toBe("gitlab_identity_incomplete");
  });
  it.each([
    "file:///private",
    "https://me:secret@git.example",
    "https://git.example?token=x",
    "invalid",
  ])("rejects embedded credentials/non-HTTP URLs: %s", (server) =>
    expect(
      selectionError(selection, "install", { server, user: "me", token: "t" }),
    ).toBe("invalid_gitlab_server"),
  );
  it("requires source ownership selection and valid names", () => {
    expect(
      selectionError({ ...selection, productLine: "" }, "export"),
    ).toBeNull();
    expect(selectionError({ ...selection, sourceAgentId: "" }, "export")).toBe(
      "source_agent_required",
    );
    expect(selectionError({ ...selection, name: " " }, "export")).toBe(
      "invalid_name",
    );
    expect(
      selectionError({ ...selection, name: "a".repeat(65) }, "export"),
    ).toBe("invalid_name");
    expect(selectionError({ ...selection, runtimeId: "" }, "export")).toBe(
      "runtime_required",
    );
  });
  it("suggests a new normalized nonconflicting name", () => {
    expect(suggestAgentName("Engineer", ["Ｅngineer", "Engineer 2"])).toBe(
      "Engineer 3",
    );
    expect(suggestAgentName("Engineer", [])).toBe("Engineer");
  });
});
describe("plaza schema and completion semantics", () => {
  it("does not treat installation receipt, unknown state, or queued work as completion", () => {
    expect(operationAction("installed")).toBe("register");
    expect(operationAction("future_done")).toBe("none");
    expect(operationAction("pending")).toBe("wait");
    expect(operationAction("completed")).toBe("done");
    expect(operationAction("failed")).toBe("retry");
    expect(operationAction("cancelled")).toBe("retry");
    expect(operationAction("awaiting_review")).toBe("review");
  });
  it("accepts future state without enabling success and defaults optional fields", () => {
    const parsed = operationSchema.parse({
      id: "op",
      owner_id: "u",
      workspace_id: "w",
      kind: "install",
      state: "future",
      selection: { name: "N", runtime_id: "r", local_root: "/x" },
      missing_repositories: [42],
      workspace_conflicts: [
        { path: ".cursor/mcp.json", reason: "cursor-project-mcp-conflict" },
        { path: "other", reason: "future-conflict" },
        42,
      ],
    });
    expect(parsed.agentId).toBe("");
    expect(parsed.draft).toBeNull();
    expect(parsed.state).toBe("future");
    expect(parsed.missingRepositories).toEqual([]);
    expect(parsed.workspaceConflicts).toEqual([{ path: ".cursor/mcp.json", reason: "cursor-project-mcp-conflict" }]);
  });
  it("handles empty arrays and rejects malformed listing bodies", () => {
    expect(listingListSchema.parse({ items: null })).toEqual({
      items: [],
      nextCursor: "",
    });
    expect(
      listingListSchema.safeParse({ items: [{ id: "bad" }] }).success,
    ).toBe(false);
  });
  it("redacts private payloads in response validation logs", () => {
    const warn = vi.fn();
    setSchemaLogger({ debug: vi.fn(), info: vi.fn(), warn, error: vi.fn() });
    const body = {
      draft: { files: [{ content: "private preview" }] },
      selection: { local_root: "/private" },
    };
    expect(
      parseWithFallback(body, operationSchema, null, {
        endpoint: "/seeyon/agents/operations/id",
        redact: ["draft", "selection"],
      }),
    ).toBeNull();
    expect(JSON.stringify(warn.mock.calls)).not.toContain("private preview");
    expect(JSON.stringify(warn.mock.calls)).not.toContain("/private");
  });
});

// @vitest-environment node
import { describe, expect, it } from "vitest";
import { capabilitiesSchema } from "./capabilities";
import { operationSchema, packageSchema } from "./schema";
import { workspaceSnapshotSchema } from "./snapshot";
import { platformMCPVariables } from "./platform-capabilities";

describe("capability inventories", () => {
  it("lists referenced personal variable names without values, escapes or system variables", () => {
    expect(platformMCPVariables({ docs: { headers: { Authorization: "Bearer ${DOCS_TOKEN}" }, env: { MORE: "$EXTRA", SYSTEM: "$HOME", ESCAPED: "\\$LITERAL" }, args: ["${DOCS_TOKEN}"] } })).toEqual(["DOCS_TOKEN", "EXTRA"]);
  });
  it("preserves native skill and MCP metadata through the editable package and catalog", () => {
    const agent = { description: "Example", instructions: "Use assigned skills", recommended_provider: "codex", skills: [{ name: "Review", directory: "review" }], mcp_servers: { docs: { url: "https://docs.example/mcp", headers: { Authorization: "Bearer ${DOCS_TOKEN}" } } } };
    const wire = { format: "seeyon.agent-package/v1", agent, requirements: { product_line: "v8", compose_version: "2026.11.16.1", node_major: 18 }, files: [] };
    const p = packageSchema.parse(wire);
    expect(p.agent.skills).toEqual(agent.skills);
    expect(p.agent.mcp_servers).toEqual(agent.mcp_servers);
    const c = capabilitiesSchema.parse({ ...wire, release_id: "release", sha256: "hash" });
    expect(c.agent.skills).toEqual(agent.skills);
    expect(c.agent.mcpServers).toEqual(agent.mcp_servers);
    expect(packageSchema.safeParse({ ...wire, agent: { ...agent, mcp_servers: { docs: [] } } }).success).toBe(false);
    expect(capabilitiesSchema.safeParse({ ...wire, release_id: "release", sha256: "hash", agent: { ...agent, skills: [{ name: "Review" }] } }).success).toBe(false);
  });
  it("keeps index-only source availability explicit and unknown statuses visible", () => {
    const result = workspaceSnapshotSchema.parse({
      schema_version: 1,
      captured_at: "2026-11-02T00:00:00Z",
      repositories: [
        {
          path: "repos/a",
          role: "code",
          status: "remote-index",
          source_available: false,
        },
        { path: "repos/b", role: "code", status: "future-state" },
      ],
    });
    expect(result.repositories[0]?.sourceAvailable).toBe(false);
    expect(result.repositories[1]).toMatchObject({
      status: "future-state",
      sourceAvailable: false,
      index: "unknown",
    });
  });
  it("does not fabricate inventories for old or incompatible receipts", () => {
    const op = {
      id: "op",
      owner_id: "me",
      workspace_id: "ws",
      kind: "install",
      state: "completed",
      selection: { name: "Agent", local_root: "/work", runtime_id: "runtime" },
    };
    expect(operationSchema.parse(op).snapshot).toBeNull();
    expect(
      operationSchema.parse({
        ...op,
        receipt: { snapshot: { schema_version: 2 } },
      }).snapshot,
    ).toBeNull();
  });
  it("rejects malformed public capability responses", () => {
    expect(
      capabilitiesSchema.safeParse({
        release_id: "release",
        files: [{ path: 8 }],
      }).success,
    ).toBe(false);
  });
});

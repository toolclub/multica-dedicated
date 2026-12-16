// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentRuntime, ProjectResource } from "../../types";
import { directoryMachines, isAbsoluteDirectoryPath } from "./index";

const runtime = (overrides: Partial<AgentRuntime> = {}): AgentRuntime => ({
  id: "claude-a", workspace_id: "ws", daemon_id: "computer-a", name: "Claude (Mac mini)",
  runtime_mode: "local", provider: "claude", launch_header: "", status: "offline", device_info: "",
  metadata: {}, owner_id: "alice", visibility: "private", last_seen_at: null,
  created_at: "2026-10-17", updated_at: "2026-10-17", ...overrides,
});

describe("directoryMachines", () => {
  it("uses shared machine titles and marks attached computers while filtering nonlocal or unidentified machines", () => {
    const runtimes = [
      runtime({ custom_name: "Alice's Mac mini" }),
      runtime({ id: "codex-a", name: "Codex (Mac mini)", provider: "codex", status: "online" }),
      runtime({ id: "claude-b", daemon_id: "computer-b", name: "Linux", owner_id: "bob", visibility: "public" }),
      runtime({ id: "cloud", runtime_mode: "cloud", daemon_id: "cloud" }),
      runtime({ id: "missing", daemon_id: null }),
    ];
    const resource: ProjectResource = {
      id: "resource", project_id: "project", workspace_id: "ws", resource_type: "local_directory",
      resource_ref: { local_path: "/work", daemon_id: "computer-a" }, label: null, position: 0,
      created_at: "2026-10-17", created_by: "alice",
    };
    expect(directoryMachines([
      { daemonId: "computer-a", title: "Alice's Mac mini", mode: "local", onlineCount: 1, runtimes: runtimes.slice(0, 2) },
      { daemonId: "computer-b", title: "Linux", mode: "local", onlineCount: 0, runtimes: [runtimes[2]!] },
      { daemonId: "cloud", title: "Cloud", mode: "cloud", onlineCount: 1, runtimes: [runtimes[3]!] },
      { daemonId: null, title: "Missing", mode: "local", onlineCount: 0, runtimes: [runtimes[4]!] },
    ], [resource], "alice")).toEqual([
      { daemonId: "computer-a", name: "Alice's Mac mini", online: true, attached: true, usable: true },
      { daemonId: "computer-b", name: "Linux", online: false, attached: false, usable: true },
    ]);
    expect(runtimes[0]?.status).toBe("offline");
  });

  it("does not offer another employee's private or ownerless runtime", () => {
    expect(directoryMachines([
      { daemonId: "computer-a", title: "Private", mode: "local", onlineCount: 0, runtimes: [runtime({ owner_id: "bob" })] },
      { daemonId: "orphan", title: "Orphan", mode: "local", onlineCount: 0, runtimes: [runtime({ owner_id: null, visibility: "public" })] },
    ], [], "alice").every((m) => !m.usable)).toBe(true);
  });
});

describe("absolute directory paths", () => {
  it.each(["/work/project", " /Users/alice/项目 with spaces ", "C:\\work\\项目", "D:/work/project", "\\\\server\\share\\project", "/"])("accepts %s", (path) => {
    expect(isAbsoluteDirectoryPath(path)).toBe(true);
  });
  it.each(["", " ", "~/work", "work/project", "../project", "C:project", "\\work"])("rejects %s", (path) => {
    expect(isAbsoluteDirectoryPath(path)).toBe(false);
  });
});

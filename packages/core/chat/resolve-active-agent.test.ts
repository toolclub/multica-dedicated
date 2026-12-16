// @vitest-environment node
// 会话活跃智能体解析的表驱动测试（spec LC-7）。
import { describe, expect, it } from "vitest";
import type { Agent } from "../types";
import { resolveActiveAgent } from "./resolve-active-agent";

function agent(overrides: Partial<Agent>): Agent {
  return {
    id: "agent-1",
    name: "ops-platform",
    workspace_id: "ws-1",
    archived_at: null,
    owner_id: "user-1",
    ...overrides,
  } as Agent;
}

const canAssignAll = () => true;
const canAssignNone = () => false;

describe("resolveActiveAgent", () => {
  it("绑定到会话自己的智能体", () => {
    const target = agent({ id: "shared" });
    const resolution = resolveActiveAgent({
      sessionAgentId: "shared",
      agents: [agent({ id: "local" }), target],
      selectedAgentId: "local",
      canAssign: canAssignAll,
    });
    expect(resolution).toEqual({ agent: target, unavailable: null });
  });

  it("会话智能体已归档：仍返回该智能体但标记不可用（保留只读历史）", () => {
    const archived = agent({ id: "shared", archived_at: "2026-10-17T00:00:00Z" });
    const resolution = resolveActiveAgent({
      sessionAgentId: "shared",
      agents: [archived],
      selectedAgentId: null,
      canAssign: canAssignAll,
    });
    expect(resolution).toEqual({ agent: archived, unavailable: "archived" });
  });

  it("接收方已拒绝该共享：标记 rejected（记录仍在、智能体仍在列表里）", () => {
    const target = agent({
      id: "shared",
      seeyon_share_status: "rejected",
      seeyon_share_reason: "share_rejected",
    } as Partial<Agent>);
    const resolution = resolveActiveAgent({
      sessionAgentId: "shared",
      agents: [target],
      selectedAgentId: null,
      canAssign: canAssignAll,
    });
    expect(resolution).toEqual({ agent: target, unavailable: "rejected" });
  });

  it("会话智能体已被撤权：返回该智能体并标记 access_revoked", () => {
    const target = agent({ id: "shared" });
    const resolution = resolveActiveAgent({
      sessionAgentId: "shared",
      agents: [target],
      selectedAgentId: null,
      canAssign: canAssignNone,
    });
    expect(resolution).toEqual({ agent: target, unavailable: "access_revoked" });
  });

  it("会话智能体已从列表消失：不回落，返回 null + missing_session_agent", () => {
    const resolution = resolveActiveAgent({
      sessionAgentId: "revoked-share",
      // 共享被撤销后，该智能体不再出现在接收方的任何列表里（含 archived 取数）。
      agents: [agent({ id: "local-a" }), agent({ id: "local-b" })],
      selectedAgentId: "local-b",
      canAssign: canAssignAll,
    });
    expect(resolution).toEqual({
      agent: null,
      unavailable: "missing_session_agent",
    });
  });

  it("列表还没回来时不误报不可用（避免首屏闪一下）", () => {
    const resolution = resolveActiveAgent({
      sessionAgentId: "shared",
      agents: [],
      selectedAgentId: null,
      canAssign: canAssignAll,
    });
    expect(resolution).toEqual({ agent: null, unavailable: null });
  });

  it("没有会话时：优先上次选择，否则第一个可用", () => {
    const first = agent({ id: "local-a" });
    const second = agent({ id: "local-b" });
    expect(
      resolveActiveAgent({
        sessionAgentId: null,
        agents: [first, second],
        selectedAgentId: "local-b",
        canAssign: canAssignAll,
      }),
    ).toEqual({ agent: second, unavailable: null });
    expect(
      resolveActiveAgent({
        sessionAgentId: null,
        agents: [first, second],
        selectedAgentId: "gone",
        canAssign: canAssignAll,
      }),
    ).toEqual({ agent: first, unavailable: null });
  });

  it("没有会话且没有可用智能体：返回 null 但不报不可用", () => {
    expect(
      resolveActiveAgent({
        sessionAgentId: null,
        agents: [agent({ id: "archived", archived_at: "2026-10-17T00:00:00Z" })],
        selectedAgentId: null,
        canAssign: canAssignAll,
      }),
    ).toEqual({ agent: null, unavailable: null });
  });
});

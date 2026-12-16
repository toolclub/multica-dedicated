// @vitest-environment node
import { describe, expect, it } from "vitest";
import { collectAgentCopySkillSources } from "./sources";

const SKILLS = [
  { id: "skill-a", name: "Review" },
  { id: "skill-b", name: "Release" },
];

describe("collectAgentCopySkillSources", () => {
  it("marks every skill of a cross-workspace agent for copy", () => {
    expect(
      collectAgentCopySkillSources(SKILLS, {
        sourceWorkspaceId: "ws-src",
        targetWorkspaceId: "ws-target",
        targetSkillNames: ["Release"],
      }),
    ).toEqual([
      {
        id: "skill-a",
        name: "Review",
        workspaceId: "ws-src",
        sameNameAsTarget: false,
      },
      {
        id: "skill-b",
        name: "Release",
        workspaceId: "ws-src",
        sameNameAsTarget: true,
      },
    ]);
  });

  it("returns nothing for a same-workspace duplicate", () => {
    expect(
      collectAgentCopySkillSources(SKILLS, {
        sourceWorkspaceId: "ws-1",
        targetWorkspaceId: "ws-1",
        targetSkillNames: ["Review"],
      }),
    ).toEqual([]);
  });

  it("returns nothing when the source workspace is unknown", () => {
    expect(
      collectAgentCopySkillSources(SKILLS, {
        sourceWorkspaceId: "",
        targetWorkspaceId: "ws-1",
      }),
    ).toEqual([]);
  });

  it("treats a missing target skill list as no name conflicts", () => {
    const [first] = collectAgentCopySkillSources(SKILLS, {
      sourceWorkspaceId: "ws-src",
      targetWorkspaceId: "ws-target",
    });
    expect(first?.sameNameAsTarget).toBe(false);
  });
});

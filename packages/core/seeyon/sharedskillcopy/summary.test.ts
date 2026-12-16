// @vitest-environment node
import { describe, expect, it } from "vitest";
import { summarizeCopiedSkills } from "./summary";
import type { AgentCopySkillSource } from "./types";

const source = (overrides: Partial<AgentCopySkillSource> = {}): AgentCopySkillSource => ({
  id: "source-skill",
  name: "Review",
  workspaceId: "ws-src",
  sameNameAsTarget: false,
  ...overrides,
});

describe("summarizeCopiedSkills", () => {
  it("counts a clone that kept its name as copied, not renamed", () => {
    expect(
      summarizeCopiedSkills({
        selectedSkillIds: new Set(["source-skill"]),
        foreignSkills: [source()],
        createdSkills: [{ id: "new-skill", name: "Review" }],
      }),
    ).toEqual({ copied: 1, renamed: 0 });
  });

  it("counts a clone with a different name as renamed", () => {
    expect(
      summarizeCopiedSkills({
        selectedSkillIds: new Set(["source-skill", "local-skill"]),
        foreignSkills: [source()],
        createdSkills: [
          { id: "local-skill", name: "Review" },
          { id: "new-skill", name: "Review (3)" },
        ],
      }),
    ).toEqual({ copied: 1, renamed: 1 });
  });

  it("does not count a cancelled source skill", () => {
    expect(
      summarizeCopiedSkills({
        selectedSkillIds: new Set(),
        foreignSkills: [source()],
        createdSkills: [],
      }),
    ).toEqual({ copied: 0, renamed: 0 });
  });

  it("counts only created skills that came back with a new id", () => {
    expect(
      summarizeCopiedSkills({
        selectedSkillIds: new Set(["source-skill", "local-skill"]),
        foreignSkills: [source(), source({ id: "second-source", name: "Release" })],
        createdSkills: [
          { id: "local-skill", name: "Local" },
          { id: "clone-1", name: "Review" },
          { id: "clone-2", name: "Release (2)" },
        ],
      }),
    ).toEqual({ copied: 2, renamed: 1 });
  });
});

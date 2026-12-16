import type { AgentCopySkillSource } from "./types";

interface SourceSkill {
  id: string;
  name: string;
}

/**
 * Explains which skills of a duplicated agent will be cloned instead of merely
 * attached (shared-agent-skill-copy, Seeyon fork).
 *
 * A duplicate of an agent in the same workspace keeps the current behavior:
 * every skill id belongs to the workspace, so there is nothing to copy. Only a
 * cross-workspace duplicate produces entries, and all of the source agent's
 * skills are then foreign — `agent_skill` rows point at skills of the agent's
 * own workspace.
 */
export function collectAgentCopySkillSources(
  skills: readonly SourceSkill[],
  options: {
    /** Workspace the duplicated agent belongs to. */
    sourceWorkspaceId: string;
    /** Workspace receiving the copy. */
    targetWorkspaceId: string;
    /** Skill names that already exist in the target workspace. */
    targetSkillNames?: readonly string[];
  },
): AgentCopySkillSource[] {
  if (
    !options.sourceWorkspaceId ||
    options.sourceWorkspaceId === options.targetWorkspaceId
  ) {
    return [];
  }
  const taken = new Set(options.targetSkillNames ?? []);
  return skills.map((skill) => ({
    id: skill.id,
    name: skill.name,
    workspaceId: options.sourceWorkspaceId,
    sameNameAsTarget: taken.has(skill.name),
  }));
}

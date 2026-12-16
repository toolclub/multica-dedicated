import type { AgentCopySkillSource } from "./types";

/** What the create response says actually happened to the copied skills. */
export interface AgentCopySkillSummary {
  /** Skills the request cloned into this workspace. */
  copied: number;
  /** How many of those got a different name because the name was taken. */
  renamed: number;
}

/**
 * Derives "copied N, renamed M" from the create response
 * (shared-agent-skill-copy, CP-13).
 *
 * The server owns the final names, so the counts come from comparing the names
 * it returned instead of predicting suffixes: local selections come back with
 * their original ids, while clones arrive with new ids, and a clone whose name
 * is not one of the source names was renamed. Guessing "name (2)" here would be
 * wrong if a concurrent create had taken that name first.
 */
export function summarizeCopiedSkills(options: {
  /** The draft's selection; cancelled source skills are absent. */
  selectedSkillIds: ReadonlySet<string>;
  foreignSkills: readonly AgentCopySkillSource[];
  createdSkills: readonly { id: string; name: string }[];
}): AgentCopySkillSummary {
  const sources = options.foreignSkills.filter((skill) =>
    options.selectedSkillIds.has(skill.id),
  );
  // A created skill the draft already named is a local pick, not a clone.
  const clones = options.createdSkills.filter(
    (skill) => !options.selectedSkillIds.has(skill.id),
  );
  const renamed = clones.filter(
    (clone) => !sources.some((source) => source.name === clone.name),
  ).length;
  return { copied: clones.length, renamed };
}

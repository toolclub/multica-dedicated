"use client";

// The create form's skill area when a duplicate may carry cross-workspace
// skills (shared-agent-skill-copy, CP-12, Seeyon fork).
//
// SkillMultiSelect only knows the workspace's own skills, so it receives the
// local part of the selection. Without this split a shared-agent copy would
// show "N selected" counting skills the picker cannot toggle, and its collapsed
// state would open on a selection the user cannot see there. The foreign ids
// are preserved when the picker replaces the local set, and their own entries
// are rendered (and counted) by AgentCopySkillEntries.
import type { AgentCopySkillSource } from "@multica/core/seeyon/sharedskillcopy";
import { SkillMultiSelect } from "../../agents/components/skill-multi-select";
import { AgentCopySkillEntries } from "./agent-copy-skill-entries";

export function AgentCopySkillSection({
  skillIds,
  foreignSkills,
  onChange,
}: {
  /** The draft's whole selection, local and cross-workspace ids together. */
  skillIds: ReadonlySet<string>;
  foreignSkills: readonly AgentCopySkillSource[];
  onChange: (next: Set<string>) => void;
}) {
  const foreignIds = new Set(foreignSkills.map((skill) => skill.id));
  const localSkillIds = new Set(
    [...skillIds].filter((id) => !foreignIds.has(id)),
  );
  const selectedForeignIds = [...skillIds].filter((id) => foreignIds.has(id));

  return (
    <>
      <SkillMultiSelect
        selectedIds={localSkillIds}
        onChange={(localIds) =>
          onChange(new Set([...localIds, ...selectedForeignIds]))
        }
      />
      <AgentCopySkillEntries
        foreignSkills={foreignSkills}
        selectedIds={skillIds}
        onChange={onChange}
      />
    </>
  );
}

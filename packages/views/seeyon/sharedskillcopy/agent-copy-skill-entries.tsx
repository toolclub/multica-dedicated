"use client";

// Copy-preview rows for the skills a shared agent brings along
// (shared-agent-skill-copy, CP-12, Seeyon fork).
//
// These skills do not exist in this workspace yet, so they cannot be rendered
// by SkillMultiSelect's workspace list. Each row is a read-only fact plus a
// checkbox: the id stays in the draft's `skill_ids` unless the user unchecks
// it, and the server decides the final name. The rename preview says "will be
// renamed", never a concrete suffix — a concurrent copy can take "name (2)".
import { useQuery } from "@tanstack/react-query";
import type { AgentCopySkillSource } from "@multica/core/seeyon/sharedskillcopy";
import { useWorkspaceId } from "@multica/core/hooks";
import { skillListOptions } from "@multica/core/workspace/queries";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { useT } from "../../i18n";

export function AgentCopySkillEntries({
  foreignSkills,
  selectedIds,
  onChange,
}: {
  foreignSkills: readonly AgentCopySkillSource[];
  /** The draft's current selection; a cancelled source skill is absent. */
  selectedIds: ReadonlySet<string>;
  onChange: (next: Set<string>) => void;
}) {
  const { t } = useT("agents");
  const wsId = useWorkspaceId();
  // Live target names are authoritative once the query answers: the seeded
  // flag may describe the workspace as it was when the form was opened, and a
  // skill renamed or deleted since must not keep warning "will be renamed".
  // Only while the list is still unknown does the seeded flag stand in.
  const { data: workspaceSkills, isLoading } = useQuery(skillListOptions(wsId));

  if (foreignSkills.length === 0) return null;

  const listReady = !isLoading && workspaceSkills !== undefined;
  const takenNames = new Set((workspaceSkills ?? []).map((skill) => skill.name));
  const toggle = (id: string, checked: boolean) => {
    const next = new Set(selectedIds);
    if (checked) next.add(id);
    else next.delete(id);
    onChange(next);
  };

  return (
    <div
      data-testid="agent-copy-skills"
      className="mt-3 space-y-1 rounded-lg border border-dashed bg-muted/20 p-2"
    >
      {foreignSkills.map((skill) => {
        const willRename = listReady
          ? takenNames.has(skill.name)
          : skill.sameNameAsTarget;
        return (
          <label
            key={skill.id}
            data-testid="agent-copy-skill-entry"
            className="flex cursor-pointer items-start gap-2 rounded-md px-2 py-1.5 hover:bg-muted"
          >
            <Checkbox
              data-testid="agent-copy-skill-toggle"
              checked={selectedIds.has(skill.id)}
              onCheckedChange={(value) => toggle(skill.id, value === true)}
              className="mt-0.5"
            />
            <span className="min-w-0 flex-1">
              <span className="block truncate text-body">{skill.name}</span>
              <span
                data-testid="agent-copy-skill-copy-label"
                className="block text-caption leading-5 text-muted-foreground"
              >
                {t(($) => $.create_dialog.skills_section.copy_label)}
              </span>
              {willRename ? (
                <span
                  data-testid="agent-copy-skill-rename-preview"
                  className="block text-caption leading-5 text-muted-foreground"
                >
                  {t(($) => $.create_dialog.skills_section.copy_rename_preview)}
                </span>
              ) : null}
            </span>
          </label>
        );
      })}
    </div>
  );
}

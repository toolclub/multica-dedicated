"use client";

// Result notice for a duplicate that cloned skills from a shared agent
// (shared-agent-skill-copy, CP-13, Seeyon fork).
//
// The counts come from the create response, not from what the form predicted:
// the server owns the final names, and a concurrent copy may have taken the
// suffix the form expected. Nothing is shown when the duplicate carried no
// cross-workspace skill, so ordinary creates keep their single toast.
import { toast } from "sonner";
import type { AgentDraft } from "@multica/core/agents";
import { summarizeCopiedSkills } from "@multica/core/seeyon/sharedskillcopy";
import type { Agent } from "@multica/core/types";
import { useT } from "../../i18n";

export function useCopiedSkillSummary(): (
  draft: AgentDraft,
  agent: Agent,
) => void {
  const { t } = useT("agents");
  return (draft, agent) => {
    if (draft.foreignSkills.length === 0) return;
    const { copied, renamed } = summarizeCopiedSkills({
      selectedSkillIds: draft.skillIds,
      foreignSkills: draft.foreignSkills,
      createdSkills: agent.skills ?? [],
    });
    if (copied === 0) return;
    const message =
      renamed > 0
        ? t(($) => $.creation_studio.copied_skills_renamed, {
            count: copied,
            renamed,
          })
        : t(($) => $.creation_studio.copied_skills, { count: copied });
    toast.success(
      <span data-testid="agent-copy-skill-summary">{message}</span>,
    );
  };
}

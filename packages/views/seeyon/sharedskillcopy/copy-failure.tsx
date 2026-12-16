"use client";

// Form-facing explanations for the copy-specific refusals
// (shared-agent-skill-copy, CP-10/CP-14, Seeyon fork).
//
// POST /api/agents reuses 409 for an agent-name conflict and has no other 413.
// The copy path therefore tags its refusals with stable codes so this hook can
// tell them apart and show a localized sentence instead of the English
// fallback or, worse, a false "an agent with this name already exists".
import {
  isForeignAgentPolicyDenial,
  isSharedSkillCopyNameExhausted,
  readSharedSkillCopyCapExceeded,
} from "@multica/core/seeyon/sharedskillcopy";
import { useT } from "../../i18n";

export function useAgentCopyFailureMessage(): (
  error: unknown,
) => string | null {
  const { t } = useT("agents");
  return (error) => {
    if (isForeignAgentPolicyDenial(error)) {
      return t(($) => $.creation_studio.copy_blocked_by_policy);
    }
    if (isSharedSkillCopyNameExhausted(error)) {
      return t(($) => $.creation_studio.copy_name_exhausted);
    }
    const cap = readSharedSkillCopyCapExceeded(error);
    if (!cap) return null;
    const category =
      cap.category === "file_size"
        ? t(($) => $.creation_studio.copy_cap_category_file_size)
        : cap.category === "bundle_size"
          ? t(($) => $.creation_studio.copy_cap_category_bundle_size)
          : t(($) => $.creation_studio.copy_cap_category_file_count);
    return t(($) => $.creation_studio.copy_cap_exceeded, {
      category,
      limit: cap.limit,
    });
  };
}

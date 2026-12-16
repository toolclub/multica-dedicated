import { isAgentRuntimeBound } from "../../agents/runtime-binding";
import { canChatWithSharedBuiltinAgent, isSharedBuiltinAgent } from "../../agents/shared-display";
import { isMikaAgent } from "../../onboarding/mika";
import { canAssignAgentToIssue } from "../../permissions/rules";
import type { PermissionContext } from "../../permissions/types";
import type { Agent } from "../../types";

export function findWorkflowMika(
  agents: Agent[],
  member: PermissionContext,
  binding: "bound" | "unbound" = "bound",
) {
  const candidates = agents.filter(agent =>
    isMikaAgent(agent) &&
    !agent.archived_at &&
    agent.seeyon_share_status !== "rejected" &&
    isAgentRuntimeBound(agent) === (binding === "bound") &&
    canChatWithSharedBuiltinAgent(agent, member.userId) &&
    canAssignAgentToIssue(agent, member).allowed,
  );
  return candidates.find(agent => !isSharedBuiltinAgent(agent)) ?? candidates[0];
}

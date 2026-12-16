import { isMikaAgent } from "../onboarding/mika";
import type { Agent } from "../types/agent";

/**
 * A built-in agent (e.g. Mika) reached through a share stays personal to the
 * sharer: the receiving workspace already has its own instance, so the shared
 * one is rendered with the sharer's name and only the sharer may chat with it.
 */
export function isSharedBuiltinAgent(
  agent: Pick<Agent, "system_key" | "shared_by">,
): boolean {
  return Boolean(agent.system_key && agent.shared_by);
}

/** Only the sharer may chat with / assign a shared built-in agent. */
export function canChatWithSharedBuiltinAgent(
  agent: Pick<Agent, "system_key" | "shared_by">,
  userId: string | null | undefined,
): boolean {
  if (!isSharedBuiltinAgent(agent)) return true;
  return Boolean(userId) && agent.shared_by === userId;
}

/**
 * Display name for lists: a shared built-in agent gets the sharer's name
 * appended ("Mika (梁宇笛)") when the display name would otherwise collide
 * with the receiver's own instance of the same agent.
 */
export function sharedAgentDisplayName(
  agent: Pick<Agent, "name" | "system_key" | "shared_by">,
  sharerName: string | null | undefined,
): string {
  if (!isSharedBuiltinAgent(agent)) return agent.name;
  if (isMikaAgent(agent) && sharerName) return `${agent.name}（${sharerName}）`;
  return agent.name;
}

/**
 * Generic display name for any agent surface that mixes workspaces: agents
 * reached through a share get their home workspace appended ("Bot · OA AI
 * Native Demo", "Mika · OA AI Native Demo") so a list or picker can always
 * answer "which workspace does this one belong to". Local agents render
 * unchanged. Use this everywhere a user picks or identifies an agent across
 * the workspace's full visible list; prefer sharedAgentDisplayName when the
 * sharer's name is also at hand.
 */
export function agentDisplayName(
  agent: Pick<Agent, "name" | "workspace_name">,
): string {
  return agent.workspace_name ? `${agent.name} · ${agent.workspace_name}` : agent.name;
}

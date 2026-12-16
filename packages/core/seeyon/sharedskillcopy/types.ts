/**
 * One skill carried by a shared agent that lives in another workspace
 * (shared-agent-skill-copy, Seeyon fork).
 *
 * The id stays in the create draft's `skill_ids`: the server sees that it is
 * not local, verifies that the skill is reachable through the share and clones
 * it into the copying workspace. The remaining fields only drive the form's
 * "will be copied" / "will be renamed" preview.
 */
export interface AgentCopySkillSource {
  /** Source skill id, submitted as-is so the server can authorize and clone it. */
  id: string;
  /** Source name, kept for the copy entry and the rename preview. */
  name: string;
  /** Workspace that owns the source skill (the shared agent's workspace). */
  workspaceId: string;
  /**
   * Whether the target workspace already has a skill with this name. The final
   * name is decided by the server, so this only says "a rename is likely".
   */
  sameNameAsTarget: boolean;
}

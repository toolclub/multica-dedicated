/** Machine codes returned by POST /api/agents for the copy-specific refusals. */
const FOREIGN_AGENT_POLICY_DENIED_CODE =
  "workspace_foreign_agent_policy_denied";
const SHARED_SKILL_COPY_NAME_EXHAUSTED_CODE =
  "shared_skill_copy_name_exhausted";
const SHARED_SKILL_COPY_CAP_EXCEEDED_CODE = "shared_skill_copy_cap_exceeded";

/** Which copy limit was broken; the form localizes the label. */
export type SharedSkillCopyCapCategory =
  | "file_size"
  | "bundle_size"
  | "file_count";

export interface SharedSkillCopyCapExceeded {
  category: SharedSkillCopyCapCategory;
  /** Human-readable cap, e.g. "1 MiB" or "256". */
  limit: string;
}

function errorBody(error: unknown): Record<string, unknown> | null {
  if (typeof error !== "object" || error === null) return null;
  const body = (error as { body?: unknown }).body;
  if (typeof body !== "object" || body === null) return null;
  return body as Record<string, unknown>;
}

function errorCode(error: unknown): string | null {
  const code = errorBody(error)?.code;
  return typeof code === "string" ? code : null;
}

/**
 * Whether a failed create was refused because this workspace bans foreign
 * agents (shared-agent-skill-copy, CP-14).
 *
 * Such a refusal is a 409, and the create flow otherwise reserves 409 for an
 * agent-name conflict. The structured `code` is what tells them apart, so the
 * form can explain the policy instead of claiming the name is taken.
 */
export function isForeignAgentPolicyDenial(error: unknown): boolean {
  return errorCode(error) === FOREIGN_AGENT_POLICY_DENIED_CODE;
}

/**
 * Whether the clone could not get a name because every ` (n)` suffix up to the
 * retry budget was taken. Also a 409, so it needs the same code-based split
 * from the agent-name conflict.
 */
export function isSharedSkillCopyNameExhausted(error: unknown): boolean {
  return errorCode(error) === SHARED_SKILL_COPY_NAME_EXHAUSTED_CODE;
}

/**
 * Reads the structured 413 the copy path returns when the skill exceeds a
 * reused import cap. Returns null for any other failure, including a 413 from
 * a different endpoint.
 */
export function readSharedSkillCopyCapExceeded(
  error: unknown,
): SharedSkillCopyCapExceeded | null {
  const body = errorBody(error);
  if (!body || body.code !== SHARED_SKILL_COPY_CAP_EXCEEDED_CODE) return null;
  const category = body.category;
  const limit = body.limit;
  if (
    category !== "file_size" &&
    category !== "bundle_size" &&
    category !== "file_count"
  ) {
    return null;
  }
  if (typeof limit !== "string" || limit.length === 0) return null;
  return { category, limit };
}

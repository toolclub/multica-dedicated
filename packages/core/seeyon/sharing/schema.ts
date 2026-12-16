import { z } from "zod";

// Receiver-side governance contract for cross-workspace agent sharing. Field
// names mirror
// `changes/archive/2026-10-17-agent-sharing-governance/api-contract.md`
// verbatim so the wire shape lives in exactly one place; callers see
// camelCase domain objects.
//
// Every server enum goes through `.catch(...)` and every optional field has an
// explicit default: an installed client must keep rendering when a newer
// backend adds a status or drops a field (AGENTS.md "API Compatibility").
// Counts fall back to `null`, not `0`, because "the backend did not say" and
// "nobody configured it" are different claims in a governance list.

/**
 * Contract 1/6: `status` of one share row. `active` / `rejected` are values of
 * the share table; `revoked` is a publisher-summary-only value for a target
 * workspace whose share row is gone but whose runs are not (COST-10). "Gone"
 * covers both causes — revoked by either side, or deleted by lifecycle cleanup
 * (a built-in share whose sharer left the receiving workspace) — so the label
 * must not claim a user revoked it. An
 * unknown value from a newer backend degrades to `active` — the pre-existing
 * compatibility fallback — so an installed client keeps rendering rather than
 * failing the whole response.
 */
export const shareStatusSchema = z
  .enum(["active", "rejected", "revoked"])
  .catch("active");
export type ShareStatus = z.infer<typeof shareStatusSchema>;

/**
 * Contract 1: one entry of the credential surface. Deliberately values-free —
 * address (host + path), injection position, injected variable names and
 * whether the deployment fixes the address. Configuration fields and values
 * never reach this type (spec FR13).
 */
export const credentialSurfaceSchema = z.object({
  address: z.string().catch(""),
  injection: z.string().catch(""),
  names: z.array(z.string()).catch([]),
  deployment: z.boolean().catch(false),
});
export type CredentialSurface = z.infer<typeof credentialSurfaceSchema>;

/** Contract 1: per-agent usage counters. Wire shape. */
export const governanceUsageSchema = z.object({
  calls: z.number().catch(0),
  last_used_at: z.string().nullable().catch(null),
  // FR9 reason freshness: when the most recent failure happened.
  last_failure_at: z.string().nullable().catch(null),
  last_failure_reason: z.string().nullable().catch(null),
});
export type GovernanceUsage = {
  calls: number;
  lastUsedAt: string | null;
  lastFailureAt: string | null;
  lastFailureReason: string | null;
};

const NO_USAGE: GovernanceUsage = {
  calls: 0,
  lastUsedAt: null,
  lastFailureAt: null,
  lastFailureReason: null,
};

function toUsage(value: unknown): GovernanceUsage {
  const parsed = governanceUsageSchema.safeParse(value);
  if (!parsed.success) return NO_USAGE;
  return {
    calls: parsed.data.calls,
    lastUsedAt: parsed.data.last_used_at,
    lastFailureAt: parsed.data.last_failure_at,
    lastFailureReason: parsed.data.last_failure_reason,
  };
}

/** Contract 1: `GET /api/agents/foreign` — one governable foreign agent. */
export const governanceEntrySchema = z
  .object({
    agent_id: z.string(),
    name: z.string().catch(""),
    is_builtin: z.boolean().catch(false),
    source_workspace_id: z.string().catch(""),
    source_workspace_name: z.string().catch(""),
    shared_by: z.string().nullable().catch(null),
    shared_by_name: z.string().nullable().catch(null),
    created_at: z.string().catch(""),
    status: shareStatusSchema,
    decided_by: z.string().nullable().catch(null),
    decided_by_name: z.string().nullable().catch(null),
    decided_at: z.string().nullable().catch(null),
    usage: z.unknown(),
    required_variables: z.array(z.string()).catch([]),
    // `null` when the backend did not report a count at all.
    configured_variable_users: z.number().nullable().catch(null),
    credential_surface: z.array(credentialSurfaceSchema).catch([]),
    // The agent behind the share was archived by its publisher: the row stays,
    // but it cannot run. Absent on older backends = not archived.
    archived: z.boolean().catch(false),
    // The sharer is no longer a member of the receiving workspace (or their
    // account is gone). It does NOT change `status`: a normal share keeps
    // working without its sharer; only attribution and notification targets
    // change.
    sharer_left: z.boolean().catch(false),
  })
  .transform((e) => ({
    agentId: e.agent_id,
    name: e.name,
    isBuiltin: e.is_builtin,
    sourceWorkspaceId: e.source_workspace_id,
    sourceWorkspaceName: e.source_workspace_name,
    sharedBy: e.shared_by,
    sharedByName: e.shared_by_name,
    createdAt: e.created_at,
    status: e.status,
    decidedBy: e.decided_by,
    decidedByName: e.decided_by_name,
    decidedAt: e.decided_at,
    usage: toUsage(e.usage),
    requiredVariables: e.required_variables,
    configuredVariableUsers: e.configured_variable_users,
    credentialSurface: e.credential_surface,
    archived: e.archived,
    sharerLeft: e.sharer_left,
  }));
export type GovernanceEntry = z.infer<typeof governanceEntrySchema>;

/** Contract 2: outcome of a reject / lift-rejection decision. */
export const shareDecisionSchema = z
  .object({
    agent_id: z.string(),
    workspace_id: z.string(),
    status: shareStatusSchema,
    decided_by: z.string().nullable().catch(null),
    decided_at: z.string().nullable().catch(null),
  })
  .transform((d) => ({
    agentId: d.agent_id,
    workspaceId: d.workspace_id,
    status: d.status,
    decidedBy: d.decided_by,
    decidedAt: d.decided_at,
  }));
export type ShareDecision = z.infer<typeof shareDecisionSchema>;

/** Contract 4/5: workspace-level policy for foreign agents. */
export const foreignAgentPolicySchema = z.object({
  // A missing or unknown value means "allow": the backend treats an absent
  // setting the same way, and the switch must not invent a hard stop.
  policy: z.enum(["allow", "deny"]).catch("allow"),
});
export type ForeignAgentPolicy = z.infer<
  typeof foreignAgentPolicySchema
>["policy"];

/**
 * US-2: workspace-level credential-sharing confirmation policy. A missing or
 * unknown mode means `off` — the server's compatibility-first default, so an
 * installed client must never render the gate as enforced when it is not.
 */
export const credentialSharingPolicySchema = z.object({
  mode: z.enum(["off", "required"]).catch("off"),
});
export type CredentialSharingMode = z.infer<
  typeof credentialSharingPolicySchema
>["mode"];

export const affectedAgentSchema = z
  .object({
    agent_id: z.string(),
    name: z.string().catch(""),
    source_workspace_name: z.string().catch(""),
  })
  .transform((a) => ({
    agentId: a.agent_id,
    name: a.name,
    sourceWorkspaceName: a.source_workspace_name,
  }));
export type AffectedAgent = z.infer<typeof affectedAgentSchema>;

export const affectedAutomationSchema = z.object({
  kind: z.string().catch(""),
  id: z.string(),
  name: z.string().catch(""),
});
export type AffectedAutomation = z.infer<typeof affectedAutomationSchema>;

/**
 * Contract 5: result of `PUT /api/foreign-agent-policy`. `applied: false`
 * plus `policy: "allow"` is the preflight answer — nothing was written, the
 * caller confirms and re-sends.
 */
export const policyUpdateResultSchema = z
  .object({
    policy: z.enum(["allow", "deny"]).catch("allow"),
    applied: z.boolean().catch(false),
    affected_agents: z.array(affectedAgentSchema).catch([]),
    affected_automations: z.array(affectedAutomationSchema).catch([]),
  })
  .transform((r) => ({
    policy: r.policy,
    applied: r.applied,
    affectedAgents: r.affected_agents,
    affectedAutomations: r.affected_automations,
  }));
export type PolicyUpdateResult = z.infer<typeof policyUpdateResultSchema>;

/**
 * Contract 6: one target workspace in the publisher's usage summary.
 *
 * Cost attribution (sub-requirement ③): the row now also carries what that
 * target workspace consumed (tokens) and what it cost the publisher. The
 * amount is owner/admin-only and is filtered server-side, so the money fields
 * are `optional().catch(undefined)` — absent means "you may not see the
 * amount", which is different from a real 0 and must stay distinguishable.
 * Tokens are usage, so they default to 0 and are visible to the agent owner
 * too.
 */
export const publisherShareUsageSchema = z
  .object({
    workspace_id: z.string().catch(""),
    workspace_name: z.string().catch(""),
    status: shareStatusSchema,
    calls: z.number().catch(0),
    last_used_at: z.string().nullable().catch(null),
    last_failure_at: z.string().nullable().catch(null),
    last_failure_reason: z.string().nullable().catch(null),
    input_tokens: z.number().catch(0),
    output_tokens: z.number().catch(0),
    cache_read_tokens: z.number().catch(0),
    cache_write_tokens: z.number().catch(0),
    cost_usd_ticks: z.number().optional().catch(undefined),
    uncosted_input_tokens: z.number().optional().catch(undefined),
    uncosted_output_tokens: z.number().optional().catch(undefined),
    uncosted_cache_read_tokens: z.number().optional().catch(undefined),
    uncosted_cache_write_tokens: z.number().optional().catch(undefined),
  })
  .transform((u) => ({
    workspaceId: u.workspace_id,
    workspaceName: u.workspace_name,
    status: u.status,
    calls: u.calls,
    lastUsedAt: u.last_used_at,
    lastFailureAt: u.last_failure_at,
    lastFailureReason: u.last_failure_reason,
    inputTokens: u.input_tokens,
    outputTokens: u.output_tokens,
    cacheReadTokens: u.cache_read_tokens,
    cacheWriteTokens: u.cache_write_tokens,
    costUsdTicks: u.cost_usd_ticks,
    uncostedInputTokens: u.uncosted_input_tokens,
    uncostedOutputTokens: u.uncosted_output_tokens,
    uncostedCacheReadTokens: u.uncosted_cache_read_tokens,
    uncostedCacheWriteTokens: u.uncosted_cache_write_tokens,
  }));
export type PublisherShareUsage = z.infer<typeof publisherShareUsageSchema>;

/**
 * Contract 6: `GET /api/agents/{agentId}/share-usage`. `entries` is required:
 * a malformed body must surface as an error, never as "nobody uses it".
 */
export const publisherShareUsageResponseSchema = z.object({
  entries: z.array(publisherShareUsageSchema),
});

// ---------------------------------------------------------------------------
// Contract 8 (sub-requirement 10): member credential destinations.
// ---------------------------------------------------------------------------

/**
 * Contract 8: one task's outbound use of personal variables. The wire carries
 * only what the audit needs — when, who, which agent, which publisher
 * workspace and the variable NAMES. Values, task content, issue/chat titles
 * and the publisher's task id are absent by contract (CU-3), so padding an
 * unknown extra field in here would be the wrong direction: the server never
 * sends one.
 *
 * Ids are required (a row without one cannot be rendered or deduplicated);
 * display names are optional because the account or workspace name lookup may
 * legitimately miss.
 */
export const credentialUsageEntrySchema = z
  .object({
    used_at: z.string().catch(""),
    user_id: z.string(),
    user_name: z.string().nullable().catch(null),
    agent_id: z.string(),
    agent_name: z.string().catch(""),
    publisher_workspace_id: z.string().catch(""),
    publisher_workspace_name: z.string().catch(""),
    variables: z.array(z.string()).catch([]),
  })
  .transform((e) => ({
    usedAt: e.used_at,
    userId: e.user_id,
    userName: e.user_name,
    agentId: e.agent_id,
    agentName: e.agent_name,
    publisherWorkspaceId: e.publisher_workspace_id,
    publisherWorkspaceName: e.publisher_workspace_name,
    variables: e.variables,
  }));
export type CredentialUsageEntry = z.infer<typeof credentialUsageEntrySchema>;

/** Contract 8: window aggregate over the returned rows. */
export const credentialUsageSummarySchema = z.object({
  tasks: z.number().catch(0),
  members: z.number().catch(0),
  variables: z.number().catch(0),
});
export type CredentialUsageSummary = z.infer<typeof credentialUsageSummarySchema>;

/**
 * Contract 8: `GET /api/sharing/credential-usage`. Both fields are required:
 * a malformed body must surface as an error, never as "nobody sent anything".
 */
export const credentialUsageResponseSchema = z.object({
  summary: credentialUsageSummarySchema,
  entries: z.array(credentialUsageEntrySchema),
});
export type CredentialUsage = z.infer<typeof credentialUsageResponseSchema>;

// ---------------------------------------------------------------------------
// Contract 7: member-side projection carried on the agent list / detail rows.
// ---------------------------------------------------------------------------

export const MEMBER_SHARE_STATUSES = [
  "available",
  "rejected",
  "unavailable",
] as const;
export type MemberShareStatus = (typeof MEMBER_SHARE_STATUSES)[number];

export const MEMBER_SHARE_REASONS = [
  "missing_variables",
  "runtime_unavailable",
  "policy_deny",
  "share_rejected",
] as const;
export type MemberShareReason = (typeof MEMBER_SHARE_REASONS)[number];

/** Enum with the documented fallback: absent or unknown means available. */
export const memberShareStatusSchema = z
  .enum(MEMBER_SHARE_STATUSES)
  .catch("available");
export const memberShareReasonSchema = z
  .enum(MEMBER_SHARE_REASONS)
  .nullable()
  .catch(null);

/** The `seeyon_share_*` fields as they appear on an agent payload. */
export interface MemberShareFields {
  seeyon_share_status?: string | null;
  seeyon_share_reason?: string | null;
  seeyon_share_reason_names?: string[] | null;
  seeyon_share_actionable?: boolean | null;
  /** FR9 reason freshness: when the most recent relevant run happened. */
  seeyon_share_reason_at?: string | null;
}

export interface MemberShareState {
  status: MemberShareStatus;
  /** `null` when the backend gave no reason (or one this client predates). */
  reason: MemberShareReason | null;
  /** Variable names the member still has to configure. */
  reasonNames: string[];
  /** True when the member can resolve this without the publisher or an admin. */
  actionable: boolean;
  /** ISO timestamp of the most recent relevant run, or null. */
  reasonAt: string | null;
}

/** Parses one enum value, keeping "unknown" distinguishable from "absent". */
export function parseMemberShareStatus(value: unknown): MemberShareStatus | null {
  const parsed = z.enum(MEMBER_SHARE_STATUSES).safeParse(value);
  return parsed.success ? parsed.data : null;
}

export function parseMemberShareReason(value: unknown): MemberShareReason | null {
  const parsed = z.enum(MEMBER_SHARE_REASONS).safeParse(value);
  return parsed.success ? parsed.data : null;
}

/**
 * Reads the member-side share projection. An absent status is available; an
 * unknown one is re-derived from the reason so a newer backend still produces
 * an honest label instead of a false "available".
 */
export function readMemberShareState(agent: MemberShareFields): MemberShareState {
  const reason = parseMemberShareReason(agent.seeyon_share_reason);
  const explicit = parseMemberShareStatus(agent.seeyon_share_status);
  const status: MemberShareStatus =
    explicit ??
    (reason === "share_rejected"
      ? "rejected"
      : reason
        ? "unavailable"
        : "available");
  const names = Array.isArray(agent.seeyon_share_reason_names)
    ? agent.seeyon_share_reason_names.filter(
        (name): name is string => typeof name === "string" && name.length > 0,
      )
    : [];
  const reasonAt =
    typeof agent.seeyon_share_reason_at === "string" &&
    agent.seeyon_share_reason_at.length > 0
      ? agent.seeyon_share_reason_at
      : null;
  return {
    status,
    reason,
    reasonNames: names,
    actionable: agent.seeyon_share_actionable === true,
    reasonAt,
  };
}

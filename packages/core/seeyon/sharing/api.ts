import { z } from "zod";
import type { ZodType } from "zod";
import { api, parseWithFallback } from "../../api";
import {
  credentialSharingPolicySchema,
  credentialUsageResponseSchema,
  foreignAgentPolicySchema,
  governanceEntrySchema,
  policyUpdateResultSchema,
  publisherShareUsageResponseSchema,
  shareDecisionSchema,
  type CredentialSharingMode,
  type CredentialUsage,
  type ForeignAgentPolicy,
  type GovernanceEntry,
  type PolicyUpdateResult,
  type PublisherShareUsage,
  type ShareDecision,
  type ShareStatus,
} from "./schema";
import {
  dashboardUsageUnattributedSchema,
  type DashboardUsageUnattributed,
} from "./dashboard-schema";

// Receiver governance endpoints, contract 1/2/3/4/5/6 of
// `changes/archive/2026-10-17-agent-sharing-governance/api-contract.md`. The
// calling workspace always comes from `X-Workspace-ID`, so the paths carry
// only the agent (and, for decisions, the receiver workspace).
const agentsBase = "/api/agents";

// A read-only notice, so a malformed body degrades to the zero shape instead of
// failing the page. The shape is not part of the public contract.
const EMPTY_DASHBOARD_USAGE_UNATTRIBUTED: DashboardUsageUnattributed = {
  task_count: 0,
  input_tokens: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
};
const policyPath = "/api/foreign-agent-policy";
const credentialPolicyPath = "/api/credential-sharing-policy";

async function request(path: string, method = "GET", body?: unknown) {
  return api.requestJSON(path, {
    method,
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  });
}

const segment = (id: string) => encodeURIComponent(id);

/**
 * Parses through the shared schema boundary and throws on a malformed body:
 * a governance action must never look like it succeeded when the server
 * answered with something this client cannot read.
 */
async function required<T>(
  payload: Promise<unknown>,
  schema: ZodType,
  endpoint: string,
  message: string,
): Promise<T> {
  const parsed = parseWithFallback<T | null>(await payload, schema, null, {
    endpoint,
  });
  if (parsed === null) throw new Error(message);
  return parsed;
}

export const sharingApi = {
  /** Contract 1: every foreign agent governable in the calling workspace. */
  fetchGovernance(): Promise<GovernanceEntry[]> {
    return required<GovernanceEntry[]>(
      request(`${agentsBase}/foreign`),
      z.array(governanceEntrySchema),
      `${agentsBase}/foreign`,
      "Invalid governance response",
    );
  },

  /** Contract 2: reject (`rejected`) or lift a rejection (`active`). */
  decideShare(
    agentId: string,
    workspaceId: string,
    status: ShareStatus,
  ): Promise<ShareDecision> {
    const path = `${agentsBase}/${segment(agentId)}/shares/${segment(workspaceId)}`;
    return required<ShareDecision>(
      request(path, "PATCH", { status }),
      shareDecisionSchema,
      path,
      "Invalid share decision response",
    );
  },

  /** Contract 3: remove the share (200 `{status:"revoked"}`; idempotent on the publisher side). */
  async removeShare(agentId: string, workspaceId: string): Promise<void> {
    await request(
      `${agentsBase}/${segment(agentId)}/shares/${segment(workspaceId)}`,
      "DELETE",
    );
  },

  /** Contract 4: workspace policy; an absent setting reads as `allow`. */
  async fetchPolicy(): Promise<ForeignAgentPolicy> {
    const parsed = await required<{ policy: ForeignAgentPolicy }>(
      request(policyPath),
      foreignAgentPolicySchema,
      policyPath,
      "Invalid policy response",
    );
    return parsed.policy;
  },

  /**
   * Contract 5: set the policy. Without `confirm` a `deny` that would stop
   * active shares comes back `applied: false` with the preflight list and
   * writes nothing.
   */
  updatePolicy(
    policy: ForeignAgentPolicy,
    confirm = false,
  ): Promise<PolicyUpdateResult> {
    return required<PolicyUpdateResult>(
      request(policyPath, "PUT", confirm ? { policy, confirm: true } : { policy }),
      policyUpdateResultSchema,
      policyPath,
      "Invalid policy update response",
    );
  },

  /**
   * US-2: the workspace credential-sharing confirmation mode. Absent or
   * unknown reads as `off`; the switch must not invent an enforced gate.
   */
  async fetchCredentialPolicy(): Promise<CredentialSharingMode> {
    const parsed = await required<{ mode: CredentialSharingMode }>(
      request(credentialPolicyPath),
      credentialSharingPolicySchema,
      credentialPolicyPath,
      "Invalid credential policy response",
    );
    return parsed.mode;
  },

  /** US-2: set the mode; the response carries the value now in effect. */
  async updateCredentialPolicy(
    mode: CredentialSharingMode,
  ): Promise<CredentialSharingMode> {
    const parsed = await required<{ mode: CredentialSharingMode }>(
      request(credentialPolicyPath, "PUT", { mode }),
      credentialSharingPolicySchema,
      credentialPolicyPath,
      "Invalid credential policy update response",
    );
    return parsed.mode;
  },

  /** Contract 6: publisher-side usage summary, one row per target workspace. */
  async fetchShareUsage(agentId: string): Promise<PublisherShareUsage[]> {
    const path = `${agentsBase}/${segment(agentId)}/share-usage`;
    const parsed = await required<{ entries: PublisherShareUsage[] }>(
      request(path),
      publisherShareUsageResponseSchema,
      path,
      "Invalid share usage response",
    );
    return parsed.entries;
  },

  /**
   * Contract 8 (sub-requirement 10): the calling workspace's outbound
   * credential use. `days` defaults to the server's 30 and is clamped there
   * (1..90), so this client never validates or rejects it. A malformed body
   * throws: an audit page must not render "nothing was sent" on a broken read.
   */
  fetchCredentialUsage(days?: number): Promise<CredentialUsage> {
    const path = `/api/sharing/credential-usage${
      days === undefined ? "" : `?days=${days}`
    }`;
    return required<CredentialUsage>(
      request(path),
      credentialUsageResponseSchema,
      path,
      "Invalid credential usage response",
    );
  },

  /**
   * COST-9: unknown-cost-attribution usage for the dashboard window. This is a
   * read-only notice, so a malformed body degrades to the zero shape instead
   * of failing the page. Carries no amount by contract.
   */
  async fetchDashboardUsageUnattributed(params: {
    days?: number;
    project_id?: string | null;
    tz?: string;
    squad_id?: string;
  }): Promise<DashboardUsageUnattributed> {
    const search = new URLSearchParams();
    if (params.days) search.set("days", String(params.days));
    if (params.project_id) search.set("project_id", params.project_id);
    if (params.tz) search.set("tz", params.tz);
    if (params.squad_id) search.set("squad_id", params.squad_id);
    const path = `/api/dashboard/usage/unattributed?${search}`;
    return parseWithFallback<DashboardUsageUnattributed>(
      await request(path),
      dashboardUsageUnattributedSchema,
      EMPTY_DASHBOARD_USAGE_UNATTRIBUTED,
      { endpoint: "GET /api/dashboard/usage/unattributed" },
    );
  },
};

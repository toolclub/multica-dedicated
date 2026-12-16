import { queryOptions } from "@tanstack/react-query";
import { sharingApi } from "./api";

// Same key layout as the other fork features: workspace scope first, feature
// second, so one `["workspaces", wsId, "seeyon-sharing"]` prefix invalidates
// every governance query at once.
export const sharingKeys = {
  all: (wsId: string) => ["workspaces", wsId, "seeyon-sharing"] as const,
  governance: (wsId: string) => [...sharingKeys.all(wsId), "governance"] as const,
  policy: (wsId: string) => [...sharingKeys.all(wsId), "policy"] as const,
  credentialPolicy: (wsId: string) =>
    [...sharingKeys.all(wsId), "credential-policy"] as const,
  shareUsage: (wsId: string, agentId: string) =>
    [...sharingKeys.all(wsId), "share-usage", agentId] as const,
  credentialUsage: (wsId: string) =>
    [...sharingKeys.all(wsId), "credential-usage"] as const,
};

/** Governance roster. `enabled` gates the owner/admin-only request. */
export const governanceListOptions = (wsId: string, enabled = true) =>
  queryOptions({
    queryKey: sharingKeys.governance(wsId),
    queryFn: () => sharingApi.fetchGovernance(),
    enabled,
    staleTime: 15_000,
  });

export const foreignAgentPolicyOptions = (wsId: string, enabled = true) =>
  queryOptions({
    queryKey: sharingKeys.policy(wsId),
    queryFn: () => sharingApi.fetchPolicy(),
    enabled,
    staleTime: 60_000,
  });

/** US-2: credential-sharing confirmation mode; owner/admin-gated by the page. */
export const credentialSharingPolicyOptions = (wsId: string, enabled = true) =>
  queryOptions({
    queryKey: sharingKeys.credentialPolicy(wsId),
    queryFn: () => sharingApi.fetchCredentialPolicy(),
    enabled,
    staleTime: 60_000,
  });

/** Publisher-side per-workspace usage; the caller owns the visibility rule. */
export const publisherShareUsageOptions = (
  wsId: string,
  agentId: string,
  enabled = true,
) =>
  queryOptions({
    queryKey: sharingKeys.shareUsage(wsId, agentId),
    queryFn: () => sharingApi.fetchShareUsage(agentId),
    enabled,
    staleTime: 30_000,
  });

/**
 * Contract 8 (sub-requirement 10): outbound credential use. The server scopes
 * rows by role, so there is no client-side `enabled` gate here — a member must
 * fetch their own rows, and an owner/admin must fetch everything.
 */
export const credentialUsageOptions = (wsId: string) =>
  queryOptions({
    queryKey: sharingKeys.credentialUsage(wsId),
    queryFn: () => sharingApi.fetchCredentialUsage(),
    staleTime: 30_000,
  });

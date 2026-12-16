import { queryOptions } from "@tanstack/react-query";
import {
  getAdminHealth,
  getAdminInstanceConfig,
  getAdminStats,
  getAdminUsage,
  listAdminAgents,
  listAdminRuntimes,
  listAdminUsers,
  listAdminWorkspaces,
} from "./api";

/**
 * React Query options for the super-admin console.
 *
 * All keys sit under a single `["admin"]` root so one invalidation (e.g. on
 * logout) can drop the whole cross-workspace cache, which must never outlive
 * the session that was allowed to read it.
 */
export const adminKeys = {
  all: () => ["admin"] as const,
  workspaces: (days: number) => ["admin", "workspaces", days] as const,
  agents: (days: number) => ["admin", "agents", days] as const,
  users: () => ["admin", "users"] as const,
  runtimes: () => ["admin", "runtimes"] as const,
  health: () => ["admin", "health"] as const,
  config: () => ["admin", "config"] as const,
  usage: (days: number) => ["admin", "usage", days] as const,
  stats: (days: number) => ["admin", "stats", days] as const,
};

/** Window for the list tabs' task-activity column; matches the server default. */
const ADMIN_TASK_WINDOW_DEFAULT = 7;

export function adminWorkspaceListOptions(days = ADMIN_TASK_WINDOW_DEFAULT) {
  return queryOptions({
    queryKey: adminKeys.workspaces(days),
    queryFn: () => listAdminWorkspaces(days),
  });
}

export function adminAgentListOptions(days = ADMIN_TASK_WINDOW_DEFAULT) {
  return queryOptions({
    queryKey: adminKeys.agents(days),
    queryFn: () => listAdminAgents(days),
  });
}

export function adminUserListOptions() {
  return queryOptions({
    queryKey: adminKeys.users(),
    queryFn: () => listAdminUsers(),
  });
}

export function adminRuntimeListOptions() {
  return queryOptions({
    queryKey: adminKeys.runtimes(),
    queryFn: () => listAdminRuntimes(),
  });
}

export function adminHealthOptions() {
  return queryOptions({
    queryKey: adminKeys.health(),
    queryFn: () => getAdminHealth(),
    // Process identity / readiness is a live snapshot; a cached value is
    // misleading on a page whose whole point is "is the instance healthy now".
    staleTime: 0,
    refetchOnMount: "always",
  });
}

export function adminConfigOptions() {
  return queryOptions({
    queryKey: adminKeys.config(),
    queryFn: () => getAdminInstanceConfig(),
  });
}

export function adminUsageOptions(days: number) {
  return queryOptions({
    queryKey: adminKeys.usage(days),
    queryFn: () => getAdminUsage(days),
    // The server memoizes this payload for ~60s; a shorter client staleTime
    // would just refetch the same cached body. A big screen polls on its own
    // schedule via refetchInterval instead.
    staleTime: 60 * 1000,
  });
}

export function adminStatsOptions(days: number) {
  return queryOptions({
    queryKey: adminKeys.stats(days),
    queryFn: () => getAdminStats(days),
    // Same server-side ~60s memoization as usage.
    staleTime: 60 * 1000,
  });
}

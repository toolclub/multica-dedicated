import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import {
  AdminAgentListSchema,
  AdminHealthSchema,
  AdminInstanceConfigSchema,
  AdminRuntimeListSchema,
  AdminStatsSchema,
  AdminUsageSchema,
  AdminUserListSchema,
  AdminUserSuperAdminSchema,
  AdminSkillHubTestResultSchema,
  AdminWorkspaceListSchema,
  EMPTY_ADMIN_AGENTS,
  EMPTY_ADMIN_HEALTH,
  EMPTY_ADMIN_INSTANCE_CONFIG,
  EMPTY_ADMIN_RUNTIMES,
  EMPTY_ADMIN_STATS,
  EMPTY_ADMIN_USAGE,
  EMPTY_ADMIN_USER_SUPER_ADMIN,
  EMPTY_ADMIN_USERS,
  EMPTY_ADMIN_WORKSPACES,
} from "./schemas";
import type {
  AdminAgent,
  AdminHealth,
  AdminInstanceConfig,
  AdminInstanceConfigUpdate,
  AdminRuntime,
  AdminStats,
  AdminUsage,
  AdminUser,
  AdminUserSuperAdminUpdate,
  AdminSkillHubTestResult,
  AdminWorkspace,
} from "./types";

/**
 * Super-admin console API. Every call 403s for a non-admin, and the UI only
 * mounts these queries behind an `is_super_admin` guard, so a 403 here means
 * the flag changed mid-session — the query surfaces it as an error rather than
 * retrying.
 *
 * The shared `api` client is used for auth/CSRF/workspace headers; response
 * parsing stays here so the console's contracts live in one module.
 */

export async function listAdminWorkspaces(
  days = 7,
): Promise<AdminWorkspace[]> {
  const raw = await api.requestJSON(
    `/api/admin/workspaces?days=${encodeURIComponent(String(days))}`,
  );
  return parseWithFallback<AdminWorkspace[]>(
    raw,
    AdminWorkspaceListSchema,
    EMPTY_ADMIN_WORKSPACES,
    { endpoint: "GET /api/admin/workspaces" },
  );
}

export async function listAdminAgents(days = 7): Promise<AdminAgent[]> {
  const raw = await api.requestJSON(
    `/api/admin/agents?days=${encodeURIComponent(String(days))}`,
  );
  return parseWithFallback<AdminAgent[]>(
    raw,
    AdminAgentListSchema,
    EMPTY_ADMIN_AGENTS,
    { endpoint: "GET /api/admin/agents" },
  );
}

export async function listAdminUsers(): Promise<AdminUser[]> {
  const raw = await api.requestJSON("/api/admin/users");
  return parseWithFallback<AdminUser[]>(
    raw,
    AdminUserListSchema,
    EMPTY_ADMIN_USERS,
    { endpoint: "GET /api/admin/users" },
  );
}

export async function listAdminRuntimes(): Promise<AdminRuntime[]> {
  const raw = await api.requestJSON("/api/admin/runtimes");
  return parseWithFallback<AdminRuntime[]>(
    raw,
    AdminRuntimeListSchema,
    EMPTY_ADMIN_RUNTIMES,
    { endpoint: "GET /api/admin/runtimes" },
  );
}

export async function getAdminHealth(): Promise<AdminHealth> {
  const raw = await api.requestJSON("/api/admin/health");
  return parseWithFallback<AdminHealth>(
    raw,
    AdminHealthSchema,
    EMPTY_ADMIN_HEALTH,
    { endpoint: "GET /api/admin/health" },
  );
}

export async function getAdminUsage(days: number): Promise<AdminUsage> {
  const raw = await api.requestJSON(
    `/api/admin/usage?days=${encodeURIComponent(String(days))}`,
  );
  return parseWithFallback<AdminUsage>(raw, AdminUsageSchema, EMPTY_ADMIN_USAGE, {
    endpoint: "GET /api/admin/usage",
  });
}

export async function getAdminStats(days: number): Promise<AdminStats> {
  const raw = await api.requestJSON(
    `/api/admin/stats?days=${encodeURIComponent(String(days))}`,
  );
  return parseWithFallback<AdminStats>(raw, AdminStatsSchema, EMPTY_ADMIN_STATS, {
    endpoint: "GET /api/admin/stats",
  });
}

export async function getAdminInstanceConfig(): Promise<AdminInstanceConfig> {
  const raw = await api.requestJSON("/api/admin/config");
  return parseWithFallback<AdminInstanceConfig>(
    raw,
    AdminInstanceConfigSchema,
    EMPTY_ADMIN_INSTANCE_CONFIG,
    { endpoint: "GET /api/admin/config" },
  );
}

export async function updateAdminInstanceConfig(
  update: AdminInstanceConfigUpdate,
): Promise<AdminInstanceConfig> {
  const raw = await api.requestJSON("/api/admin/config", {
    method: "PUT",
    body: JSON.stringify(update),
  });
  return parseWithFallback<AdminInstanceConfig>(
    raw,
    AdminInstanceConfigSchema,
    EMPTY_ADMIN_INSTANCE_CONFIG,
    { endpoint: "PUT /api/admin/config" },
  );
}

export async function testAdminSkillHub(payload: {
  base_url?: string;
  token?: string;
} = {}): Promise<AdminSkillHubTestResult> {
  const raw = await api.requestJSON("/api/admin/skillhub/test", {
    method: "POST",
    body: JSON.stringify(payload),
  });
  return parseWithFallback<AdminSkillHubTestResult>(
    raw,
    AdminSkillHubTestResultSchema,
    { ok: false, error: "invalid response" },
    { endpoint: "POST /api/admin/skillhub/test" },
  );
}

export async function setAdminUserSuperAdmin(
  userId: string,
  isSuperAdmin: boolean,
): Promise<AdminUserSuperAdminUpdate> {
  const raw = await api.requestJSON(
    `/api/admin/users/${encodeURIComponent(userId)}/super-admin`,
    {
      method: "PATCH",
      body: JSON.stringify({ is_super_admin: isSuperAdmin }),
    },
  );
  return parseWithFallback<AdminUserSuperAdminUpdate>(
    raw,
    AdminUserSuperAdminSchema,
    EMPTY_ADMIN_USER_SUPER_ADMIN,
    { endpoint: "PATCH /api/admin/users/{id}/super-admin" },
  );
}

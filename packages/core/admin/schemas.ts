import { z } from "zod";
import type {
  AdminAgent,
  AdminHealth,
  AdminInstanceConfig,
  AdminInstanceConfigValues,
  AdminRuntime,
  AdminStats,
  AdminUsage,
  AdminUser,
  AdminUserSuperAdminUpdate,
  AdminWorkspace,
} from "./types";

/**
 * Lenient response schemas for the super-admin console.
 *
 * Same rules as the shared `api/schemas.ts`: every field carries a `.default()`
 * or `.nullable()` so a partially-drifted response still renders, and objects
 * are `.loose()` so unknown server fields pass through. Numbers default to 0
 * and strings to "", which is what the console tables already treat as "no
 * data" — a malformed payload degrades to an empty-looking row, never a crash.
 */

export const AdminWorkspaceSchema = z
  .object({
    id: z.string(),
    name: z.string().default(""),
    slug: z.string().default(""),
    description: z.string().nullable().default(null),
    avatar_url: z.string().nullable().default(null),
    issue_prefix: z.string().default(""),
    member_count: z.number().default(0),
    agent_count: z.number().default(0),
    issue_count: z.number().default(0),
    cli_version: z.string().nullable().default(null),
    owner_name: z.string().nullable().default(null),
    owner_email: z.string().nullable().default(null),
    runtime_online_count: z.number().default(0),
    tasks: z.number().default(0),
    window_days: z.number().default(7),
    last_active_at: z.string().nullable().default(null),
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
  })
  .loose();

export const AdminWorkspaceListSchema = z.array(AdminWorkspaceSchema);

export const AdminAgentSchema = z
  .object({
    id: z.string(),
    name: z.string().default(""),
    workspace_id: z.string().default(""),
    workspace_name: z.string().default(""),
    workspace_slug: z.string().default(""),
    runtime_mode: z.string().default(""),
    provider: z.string().nullable().default(null),
    status: z.string().default(""),
    runtime_status: z.string().nullable().default(null),
    last_seen_at: z.string().nullable().default(null),
    owner_id: z.string().nullable().default(null),
    owner_name: z.string().nullable().default(null),
    owner_email: z.string().nullable().default(null),
    running_count: z.number().default(0),
    queued_count: z.number().default(0),
    tasks: z.number().default(0),
    window_days: z.number().default(7),
    last_active_at: z.string().nullable().default(null),
    archived_at: z.string().nullable().default(null),
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
  })
  .loose();

export const AdminAgentListSchema = z.array(AdminAgentSchema);

export const AdminUserSchema = z
  .object({
    id: z.string(),
    name: z.string().default(""),
    email: z.string().default(""),
    avatar_url: z.string().nullable().default(null),
    is_super_admin: z.boolean().default(false),
    onboarded_at: z.string().nullable().default(null),
    created_at: z.string().default(""),
  })
  .loose();

export const AdminUserListSchema = z.array(AdminUserSchema);

export const AdminRuntimeSchema = z
  .object({
    id: z.string(),
    workspace_id: z.string().default(""),
    workspace_name: z.string().default(""),
    workspace_slug: z.string().default(""),
    daemon_id: z.string().nullable().default(null),
    name: z.string().default(""),
    custom_name: z.string().nullable().default(null),
    runtime_mode: z.string().default(""),
    provider: z.string().default(""),
    status: z.string().default(""),
    visibility: z.string().default(""),
    last_seen_at: z.string().nullable().default(null),
    created_at: z.string().default(""),
  })
  .loose();

export const AdminRuntimeListSchema = z.array(AdminRuntimeSchema);

export const AdminHealthReadinessSchema = z
  .object({
    status: z.string().default("unknown"),
    database: z.string().default("unknown"),
    migrations: z.string().default("unknown"),
    applied_migrations: z.number().default(0),
    required_migrations: z.number().default(0),
  })
  .loose();

export const AdminHealthSchema = z
  .object({
    server_version: z.string().default(""),
    pid: z.number().default(0),
    server_time: z.string().default(""),
    readiness: AdminHealthReadinessSchema.default({
      status: "unknown",
      database: "unknown",
      migrations: "unknown",
      applied_migrations: 0,
      required_migrations: 0,
    }),
    realtime: z.record(z.string(), z.unknown()).default({}),
    daemon_ws: z.record(z.string(), z.unknown()).default({}),
  })
  .loose();

export const EMPTY_ADMIN_HEALTH: AdminHealth = {
  server_version: "",
  pid: 0,
  server_time: "",
  readiness: {
    status: "unknown",
    database: "unknown",
    migrations: "unknown",
    applied_migrations: 0,
    required_migrations: 0,
  },
  realtime: {},
  daemon_ws: {},
};

export const AdminInstanceConfigValuesSchema = z
  .object({
    allow_signup: z.boolean().default(false),
    allowed_emails: z.array(z.string()).default([]),
    allowed_email_domains: z.array(z.string()).default([]),
    workspace_creation_disabled: z.boolean().default(false),
    usage_monthly_budget_usd: z.number().default(0),
    skillhub_base_url: z.string().default(""),
    skillhub_token_set: z.boolean().default(false),
    skillhub_token_hint: z.string().optional().default(""),
  })
  .loose();

export const AdminInstanceConfigSchema = z
  .object({
    values: AdminInstanceConfigValuesSchema.default({
      allow_signup: false,
      allowed_emails: [],
      allowed_email_domains: [],
      workspace_creation_disabled: false,
      usage_monthly_budget_usd: 0,
      skillhub_base_url: "",
      skillhub_token_set: false,
      skillhub_token_hint: "",
    }),
    env: AdminInstanceConfigValuesSchema.default({
      allow_signup: false,
      allowed_emails: [],
      allowed_email_domains: [],
      workspace_creation_disabled: false,
      usage_monthly_budget_usd: 0,
      skillhub_base_url: "",
      skillhub_token_set: false,
      skillhub_token_hint: "",
    }),
    overridden: z.array(z.string()).default([]),
  })
  .loose();

export const EMPTY_ADMIN_INSTANCE_CONFIG_VALUES: AdminInstanceConfigValues = {
  allow_signup: false,
  allowed_emails: [],
  allowed_email_domains: [],
  workspace_creation_disabled: false,
  usage_monthly_budget_usd: 0,
  skillhub_base_url: "",
  skillhub_token_set: false,
  skillhub_token_hint: "",
};

export const AdminSkillHubTestResultSchema = z
  .object({
    ok: z.boolean().default(false),
    anonymous: z.boolean().optional(),
    identity: z.string().optional(),
    total: z.number().optional(),
    error: z.string().optional(),
  })
  .loose();

export const EMPTY_ADMIN_INSTANCE_CONFIG: AdminInstanceConfig = {
  values: EMPTY_ADMIN_INSTANCE_CONFIG_VALUES,
  env: EMPTY_ADMIN_INSTANCE_CONFIG_VALUES,
  overridden: [],
};

export const AdminUserSuperAdminSchema = z
  .object({
    id: z.string().default(""),
    is_super_admin: z.boolean().default(false),
  })
  .loose();

export const EMPTY_ADMIN_USER_SUPER_ADMIN: AdminUserSuperAdminUpdate = {
  id: "",
  is_super_admin: false,
};

export const EMPTY_ADMIN_WORKSPACES: AdminWorkspace[] = [];
export const EMPTY_ADMIN_AGENTS: AdminAgent[] = [];
export const EMPTY_ADMIN_USERS: AdminUser[] = [];
export const EMPTY_ADMIN_RUNTIMES: AdminRuntime[] = [];

// --- Platform usage -------------------------------------------------------
// The payload is large and mostly numeric, so the shared `n` / `s` field
// schemas keep it short: every scalar defaults, every array defaults to [],
// and a partially-drifted response degrades to zeros instead of blanking the
// screen.

const n = z.number().default(0);
const s = z.string().default("");

// Latency fields shared by every leaderboard row schema.
const latency = {
  p50_seconds: n,
  p95_seconds: n,
  avg_wait_seconds: n,
};

// Shared defaults for the two nested objects in the usage payload. They are
// declared once here and reused by both the schema `.default()` and
// `EMPTY_ADMIN_USAGE`, so the two can never drift.
const ADMIN_USAGE_KPIS_DEFAULT = {
  tasks: 0,
  failures: 0,
  fail_rate: 0,
  runtime_seconds: 0,
  cost_usd_ticks: 0,
  input_tokens: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
  total_tokens: 0,
  active_workspaces: 0,
  active_users: 0,
  total_workspaces: 0,
  total_users: 0,
  total_issues: 0,
  total_agents: 0,
  total_runtimes: 0,
  online_runtimes: 0,
};

const ADMIN_USAGE_CLIENTS_DEFAULT = { daily: [], os: [], versions: [] };

const AdminUsageKpisSchema = z
  .object({
    tasks: n,
    failures: n,
    fail_rate: n,
    runtime_seconds: n,
    cost_usd_ticks: n,
    input_tokens: n,
    output_tokens: n,
    cache_read_tokens: n,
    cache_write_tokens: n,
    total_tokens: n,
    active_workspaces: n,
    active_users: n,
    total_workspaces: n,
    total_users: n,
    total_issues: n,
    total_agents: n,
    total_runtimes: n,
    online_runtimes: n,
  })
  .loose();

const AdminUsageTrendPointSchema = z
  .object({
    date: s,
    tasks: n,
    failures: n,
    runtime_seconds: n,
    cost_usd_ticks: n,
    input_tokens: n,
    output_tokens: n,
    cache_read_tokens: n,
    cache_write_tokens: n,
  })
  .loose();

const AdminUsageGrowthPointSchema = z
  .object({
    date: s,
    signups: n,
    workspaces: n,
    issues: n,
    agents: n,
    chat_messages: n,
  })
  .loose();

const AdminUsageFailureRowSchema = z.object({ reason: s, count: n }).loose();

const AdminUsageWorkspaceRowSchema = z
  .object({
    workspace_id: s,
    name: s,
    slug: s,
    tasks: n,
    runtime_seconds: n,
    ...latency,
    cost_usd_ticks: n,
    total_tokens: n,
  })
  .loose();

const AdminUsageAgentRowSchema = z
  .object({
    agent_id: s,
    name: s,
    workspace_name: s,
    tasks: n,
    runtime_seconds: n,
    ...latency,
    cost_usd_ticks: n,
    total_tokens: n,
  })
  .loose();

const AdminUsageRuntimeRowSchema = z
  .object({
    runtime_id: s,
    name: s,
    provider: s,
    workspace_name: s,
    tasks: n,
    runtime_seconds: n,
    ...latency,
    cost_usd_ticks: n,
    total_tokens: n,
  })
  .loose();

const AdminUsageProjectRowSchema = z
  .object({
    project_id: s,
    name: s,
    workspace_name: s,
    tasks: n,
    runtime_seconds: n,
    ...latency,
    cost_usd_ticks: n,
    total_tokens: n,
  })
  .loose();

const AdminUsageModelRowSchema = z
  .object({ provider: s, model: s, cost_usd_ticks: n, total_tokens: n })
  .loose();

const AdminUsageClientPointSchema = z
  .object({ date: s, web: n, desktop: n })
  .loose();

const AdminUsageBreakdownRowSchema = z.object({ key: s, count: n }).loose();

const AdminUsageClientsSchema = z
  .object({
    daily: z.array(AdminUsageClientPointSchema).default([]),
    os: z.array(AdminUsageBreakdownRowSchema).default([]),
    versions: z.array(AdminUsageBreakdownRowSchema).default([]),
  })
  .loose();

const AdminUsageRuntimeProviderRowSchema = z
  .object({ provider: s, total: n, online: n })
  .loose();

const ADMIN_USAGE_ACTIVE_DEFAULT = {
  dau: 0,
  wau: 0,
  mau: 0,
  prev_week_users: 0,
  returning_users: 0,
  retention_7d: 0,
};

const AdminUsageActiveSchema = z
  .object({
    dau: n,
    wau: n,
    mau: n,
    prev_week_users: n,
    returning_users: n,
    retention_7d: n,
  })
  .loose();

const ADMIN_USAGE_BUDGET_DEFAULT = {
  configured: false,
  monthly_usd_ticks: 0,
  month_to_date_ticks: 0,
  overage_ticks: 0,
  used_fraction: 0,
};

const AdminUsageBudgetSchema = z
  .object({
    configured: z.boolean().default(false),
    monthly_usd_ticks: n,
    month_to_date_ticks: n,
    overage_ticks: n,
    used_fraction: n,
  })
  .loose();

export const AdminUsageSchema = z
  .object({
    range_days: n,
    generated_at: s,
    kpis: AdminUsageKpisSchema.default(ADMIN_USAGE_KPIS_DEFAULT),
    trend: z.array(AdminUsageTrendPointSchema).default([]),
    growth: z.array(AdminUsageGrowthPointSchema).default([]),
    failure_reasons: z.array(AdminUsageFailureRowSchema).default([]),
    by_workspace: z.array(AdminUsageWorkspaceRowSchema).default([]),
    by_agent: z.array(AdminUsageAgentRowSchema).default([]),
    by_runtime: z.array(AdminUsageRuntimeRowSchema).default([]),
    by_project: z.array(AdminUsageProjectRowSchema).default([]),
    by_model: z.array(AdminUsageModelRowSchema).default([]),
    clients: AdminUsageClientsSchema.default(ADMIN_USAGE_CLIENTS_DEFAULT),
    runtime_fleet: z.array(AdminUsageRuntimeProviderRowSchema).default([]),
    active: AdminUsageActiveSchema.default(ADMIN_USAGE_ACTIVE_DEFAULT),
    budget: AdminUsageBudgetSchema.default(ADMIN_USAGE_BUDGET_DEFAULT),
  })
  .loose();

export const EMPTY_ADMIN_USAGE_KPIS: AdminUsage["kpis"] = ADMIN_USAGE_KPIS_DEFAULT;

export const EMPTY_ADMIN_USAGE: AdminUsage = {
  range_days: 0,
  generated_at: "",
  kpis: EMPTY_ADMIN_USAGE_KPIS,
  trend: [],
  growth: [],
  failure_reasons: [],
  by_workspace: [],
  by_agent: [],
  by_runtime: [],
  by_project: [],
  by_model: [],
  clients: ADMIN_USAGE_CLIENTS_DEFAULT,
  runtime_fleet: [],
  active: ADMIN_USAGE_ACTIVE_DEFAULT,
  budget: ADMIN_USAGE_BUDGET_DEFAULT,
};

// --- Platform reports -----------------------------------------------------
// Same lenient rules as the usage payload: every scalar defaults, every array
// defaults to [], so a partial server response degrades to empty sections.

const AdminStatsCountRowSchema = z.object({ key: s, count: n }).loose();

const AdminStatsDayPointSchema = z
  .object({ date: s, issues_created: n, comments: n })
  .loose();

const AdminStatsCreatorRowSchema = z
  .object({ user_id: s, name: s, email: s, issues: n, comments: n })
  .loose();

const AdminStatsProjectRowSchema = z
  .object({
    project_id: s,
    title: s,
    workspace_name: s,
    issues: n,
    done: n,
    open: n,
  })
  .loose();

const AdminStatsCLIRowSchema = z.object({ version: s, count: n }).loose();

export const AdminStatsSchema = z
  .object({
    range_days: n,
    generated_at: s,
    issue_status: z.array(AdminStatsCountRowSchema).default([]),
    issue_priority: z.array(AdminStatsCountRowSchema).default([]),
    throughput: z.array(AdminStatsDayPointSchema).default([]),
    top_creators: z.array(AdminStatsCreatorRowSchema).default([]),
    projects: z.array(AdminStatsProjectRowSchema).default([]),
    cli_versions: z.array(AdminStatsCLIRowSchema).default([]),
  })
  .loose();

export const EMPTY_ADMIN_STATS: AdminStats = {
  range_days: 0,
  generated_at: "",
  issue_status: [],
  issue_priority: [],
  throughput: [],
  top_creators: [],
  projects: [],
  cli_versions: [],
};

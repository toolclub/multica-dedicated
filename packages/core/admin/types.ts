/**
 * Super-admin console domain types.
 *
 * These mirror the `/api/admin/*` responses from
 * `server/internal/handler/admin_console.go`. They are intentionally separate
 * from the workspace-scoped `Workspace` / `User` types: the console reads
 * cross-workspace rollups (member/agent/issue counts, workspace names on
 * runtimes) that the product types do not carry, and keeping them apart means
 * an upstream change to `Workspace` cannot silently reshape the console.
 */

export interface AdminWorkspace {
  id: string;
  name: string;
  slug: string;
  description: string | null;
  avatar_url: string | null;
  issue_prefix: string;
  member_count: number;
  agent_count: number;
  issue_count: number;
  /** Freshest `cli_version` reported by the workspace's runtimes; null until a runtime checks in. */
  cli_version: string | null;
  /** Current owners (role=owner), earliest first, joined with ", "; null when the workspace has no owner row. */
  owner_name: string | null;
  owner_email: string | null;
  /** Runtimes reporting `online` right now. */
  runtime_online_count: number;
  /** Tasks the workspace's agents completed inside the selected window. */
  tasks: number;
  /** The window (days) `tasks` covers; the console defaults to 7. */
  window_days: number;
  /** When the workspace's agents last completed a task (within a scan bounded to at least 30 days); null when none. */
  last_active_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface AdminAgent {
  id: string;
  name: string;
  workspace_id: string;
  workspace_name: string;
  workspace_slug: string;
  runtime_mode: string;
  provider: string | null;
  /** The agent's own lifecycle state: idle / working / blocked / error / offline. */
  status: string;
  /** Reachability of the runtime the agent is bound to: online / offline; null when unbound. */
  runtime_status: string | null;
  last_seen_at: string | null;
  /** The member the agent belongs to (agent.owner_id); null for global/system agents. */
  owner_id: string | null;
  owner_name: string | null;
  owner_email: string | null;
  /** Tasks running / queued right now. */
  running_count: number;
  queued_count: number;
  /** Tasks the agent completed inside the selected window. */
  tasks: number;
  /** The window (days) `tasks` covers; the console defaults to 7. */
  window_days: number;
  last_active_at: string | null;
  archived_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface AdminUser {
  id: string;
  name: string;
  email: string;
  avatar_url: string | null;
  is_super_admin: boolean;
  onboarded_at: string | null;
  created_at: string;
}

export interface AdminRuntime {
  id: string;
  workspace_id: string;
  workspace_name: string;
  workspace_slug: string;
  daemon_id: string | null;
  name: string;
  custom_name: string | null;
  runtime_mode: string;
  provider: string;
  status: string;
  visibility: string;
  last_seen_at: string | null;
  created_at: string;
}

export interface AdminHealthReadiness {
  status: string;
  database: string;
  migrations: string;
  applied_migrations: number;
  required_migrations: number;
}

export interface AdminHealth {
  server_version: string;
  pid: number;
  server_time: string;
  readiness: AdminHealthReadiness;
  realtime: Record<string, unknown>;
  daemon_ws: Record<string, unknown>;
}

/** The runtime-editable instance settings. */
export interface AdminInstanceConfigValues {
  allow_signup: boolean;
  allowed_emails: string[];
  allowed_email_domains: string[];
  workspace_creation_disabled: boolean;
  /** Platform-usage monthly cost budget in US dollars; 0 = no budget. */
  usage_monthly_budget_usd: number;
  /** Effective SkillHub registry base URL; empty disables the source. */
  skillhub_base_url: string;
  /** Whether a registry token is configured (the token itself is write-only). */
  skillhub_token_set: boolean;
  /** Last-four hint for the configured token; absent when none is stored. */
  skillhub_token_hint?: string;
}

export interface AdminInstanceConfig {
  /** What the server currently enforces. */
  values: AdminInstanceConfigValues;
  /** The boot/env default, i.e. what "reset" restores. */
  env: AdminInstanceConfigValues;
  /** Keys with an explicit override row. */
  overridden: string[];
}

/**
 * Partial write for instance settings. A field sent as `null` (or omitted)
 * clears that override and restores the env default; a present value sets it.
 */
export interface AdminInstanceConfigUpdate {
  allow_signup?: boolean | null;
  allowed_emails?: string[] | null;
  allowed_email_domains?: string[] | null;
  workspace_creation_disabled?: boolean | null;
  usage_monthly_budget_usd?: number | null;
  /**
   * Registry settings. A null base URL clears the override; an absent/empty
   * token keeps the stored one (the API never returns it to resend).
   */
  skillhub_base_url?: string | null;
  skillhub_token?: string | null;
  clear_skillhub_token?: boolean;
}

export interface AdminSkillHubTestResult {
  ok: boolean;
  anonymous?: boolean;
  identity?: string;
  total?: number;
  error?: string;
}

export interface AdminUserSuperAdminUpdate {
  id: string;
  is_super_admin: boolean;
}

// ---------------------------------------------------------------------------
// Platform usage (GET /api/admin/usage). Every number is derived read-only from
// task_usage_hourly / agent_task_queue / client_usage_daily / base tables; cost
// is in cost_usd_ticks (1e-10 USD) and formatted on the client.
// ---------------------------------------------------------------------------

export interface AdminUsageKpis {
  tasks: number;
  failures: number;
  /** failures / tasks over the window, 0 when there were no tasks. */
  fail_rate: number;
  runtime_seconds: number;
  cost_usd_ticks: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  total_tokens: number;
  active_workspaces: number;
  active_users: number;
  total_workspaces: number;
  total_users: number;
  total_issues: number;
  total_agents: number;
  total_runtimes: number;
  online_runtimes: number;
}

export interface AdminUsageTrendPoint {
  date: string;
  tasks: number;
  failures: number;
  runtime_seconds: number;
  cost_usd_ticks: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export interface AdminUsageGrowthPoint {
  date: string;
  signups: number;
  workspaces: number;
  issues: number;
  agents: number;
  chat_messages: number;
}

export interface AdminUsageFailureRow {
  reason: string;
  count: number;
}

export interface AdminUsageWorkspaceRow {
  workspace_id: string;
  name: string;
  slug: string;
  tasks: number;
  runtime_seconds: number;
  /** Median run time per terminal task, in seconds. */
  p50_seconds: number;
  /** 95th-percentile run time per terminal task, in seconds. */
  p95_seconds: number;
  /** Average seconds between dispatch (or creation) and start. */
  avg_wait_seconds: number;
  cost_usd_ticks: number;
  total_tokens: number;
}

export interface AdminUsageAgentRow {
  agent_id: string;
  name: string;
  workspace_name: string;
  tasks: number;
  /** Wall-clock seconds the agent spent running tasks in the window. */
  runtime_seconds: number;
  p50_seconds: number;
  p95_seconds: number;
  avg_wait_seconds: number;
  cost_usd_ticks: number;
  total_tokens: number;
}

export interface AdminUsageRuntimeRow {
  runtime_id: string;
  name: string;
  provider: string;
  workspace_name: string;
  tasks: number;
  /** Wall-clock seconds the runtime spent running tasks in the window. */
  runtime_seconds: number;
  p50_seconds: number;
  p95_seconds: number;
  avg_wait_seconds: number;
  cost_usd_ticks: number;
  total_tokens: number;
}

export interface AdminUsageProjectRow {
  project_id: string;
  name: string;
  workspace_name: string;
  tasks: number;
  runtime_seconds: number;
  p50_seconds: number;
  p95_seconds: number;
  avg_wait_seconds: number;
  cost_usd_ticks: number;
  total_tokens: number;
}

export interface AdminUsageModelRow {
  provider: string;
  model: string;
  cost_usd_ticks: number;
  total_tokens: number;
}

export interface AdminUsageClientPoint {
  date: string;
  web: number;
  desktop: number;
}

export interface AdminUsageBreakdownRow {
  key: string;
  count: number;
}

export interface AdminUsageClients {
  daily: AdminUsageClientPoint[];
  os: AdminUsageBreakdownRow[];
  versions: AdminUsageBreakdownRow[];
}

export interface AdminUsageRuntimeProviderRow {
  provider: string;
  total: number;
  online: number;
}

/** Active users + rolling week-over-week retention. */
export interface AdminUsageActive {
  dau: number;
  wau: number;
  mau: number;
  prev_week_users: number;
  returning_users: number;
  /** returning_users / prev_week_users, 0 when the prior window was empty. */
  retention_7d: number;
}

/** Month-to-date cost against the operator-configured monthly budget. */
export interface AdminUsageBudget {
  configured: boolean;
  monthly_usd_ticks: number;
  month_to_date_ticks: number;
  overage_ticks: number;
  used_fraction: number;
}

export interface AdminUsage {
  range_days: number;
  generated_at: string;
  kpis: AdminUsageKpis;
  trend: AdminUsageTrendPoint[];
  growth: AdminUsageGrowthPoint[];
  failure_reasons: AdminUsageFailureRow[];
  by_workspace: AdminUsageWorkspaceRow[];
  by_agent: AdminUsageAgentRow[];
  by_runtime: AdminUsageRuntimeRow[];
  by_project: AdminUsageProjectRow[];
  by_model: AdminUsageModelRow[];
  clients: AdminUsageClients;
  runtime_fleet: AdminUsageRuntimeProviderRow[];
  active: AdminUsageActive;
  budget: AdminUsageBudget;
}

// ---------------------------------------------------------------------------
// Platform reports (GET /api/admin/stats). Read-only aggregates over the base
// tables (issue / comment / project / agent_runtime); no cost or token data —
// that stays in AdminUsage.
// ---------------------------------------------------------------------------

export interface AdminStatsCountRow {
  key: string;
  count: number;
}

export interface AdminStatsDayPoint {
  date: string;
  issues_created: number;
  comments: number;
}

export interface AdminStatsCreatorRow {
  user_id: string;
  name: string;
  email: string;
  issues: number;
  comments: number;
}

export interface AdminStatsProjectRow {
  project_id: string;
  title: string;
  workspace_name: string;
  issues: number;
  done: number;
  open: number;
}

export interface AdminStatsCLIRow {
  version: string;
  count: number;
}

export interface AdminStats {
  range_days: number;
  generated_at: string;
  /** Issue count per status (current backlog shape, all-time). */
  issue_status: AdminStatsCountRow[];
  issue_priority: AdminStatsCountRow[];
  /** Issues opened and comments written per day over the window. */
  throughput: AdminStatsDayPoint[];
  /** Members ranked by issues opened + comments written in the window. */
  top_creators: AdminStatsCreatorRow[];
  /** Projects with the most issues opened in the window. */
  projects: AdminStatsProjectRow[];
  /** Registered runtimes per reported CLI version ("" = not reported). */
  cli_versions: AdminStatsCLIRow[];
}

// @vitest-environment node
import { describe, it, expect } from "vitest";
import { parseWithFallback } from "../api/schema";
import {
  AdminAgentListSchema,
  AdminHealthSchema,
  AdminRuntimeListSchema,
  AdminUsageSchema,
  AdminUserListSchema,
  AdminUserSuperAdminSchema,
  AdminWorkspaceListSchema,
  AdminInstanceConfigSchema,
  EMPTY_ADMIN_AGENTS,
  EMPTY_ADMIN_HEALTH,
  EMPTY_ADMIN_INSTANCE_CONFIG,
  EMPTY_ADMIN_RUNTIMES,
  EMPTY_ADMIN_USAGE,
  EMPTY_ADMIN_USER_SUPER_ADMIN,
  EMPTY_ADMIN_USERS,
  EMPTY_ADMIN_WORKSPACES,
} from "./schemas";
import type {
  AdminAgent,
  AdminInstanceConfig,
  AdminRuntime,
  AdminUsage,
  AdminUser,
  AdminUserSuperAdminUpdate,
  AdminWorkspace,
} from "./types";

/**
 * Canonical boundary tests for the console's response parsing. The UI only
 * keeps the happy path; the leniency contract (missing counts default to 0,
 * a drifted payload degrades to the fallback instead of throwing) lives here.
 */
describe("admin console schemas", () => {
  it("parses the SkillHub registry projection and defaults it for older servers", () => {
    const parsed = AdminInstanceConfigSchema.parse({
      values: {
        skillhub_base_url: "https://skillhub.example.com",
        skillhub_token_set: true,
        skillhub_token_hint: "****cret",
      },
      env: {},
      overridden: ["skillhub_base_url", "skillhub_token"],
    });
    expect(parsed.values.skillhub_base_url).toBe("https://skillhub.example.com");
    expect(parsed.values.skillhub_token_set).toBe(true);
    expect(parsed.values.skillhub_token_hint).toBe("****cret");
    // Older servers omit the fields entirely: the token must read as absent.
    expect(parsed.env.skillhub_base_url).toBe("");
    expect(parsed.env.skillhub_token_set).toBe(false);
  });

  it("defaults missing rollup counts instead of failing the row", () => {
    const raw = [{ id: "ws1", name: "Acme", slug: "acme" }];
    const parsed = parseWithFallback<AdminWorkspace[]>(
      raw,
      AdminWorkspaceListSchema,
      EMPTY_ADMIN_WORKSPACES,
      { endpoint: "test" },
    );
    expect(parsed).toHaveLength(1);
    expect(parsed[0]).toMatchObject({
      id: "ws1",
      name: "Acme",
      member_count: 0,
      agent_count: 0,
      issue_count: 0,
      cli_version: null,
      owner_name: null,
      owner_email: null,
      runtime_online_count: 0,
      tasks: 0,
      window_days: 7,
      last_active_at: null,
    });
  });

  it("keeps the CLI version and owner seen on a workspace row", () => {
    const raw = [
      {
        id: "ws1",
        name: "Acme",
        slug: "acme",
        cli_version: "0.4.44-ldap.20260923.11",
        owner_name: "Ada",
        owner_email: "ada@example.com",
      },
    ];
    const parsed = parseWithFallback<AdminWorkspace[]>(
      raw,
      AdminWorkspaceListSchema,
      EMPTY_ADMIN_WORKSPACES,
      { endpoint: "test" },
    );
    expect(parsed[0]).toMatchObject({
      cli_version: "0.4.44-ldap.20260923.11",
      owner_name: "Ada",
      owner_email: "ada@example.com",
    });
  });

  it("falls back to the empty list when the payload is not an array", () => {
    const parsed = parseWithFallback<AdminWorkspace[]>(
      { nope: true },
      AdminWorkspaceListSchema,
      EMPTY_ADMIN_WORKSPACES,
      { endpoint: "test" },
    );
    expect(parsed).toEqual([]);
  });

  it("keeps unknown server fields (loose objects)", () => {
    const raw = [{ id: "ws1", name: "Acme", slug: "acme", future_field: "x" }];
    const parsed = parseWithFallback<AdminWorkspace[]>(
      raw,
      AdminWorkspaceListSchema,
      EMPTY_ADMIN_WORKSPACES,
      { endpoint: "test" },
    );
    expect((parsed[0] as unknown as Record<string, unknown>).future_field).toBe(
      "x",
    );
  });

  it("defaults an agent row's activity and runtime fields", () => {
    const raw = [{ id: "ag1", name: "Reviewer" }];
    const parsed = parseWithFallback<AdminAgent[]>(
      raw,
      AdminAgentListSchema,
      EMPTY_ADMIN_AGENTS,
      { endpoint: "test" },
    );
    expect(parsed[0]).toMatchObject({
      id: "ag1",
      name: "Reviewer",
      workspace_name: "",
      provider: null,
      runtime_status: null,
      running_count: 0,
      queued_count: 0,
      tasks: 0,
      window_days: 7,
      last_active_at: null,
      archived_at: null,
    });
  });

  it("defaults the super-admin flag to false for a user row", () => {
    const raw = [{ id: "u1", name: "Ada", email: "ada@example.com" }];
    const parsed = parseWithFallback<AdminUser[]>(
      raw,
      AdminUserListSchema,
      EMPTY_ADMIN_USERS,
      { endpoint: "test" },
    );
    expect(parsed[0]?.is_super_admin).toBe(false);
    expect(parsed[0]?.onboarded_at).toBeNull();
  });

  it("tolerates a runtime row with no workspace name yet", () => {
    const raw = [{ id: "rt1", name: "Mac" }];
    const parsed = parseWithFallback<AdminRuntime[]>(
      raw,
      AdminRuntimeListSchema,
      EMPTY_ADMIN_RUNTIMES,
      { endpoint: "test" },
    );
    expect(parsed[0]).toMatchObject({
      id: "rt1",
      workspace_name: "",
      last_seen_at: null,
      status: "",
    });
  });

  it("parses a healthy payload through the schema", () => {
    const raw = {
      server_version: "1.2.3",
      pid: 42,
      readiness: {
        status: "ok",
        database: "ok",
        migrations: "ok",
        applied_migrations: 10,
        required_migrations: 10,
      },
      realtime: { connections: 3 },
      daemon_ws: {},
    };
    const parsed = parseWithFallback(
      raw,
      AdminHealthSchema,
      EMPTY_ADMIN_HEALTH,
      { endpoint: "test" },
    );
    expect(parsed.server_version).toBe("1.2.3");
    expect(parsed.readiness.applied_migrations).toBe(10);
    expect(parsed.realtime).toEqual({ connections: 3 });
  });

  it("degrades a drifted health payload to the fallback shape", () => {
    const parsed = parseWithFallback(
      { server_version: 5, pid: "x", readiness: "ok" },
      AdminHealthSchema,
      EMPTY_ADMIN_HEALTH,
      { endpoint: "test" },
    );
    expect(parsed).toEqual(EMPTY_ADMIN_HEALTH);
  });

  it("parses an instance-config payload and defaults missing lists", () => {
    const raw = { values: { allow_signup: true }, env: {}, overridden: ["allow_signup"] };
    const parsed = parseWithFallback<AdminInstanceConfig>(
      raw,
      AdminInstanceConfigSchema,
      EMPTY_ADMIN_INSTANCE_CONFIG,
      { endpoint: "test" },
    );
    expect(parsed.values.allow_signup).toBe(true);
    expect(parsed.values.allowed_emails).toEqual([]);
    expect(parsed.overridden).toEqual(["allow_signup"]);
  });

  it("defaults a super-admin update payload", () => {
    const parsed = parseWithFallback<AdminUserSuperAdminUpdate>(
      { id: "u1" },
      AdminUserSuperAdminSchema,
      EMPTY_ADMIN_USER_SUPER_ADMIN,
      { endpoint: "test" },
    );
    expect(parsed).toEqual({ id: "u1", is_super_admin: false });
  });

  it("defaults the nested usage objects so a partial payload still renders", () => {
    const parsed = parseWithFallback<AdminUsage>(
      { range_days: 7, trend: [{ date: "2026-01-01", tasks: 3 }] },
      AdminUsageSchema,
      EMPTY_ADMIN_USAGE,
      { endpoint: "test" },
    );
    expect(parsed.range_days).toBe(7);
    expect(parsed.kpis.tasks).toBe(0);
    expect(parsed.clients.daily).toEqual([]);
    expect(parsed.runtime_fleet).toEqual([]);
    expect(parsed.trend[0]?.tasks).toBe(3);
    expect(parsed.trend[0]?.cost_usd_ticks).toBe(0);
  });

  it("degrades a malformed usage payload to the empty value", () => {
    const parsed = parseWithFallback<AdminUsage>(
      "not-an-object",
      AdminUsageSchema,
      EMPTY_ADMIN_USAGE,
      { endpoint: "test" },
    );
    expect(parsed).toEqual(EMPTY_ADMIN_USAGE);
  });
});

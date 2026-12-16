// @vitest-environment node

import { describe, expect, it } from "vitest";
import { ApiError } from "../../api";
import { appViewSchema, appOperationSchema, appAccountSchema, appAccountMatchesContext, isAppOperationPending, isLoopbackCallback, safeAppLink } from "./schema";
import { agentAppsKeys, agentAppsOptions, isAppOperationExpiredError } from "./queries";

describe("agent application response contracts", () => {
  it("defaults missing optional fields without granting editing or enabling tools", () => {
    const app = appViewSchema.parse({ definition: { id: "figma", name: "Figma" } });
    expect(app).toMatchObject({ installed: false, enabled: false, canEdit: false, status: "unknown", runtimeId: "", accounts: [], tools: [] });
    expect(app.definition.skills).toEqual([]);
  });

  it("keeps future statuses visible as unavailable instead of assuming connected", () => {
    const app = appViewSchema.parse({ definition: { id: "figma", name: "Figma" }, installed: true, status: "future_connected_mode" });
    expect(app.status).toBe("unknown");
    const operation = appOperationSchema.parse({ id: "op", agent_id: "a", app_id: "figma", status: "future_pending_mode" });
    expect(operation.status).toBe("unknown");
    expect(isAppOperationPending(operation)).toBe(false);
    expect(operation.automaticCallback).toBe(false);
    expect(appOperationSchema.parse({ id: "op", agent_id: "a", app_id: "figma", status: "awaiting_authorization", automatic_callback: true }).automaticCallback).toBe(true);
  });

  it("rejects malformed server data rather than fabricating a connection", () => {
    expect(appViewSchema.safeParse({ definition: null, installed: true }).success).toBe(false);
    expect(appViewSchema.safeParse({ definition: { id: "figma", name: "Figma" }, can_edit: "true" }).success).toBe(false);
    expect(appOperationSchema.safeParse({ id: "op", agent_id: null, app_id: "figma" }).success).toBe(false);
  });

  it("namespaces server data by workspace, agent and selected runtime", () => {
    expect(agentAppsKeys.agent("ws-1", "a")).not.toEqual(agentAppsKeys.agent("ws-2", "a"));
    expect(agentAppsOptions("ws", "a", "runtime-1").queryKey).not.toEqual(agentAppsOptions("ws", "a", "runtime-2").queryKey);
  });

  it("only links to credential-free HTTPS destinations", () => {
    for (const input of ["javascript:alert(1)", "data:text/html,hello", "http://example.com", "https://user:secret@example.com", "not a URL"]) {
      expect(safeAppLink(input)).toBeNull();
    }
    expect(safeAppLink("https://www.figma.com/oauth/mcp?state=example")).toBe("https://www.figma.com/oauth/mcp?state=example");
  });

  it("accepts only loopback OAuth callbacks with state and an authorization result", () => {
    for (const host of ["127.0.0.1", "localhost", "[::1]"]) {
      expect(isLoopbackCallback(`http://${host}:1234/callback?code=example&state=state`)).toBe(true);
    }
    for (const value of ["https://figma.com/callback?code=x&state=s", "http://127.0.0.1.evil.test/callback?code=x&state=s", "http://user@localhost/callback?code=x&state=s", "http://localhost/callback?code=x", "http://localhost/callback?code=x&state=s#fragment", "javascript:alert(1)"]) {
      expect(isLoopbackCallback(value)).toBe(false);
    }
  });

  it("only reuses an account for the same runtime, provider and agent owner", () => {
    const account = appAccountSchema.parse({ id: "account", runtime_id: "runtime", provider: "codex", owner_id: "owner", status: "needs_authorization" });
    const context = { runtimeId: "runtime", provider: "codex", ownerId: "owner" };
    expect(appAccountMatchesContext(account, context)).toBe(true);
    for (const change of [{ runtimeId: "other" }, { provider: "pi" }, { ownerId: "new-owner" }]) {
      expect(appAccountMatchesContext(account, { ...context, ...change })).toBe(false);
    }
    expect(appAccountMatchesContext({ ...account, status: "runtime_changed" }, context)).toBe(false);
    const unknownOwner = appAccountSchema.parse({ id: "account", runtime_id: "runtime", provider: "codex" });
    expect(unknownOwner.ownerId).toBe("");
    expect(appAccountMatchesContext(unknownOwner, context)).toBe(false);
  });

  it("parses connector routing and defaults the authorization client to its original provider", () => {
    const app = appViewSchema.parse({ definition: { id: "figma", name: "Figma", authorization_providers: { pi: "opencode" }, default_authorization_provider: "claude" }, daemon_id: "machine" });
    expect(app.daemonId).toBe("machine");
    expect(app.definition.authorizationProviders).toEqual({ pi: "opencode" });
    expect(app.definition.defaultAuthorizationProvider).toBe("claude");
    const account = appAccountSchema.parse({ id: "account", provider: "codex" });
    expect(account.authorizationProvider).toBe("codex");
    expect(account.daemonId).toBe("");
    expect(appViewSchema.parse({ definition: { id: "figma", name: "Figma" } }).definition.authorizationProviders).toEqual({});
    expect(appViewSchema.safeParse({ definition: { id: "figma", name: "Figma", authorization_providers: { pi: 42 } } }).success).toBe(false);
  });

  it.each(["claude", "opencode"])("reuses a managed %s authorization only on the same owner and execution machine", (authorizationProvider) => {
    const account = appAccountSchema.parse({ id: "account", runtime_id: "original-runtime", provider: "pi", authorization_provider: authorizationProvider, daemon_id: "machine", owner_id: "owner", status: "connected" });
    for (const provider of ["codex", "claude", "opencode", "pi", "cursor", "future-executor"]) {
      const context = { runtimeId: "other-runtime", provider, ownerId: "owner", daemonId: "machine" };
      expect(appAccountMatchesContext(account, context)).toBe(true);
      for (const change of [{ daemonId: "other-machine" }, { daemonId: "" }, { ownerId: "other-owner" }, { provider: "" }]) {
        expect(appAccountMatchesContext(account, { ...context, ...change })).toBe(false);
      }
      expect(appAccountMatchesContext({ ...account, daemonId: "" }, context)).toBe(false);
      expect(appAccountMatchesContext({ ...account, authorizationProvider: "codex", managed: false }, context)).toBe(false);
    }
  });

  it("only treats missing or expired operations as an expired authorization attempt", () => {
    for (const status of [404, 410]) expect(isAppOperationExpiredError(new ApiError("operation_unavailable", status, ""))).toBe(true);
    for (const status of [401, 403, 429, 500, 503]) expect(isAppOperationExpiredError(new ApiError("request_failed", status, ""))).toBe(false);
    expect(isAppOperationExpiredError(new Error("network unavailable"))).toBe(false);
  });
});

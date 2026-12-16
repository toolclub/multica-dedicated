import { z } from "zod";
import { builtinAppConnectors } from "./catalog.generated";

const strings = z.array(z.string()).nullish().transform((value) => value ?? []);
const text = z.string().nullish().transform((value) => value ?? "");
const skillSummarySchema = z.object({ name: z.string(), description: text });

const connectorSchema = z.object({ id: z.string(), name: z.string(), executable: text, managed: z.boolean().default(false), install: z.record(z.string(), z.string()).default({}) });

export const appDefinitionSchema = z.object({
  id: z.string(), name: z.string(), description: text, category: text,
 connectors: z.array(connectorSchema).nullish().transform((v) => v ?? builtinAppConnectors),
  website: text, author: text, icon: text, version: text, endpoint: text,
  source: text, source_revision: text, skills: strings,
  skill_details: z.array(skillSummarySchema).nullish().transform((value) => value ?? []),
  supported_providers: strings,
  default_authorization_provider: text,
  authorization_providers: z.record(z.string(), z.string()).nullish().transform((value) => value ?? {}),
}).transform((value) => ({
  id: value.id, name: value.name, description: value.description, connectors: value.connectors,
  category: value.category, website: value.website, author: value.author,
  icon: value.icon, version: value.version, endpoint: value.endpoint,
  source: value.source, sourceRevision: value.source_revision, skills: value.skills,
  skillDetails: value.skill_details, supportedProviders: value.supported_providers, authorizationProviders: value.authorization_providers, defaultAuthorizationProvider: value.default_authorization_provider,
}));
export type AppDefinition = z.infer<typeof appDefinitionSchema>;

export const appAccountSchema = z.object({
  id: z.string(), label: text, runtime_id: text, provider: text, owner_id: text, daemon_id: text, authorization_provider: text,
  status: text, connected_at: text, managed: z.boolean().optional(),
}).transform((value) => ({
  id: value.id, label: value.label, runtimeId: value.runtime_id,
 managed: value.managed ?? builtinAppConnectors.some((c) => c.id === (value.authorization_provider || value.provider) && c.managed),
  provider: value.provider, ownerId: value.owner_id, daemonId: value.daemon_id, authorizationProvider: value.authorization_provider || value.provider, status: value.status, connectedAt: value.connected_at,
}));
export type AppAccount = z.infer<typeof appAccountSchema>;

export function appAccountMatchesContext(account: AppAccount, context: {
  runtimeId: string; provider: string; daemonId?: string; ownerId: string | null | undefined;
}): boolean {
  if (account.ownerId !== (context.ownerId ?? "") || account.status === "runtime_changed") return false;
  if (account.managed) {
    return !!account.ownerId && !!account.daemonId && account.daemonId === context.daemonId
      && !!context.provider;
  }
  return account.runtimeId === context.runtimeId && account.provider === context.provider;
}
export const appToolSchema = z.object({
  name: z.string(), description: text, enabled: z.boolean().default(false),
});
const appStatusSchema = z.enum([
  "not_connected", "connected", "disabled", "needs_authorization",
  "runtime_changed", "runtime_offline", "unsupported", "shared_unavailable", "unknown",
]).catch("unknown");
export const appViewSchema = z.object({
  definition: appDefinitionSchema,
  installed: z.boolean().default(false), enabled: z.boolean().default(false),
  status: appStatusSchema, reason: text, runtime_id: text, provider: text, daemon_id: text,
  can_edit: z.boolean().default(false), selected_account_id: text,
  accounts: z.array(appAccountSchema).nullish().transform((value) => value ?? []),
  tools: z.array(appToolSchema).nullish().transform((value) => value ?? []),
  skills: z.array(skillSummarySchema).nullish().transform((value) => value ?? []),
  skill_count: z.number().int().nonnegative().default(0),
  tool_count: z.number().int().nonnegative().default(0),
}).transform((value) => ({
  definition: value.definition, installed: value.installed, enabled: value.enabled,
  status: value.status, reason: value.reason, runtimeId: value.runtime_id, daemonId: value.daemon_id,
  provider: value.provider, canEdit: value.can_edit, selectedAccountId: value.selected_account_id,
  accounts: value.accounts, tools: value.tools, skills: value.skills, skillCount: value.skill_count, toolCount: value.tool_count,
}));
export type AgentApp = z.infer<typeof appViewSchema>;
export type AppStatus = AgentApp["status"];
export const appCatalogSchema = z.object({ items: z.array(appDefinitionSchema) });
export const agentAppsSchema = z.object({ items: z.array(appViewSchema) });

export const appOperationSchema = z.object({
  id: z.string(), agent_id: z.string(), app_id: z.string(),
  status: z.enum(["pending", "awaiting_authorization", "connected", "failed", "cancelled", "expired", "unknown"]).catch("unknown"),
  authorization_provider: text, authorization_url: text, error_code: text, expires_at: text, automatic_callback: z.boolean().default(false),
}).transform((value) => ({
  id: value.id, agentId: value.agent_id, appId: value.app_id, status: value.status,
  ...(value.authorization_provider ? { authorizationProvider: value.authorization_provider } : {}),
  authorizationUrl: value.authorization_url, errorCode: value.error_code, expiresAt: value.expires_at, automaticCallback: value.automatic_callback,
}));
export type AppOperation = z.infer<typeof appOperationSchema>;
export const appSkillSchema = z.object({ name: z.string(), description: text, content: text });
export type AppSkill = z.infer<typeof appSkillSchema>;

export function isAppOperationPending(operation: AppOperation | undefined): boolean {
  return operation?.status === "pending" || operation?.status === "awaiting_authorization";
}

export function safeAppLink(value: string): string | null {
  try {
    const url = new URL(value);
    return url.protocol === "https:" && !url.username && !url.password ? url.href : null;
  } catch {
    return null;
  }
}

export function isLoopbackCallback(value: string): boolean {
  try {
    const url = new URL(value);
    return url.protocol === "http:" && ["127.0.0.1", "localhost", "[::1]"].includes(url.hostname)
      && !url.username && !url.password && !url.hash && !!url.searchParams.get("state")
      && (!!url.searchParams.get("code") || !!url.searchParams.get("error"));
  } catch {
    return false;
  }
}

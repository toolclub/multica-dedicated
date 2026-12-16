import type { ZodType } from "zod";
import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";
import {
  appCatalogSchema, agentAppsSchema, appViewSchema, appOperationSchema, appSkillSchema,
  type AppDefinition, type AgentApp, type AppOperation, type AppSkill,
} from "./schema";

const base = "/api/seeyon/agentapps";
const segment = (value: string) => encodeURIComponent(value);
const appPath = (agentId: string, appId: string) => `/agents/${segment(agentId)}/apps/${segment(appId)}`;
async function request(path: string, wsId: string, method = "GET", body?: unknown) {
  return api.requestJSON(base + path, {
    method, headers: { "X-Workspace-ID": wsId },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  });
}
async function parsed<T>(path: string, wsId: string, schema: ZodType, method = "GET", body?: unknown): Promise<T> {
  const result = parseWithFallback<T | null>(await request(path, wsId, method, body), schema, null, {
    endpoint: base + path,
    redact: ["authorization_url", "callback_url"],
  });
  if (result === null) throw new Error("Invalid application response");
  return result;
}
export const agentAppsApi = {
  catalog: (wsId: string) => parsed<{ items: AppDefinition[] }>("/catalog", wsId, appCatalogSchema),
  list: (wsId: string, agentId: string) => parsed<{ items: AgentApp[] }>(`/agents/${segment(agentId)}/apps`, wsId, agentAppsSchema),
  detail: (wsId: string, agentId: string, appId: string) => parsed<AgentApp>(appPath(agentId, appId), wsId, appViewSchema),
  connect: (wsId: string, agentId: string, appId: string, input: { label?: string; accountId?: string } = {}) => parsed<AppOperation>(`${appPath(agentId, appId)}/connect`, wsId, appOperationSchema, "POST", { label: input.label, account_id: input.accountId }),
  operation: (wsId: string, operationId: string) => parsed<AppOperation>(`/operations/${segment(operationId)}`, wsId, appOperationSchema),
  callback: (wsId: string, operationId: string, callbackUrl: string) => parsed<AppOperation>(`/operations/${segment(operationId)}/callback`, wsId, appOperationSchema, "POST", { callback_url: callbackUrl }),
  setEnabled: (wsId: string, agentId: string, appId: string, enabled: boolean) => parsed<AgentApp>(`${appPath(agentId, appId)}/enabled`, wsId, appViewSchema, "PUT", { enabled }),
  setTools: (wsId: string, agentId: string, appId: string, enabledTools: string[]) => parsed<AgentApp>(`${appPath(agentId, appId)}/tools`, wsId, appViewSchema, "PUT", { enabled_tools: enabledTools }),
  refresh: (wsId: string, agentId: string, appId: string) => parsed<AgentApp>(`${appPath(agentId, appId)}/refresh`, wsId, appViewSchema, "POST"),
  selectAccount: (wsId: string, agentId: string, appId: string, accountId: string) => parsed<AgentApp>(`${appPath(agentId, appId)}/account`, wsId, appViewSchema, "PUT", { account_id: accountId }),
  async disconnectAccount(wsId: string, agentId: string, appId: string, accountId: string): Promise<void> {
    await request(`${appPath(agentId, appId)}/accounts/${segment(accountId)}`, wsId, "DELETE");
  },
  async remove(wsId: string, agentId: string, appId: string): Promise<void> {
    await request(appPath(agentId, appId), wsId, "DELETE");
  },
  async forget(wsId: string, agentId: string, appId: string, accountId = ""): Promise<void> {
    const path = appPath(agentId, appId) + (accountId ? `/accounts/${segment(accountId)}` : "");
    await request(`${path}?scope=server`, wsId, "DELETE");
  },
  skill: (wsId: string, appId: string, name: string) => parsed<AppSkill>(`/catalog/${segment(appId)}/skills/${segment(name)}`, wsId, appSkillSchema),
};

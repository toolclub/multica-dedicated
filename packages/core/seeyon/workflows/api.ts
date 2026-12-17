import { z } from "zod";
import { api, parseWithFallback } from "../../api";
import { credentialConfirmationHeaders, withCredentialSharingConfirmation } from "../sharing/credential-confirmation";
import {
  graphToWire,
  documentSchema,
  revisionSchema,
  workflowExecutionSchema,
  workflowIssueFactSchema,
  type WorkflowExecution,
  type WorkflowExecutionAction,
  type WorkflowExecutionInput,
  type WorkflowGraph,
  type WorkflowDocument,
  type WorkflowOwner,
  type WorkflowRevision,
} from "./schema";
const base = "/api/seeyon/workflows";
async function request(path: string, method = "GET", body?: unknown, headers?: Record<string, string>) {
  return api.requestJSON(base + path, {
    method,
    ...(headers ? { headers } : {}),
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  });
}
async function document(
  path: string,
  method = "GET",
  body?: unknown,
): Promise<WorkflowDocument> {
  const parsed = parseWithFallback<WorkflowDocument | null>(
    await request(path, method, body),
    documentSchema,
    null,
    { endpoint: base + path },
  );
  if (!parsed) throw new Error("Invalid workflow response");
  return parsed;
}
const libraryPage = z.object({
  items: z.array(z.object({
    document_id: z.string(), issue_id: z.string(), identifier: z.string(),
    in_review_at: z.string().datetime({offset:true}).nullish().catch(undefined),
    title: z.string(), parent_title: z.string(), state: z.string(), round: z.number(),
    source_template_id: z.string().nullish(), source_template_revision: z.number().int().positive().nullish(),
  })),
  next: z.string().default(""),
});

const workflowConfigSchema = z.object({
  enabled: z.boolean(),
  supports_status_intent: z.boolean().optional(),
  supports_workflow_library: z.boolean().optional(),
  supports_workflow_decisions: z.boolean().optional().catch(undefined),
  supports_node_only_rework: z.boolean().optional().catch(undefined),
});
const segment = (id: string) => encodeURIComponent(id);
export const workflowApi = {
  async panelChat(id: string, agentId: string, kind = "reference") {
    const path = `/${kind === "template" ? "templates" : "references"}/${segment(id)}/panel-chat?agent_id=${segment(agentId)}`;
    const parsed = parseWithFallback<{session_id: string} | null>(
      await request(path), z.object({session_id: z.union([z.literal(""), z.string().uuid()])}), null, {endpoint:base+path},
    );
    if (!parsed) throw new Error("Invalid workflow chat response");
    return parsed.session_id;
  },
  async library(view: "runs" | "mine" | "completed" | "assigned" | "decisions", templateId: string, before: string) {
    const params = new URLSearchParams({ view });
    if (templateId) params.set("template", templateId);
    if (before) params.set("before", before);
    const page = parseWithFallback<z.infer<typeof libraryPage> | null>(await request(`/library?${params}`), libraryPage, null, {endpoint: base + "/library"});
    if (!page) throw new Error("Invalid workflow library response");
    return page;
  },
  async issueFacts(issueIds: string[]) {
    const parsed = parseWithFallback<z.infer<typeof workflowIssueFactSchema>[] | null>(await request("/issue-facts", "POST", {issue_ids:issueIds}), z.array(workflowIssueFactSchema), null, {endpoint:base+"/issue-facts"});
    if (!parsed) throw new Error("Invalid workflow issue facts response");
    return parsed;
  },
  async execution(id: string): Promise<WorkflowExecution> {
    const path = `/references/${segment(id)}/execution`;
    const parsed = parseWithFallback<WorkflowExecution | null>(
      await request(path), workflowExecutionSchema, null, { endpoint: base + path },
    );
    if (!parsed) throw new Error("Invalid workflow execution response");
    return parsed;
  },
  async executionAction(id: string, action: WorkflowExecutionAction, input: WorkflowExecutionInput = {}): Promise<WorkflowExecution> {
    const path = `/references/${segment(id)}/execution/${action}`;
    const { planHash, nodeId, nodeOnly, observedDownstreamIds, issueRevision, dispatchEpoch, authorizeExecution, confirmedStops, acceptanceEvidence, ...rest } = input;
    const run = (confirmed: boolean) => request(path, "POST", {
      ...rest, acceptance_evidence: acceptanceEvidence, plan_hash: planHash, node_id: nodeId,
      node_only: nodeOnly, observed_downstream_ids: observedDownstreamIds, issue_revision: issueRevision, dispatch_epoch: dispatchEpoch,
      authorize_execution: authorizeExecution,
      confirmed_stops: confirmedStops?.map(({taskId,dispatchedAt})=>({task_id:taskId,dispatched_at:dispatchedAt})),
    }, credentialConfirmationHeaders(confirmed));
    const raw = action === "confirm" ? await withCredentialSharingConfirmation(run) : await run(false);
    const parsed = parseWithFallback<WorkflowExecution | null>(
      raw,
      workflowExecutionSchema, null, { endpoint: base + path },
    );
    if (!parsed) throw new Error("Invalid workflow execution response");
    return parsed;
  },
  async config(workspaceSlug?: string) {
    const parsed = parseWithFallback<z.infer<typeof workflowConfigSchema> | null>(
      await request("/config", "GET", undefined, workspaceSlug ? { "X-Workspace-Slug": workspaceSlug } : undefined),
      workflowConfigSchema,
      null,
      { endpoint: base + "/config" },
    );
    if (!parsed) throw new Error("Invalid workflow config response");
    return parsed;
  },
  async setEnabled(enabled: boolean) {
    return request("/config", "PATCH", { enabled });
  },
  async templates(deleted = false) {
    return parseWithFallback<WorkflowDocument[]>(
      await request(`/templates${deleted ? "?deleted=true" : ""}`),
      z.array(documentSchema),
      [],
      { endpoint: base + "/templates" },
    );
  },
  createTemplate(name: string, graph: WorkflowGraph, panelDraftKey?: string) {
    return document("/templates", "POST", { name, graph: graphToWire(graph), panel_draft_key: panelDraftKey });
  },
  get(id: string, kind = "reference") {
    return document(
      `/${kind === "template" ? "templates" : "references"}/${segment(id)}`,
    );
  },
  save(d: Pick<WorkflowDocument, "id" | "kind" | "version">, name: string, graph: WorkflowGraph, projectId?: string | null) {
    return document(
      `/${d.kind === "template" ? "templates" : "references"}/${segment(d.id)}`,
      "PATCH",
      { version: d.version, name, graph: graphToWire(graph), ...(projectId === undefined ? {} : {project_id:projectId ?? ""}) },
    );
  },
  action(
    d: WorkflowDocument,
    action: "publish" | "unpublish" | "restore" | "apply",
  ) {
    return document(
      `/${d.kind === "template" ? "templates" : "references"}/${segment(d.id)}/${action}`,
      "POST",
      { version: d.version },
    );
  },
  async remove(d: WorkflowDocument) {
    return request(
      `/templates/${segment(d.id)}?version=${d.version}`,
      "DELETE",
    );
  },
  async references(owner: WorkflowOwner, inherit = false) {
    const qs = new URLSearchParams();
    if (owner.chatSessionId) qs.set("chat_session_id", owner.chatSessionId);
    if (owner.issueId) {
      qs.set("issue_id", owner.issueId);
      if (inherit) qs.set("inherit", "true");
    }
    const parsed = parseWithFallback<WorkflowDocument[] | null>(
      await request(`/references?${qs}`),
      z.array(documentSchema),
      null,
      { endpoint: base + "/references" },
    );
    if (!parsed) throw new Error("Invalid workflow references response");
    return parsed;
  },
  createReference(
    name: string,
    graph: WorkflowGraph,
    owner: WorkflowOwner,
    templateId?: string,
    projectId?: string | null,
    templateRevision?: number,
  ) {
    return document("/references", "POST", {
      name,
      graph: graphToWire(graph),
      template_id: templateId,
      template_revision: templateRevision,
      project_id: projectId ?? "",
      chat_session_id: owner.chatSessionId,
      issue_id: owner.issueId,
    });
  },
  async detach(d: WorkflowDocument, owner: WorkflowOwner) {
    return request(`/references/${segment(d.id)}/detach`, "POST", {
      version: d.version,
      chat_session_id: owner.chatSessionId,
      issue_id: owner.issueId,
    });
  },
  async revisions(d: WorkflowDocument) {
    return parseWithFallback<WorkflowRevision[]>(
      await request(
        `/${d.kind === "template" ? "templates" : "references"}/${segment(d.id)}/revisions`,
      ),
      z.array(revisionSchema),
      [],
      { endpoint: base + "/revisions" },
    );
  },
};

import type { RequirementStartInput } from "./requirement-start";
import { z } from "zod";

const acceptanceEvidenceSchema = z.object({
  note: z.string().optional(),
  attachments: z.array(z.object({ id: z.string(), label: z.string().optional() })).optional(),
  merge_requests: z.array(z.object({ url: z.string(), head_sha: z.string().optional() })).optional(),
});
export type WorkflowAcceptanceEvidence = z.infer<typeof acceptanceEvidenceSchema>;

const assigneeSchema = z.object({
  type: z.string(),
  id: z.string(),
  name: z.string().optional(),
});
export const graphSchema = z.object({
  nodes: z.array(
    z
      .object({
        id: z.string(),
        title: z.string().default(""),
        description: z.string().default(""),
        assignee: assigneeSchema.nullable().default(null),
        position: z
          .object({ x: z.number(), y: z.number() })
          .default({ x: 0, y: 0 }),
        issue_id: z.string().optional(),
        deliverable: z.string().optional(),
        acceptance: z.string().optional(),
        requires_confirmation: z.boolean().optional(),
      })
      .transform(({ issue_id, requires_confirmation, ...node }) => ({
        ...node,
        ...(issue_id === undefined ? {} : { issueId: issue_id }),
        ...(requires_confirmation === undefined
          ? {}
          : { requiresConfirmation: requires_confirmation }),
      })),
  ),
  description: z.string().optional(),
  edges: z
    .array(
      z.object({
        id: z.string(),
        source: z.string(),
        target: z.string(),
        kind: z.string().default("dependency"),
        label: z.string().optional(),
      }),
    )
    .default([]),
});
export type WorkflowGraph = z.infer<typeof graphSchema>;
export type WorkflowNode = WorkflowGraph["nodes"][number];
export const documentSchema = z
  .object({
    id: z.string(),
    workspace_id: z.string(),
    kind: z.string(),
    name: z.string(),
    version: z.number(),
    graph: graphSchema,
    active_revision: z.number().nullable().default(null),
    active_graph: graphSchema.nullable().optional(),
    active_name: z.string().nullable().optional(),
    source_template_id: z.string().nullish(),
    source_template_revision: z.number().int().positive().nullish(),
    active_plan_hash: z.string().min(1).optional().catch(undefined),
    published: z.boolean().default(false),
    deleted_at: z.string().nullable().default(null),
    panel_chat: z.boolean().optional().catch(undefined),
    chat_session_id: z.string().nullable().default(null),
    issue_id: z.string().nullable().default(null),
    project_id: z.string().nullable().default(null),
    project_locked: z.boolean().default(false),
    project_required: z.boolean().default(false),
    proposal_ready: z.boolean().default(false),
    created_at: z.string(),
    updated_at: z.string(),
  })
  .transform((d) => ({
    id: d.id,
    workspaceId: d.workspace_id,
    kind: d.kind,
    name: d.name,
    version: d.version,
    graph: d.graph,
    activeRevision: d.active_revision,
    activeGraph: d.active_graph,
    activeName: d.active_name,
    ...(d.source_template_id ? { sourceTemplateId: d.source_template_id } : {}),
    ...(d.source_template_revision ? { sourceTemplateRevision: d.source_template_revision } : {}),
    ...(d.active_plan_hash ? { activePlanHash: d.active_plan_hash } : {}),
    published: d.published,
    deletedAt: d.deleted_at,
    ...(d.panel_chat ? { panelChat: true } : {}),
    chatSessionId: d.chat_session_id,
    issueId: d.issue_id,
    projectId: d.project_id,
    projectLocked: d.project_locked,
    projectRequired: d.project_required,
    proposalReady: d.proposal_ready,
    createdAt: d.created_at,
    updatedAt: d.updated_at,
  }));
export type WorkflowDocument = z.infer<typeof documentSchema>;
export const revisionSchema = z
  .object({
    document_id: z.string(),
    revision: z.number(),
    graph: graphSchema,
    name: z.string(),
    text: z.string().default(""),
    created_at: z.string(),
    created_by: z.string().default(""),
  })
  .transform((d) => ({
    documentId: d.document_id,
    revision: d.revision,
    graph: d.graph,
    name: d.name,
    text: d.text,
    createdAt: d.created_at,
    createdBy: d.created_by,
  }));
export type WorkflowRevision = z.infer<typeof revisionSchema>;
export type WorkflowAttachment = {
  workflow_reference_id: string;
  workflow_revision: number;
  workflow_confirm_plan_hash?: string;
  workflow_requirement_start?: RequirementStartInput;
};
export type WorkflowOwner = { chatSessionId?: string; issueId?: string };

export const workflowIssueFactSchema = z.object({
  id: z.string(),
  number: z.number().default(0),
  identifier: z.string().default(""),
  title: z.string().default(""),
  status: z.string(),
  status_category: z.string().nullable().optional(),
  in_review_at: z.string().datetime({offset:true}).nullish().catch(undefined),
  assignee_type: z.string().nullable().default(null),
  assignee_id: z.string().nullable().default(null),
  unsettled_runs: z.number().int().nonnegative().optional().catch(undefined),
  supplemental_runs: z.number().int().nonnegative().optional().catch(undefined),
  revision: z.number().int().nonnegative().optional(),
}).transform(({ in_review_at, status_category, assignee_type, assignee_id, unsettled_runs, supplemental_runs, ...fact }) => ({
  ...fact,
  ...(in_review_at ? { inReviewAt: in_review_at } : {}),
  statusCategory: status_category,
  assigneeType: assignee_type,
  assigneeId: assignee_id,
  ...(unsettled_runs === undefined ? {} : { unsettledRuns: unsettled_runs }),
  ...(supplemental_runs === undefined ? {} : { supplementalRuns: supplemental_runs }),
}));
export type WorkflowIssueFact = z.infer<typeof workflowIssueFactSchema>;

export const workflowWaitingRunSchema = z.object({
  task_id:z.string().min(1),
  node_id:z.string().default(""),
  issue_id:z.string().nullish(),
  issue_identifier:z.string().default(""),
  agent_name:z.string().default(""),
  runtime_id:z.string().nullish(),
  runtime_label:z.string().default(""),
  waiting_since:z.string().nullish(),
  dispatched_at:z.string().nullish(),
  can_confirm_stopped:z.boolean().default(false),
}).transform(({task_id,node_id,issue_id,issue_identifier,agent_name,runtime_id,runtime_label,waiting_since,dispatched_at,can_confirm_stopped})=>({
  taskId:task_id,nodeId:node_id,issueId:issue_id ?? null,issueIdentifier:issue_identifier,
  agentName:agent_name,runtimeId:runtime_id ?? null,runtimeLabel:runtime_label,waitingSince:waiting_since ?? null,dispatchedAt:dispatched_at ?? null,canConfirmStopped:can_confirm_stopped,
}));
export type WorkflowWaitingRun = z.infer<typeof workflowWaitingRunSchema>;

const workflowParticipationSchema = z.object({
  node_id: z.string(),
  member_accepts: z.number().int().nonnegative(),
  member_reworks: z.number().int().nonnegative(),
  agent_accepts: z.number().int().nonnegative(),
  agent_reworks: z.number().int().nonnegative(),
}).transform(row => ({
  nodeId: row.node_id, memberAccepts: row.member_accepts, memberReworks: row.member_reworks,
  agentAccepts: row.agent_accepts, agentReworks: row.agent_reworks,
}));

const reworkDeliverySchema = z.object({
  reason: z.string().min(1),
  status: z.enum(["pending", "delivered", "failed", "not_delivered"]),
});

export const workflowExecutionSchema = z.object({
  participation: z.array(workflowParticipationSchema).nullish().catch(undefined),
  state: z.string(),
  blocker: z.string().default(""),
  allowed_actions: z.array(z.string()).nullish().transform((actions) => actions ?? undefined),
  version: z.number().int().nonnegative(),
  plan_hash: z.string(),
  confirmed_plan_hash: z.string().default(""),
  plan_changed: z.boolean().default(false),
  plan_update_pending: z.boolean().default(false),
  rework_scope_reduced: z.boolean().optional().catch(undefined),
  pending_revision: z.number().int().positive().nullish().transform((revision) => revision ?? undefined),
  credential_sharing_confirmed: z.boolean().default(false),
  authorization_required: z.boolean().default(false),
  waiting_runs:z.array(workflowWaitingRunSchema).nullish().transform((runs)=>runs ?? []),
  confirmed_by: z.string().nullable().default(null),
  nodes: z.array(z.object({
    node_id: z.string(),
    round: z.number().int().positive(),
    dispatch_epoch: z.number().int().positive().optional(),
    issue_id: z.string().nullable().default(null),
    run_id: z.string().nullable().default(null),
    run_status: z.string().nullish(),
    dependency_accepted: z.boolean().optional(),
    status_disposition: z.string().nullish(),
    acceptance_evidence: acceptanceEvidenceSchema.nullish().catch(undefined),
    state: z.string(),
    reason: z.string().default(""),
    allowed_actions: z.array(z.string()).nullish().transform((actions) => actions ?? undefined),
    rework_requests:z.array(z.string()).nullish().transform((requests)=>requests ?? []),
    rework_deliveries: z.array(reworkDeliverySchema.nullable().catch(null)).nullish().catch(undefined),
    pending_rework_requests: z.array(z.string()).nullish().catch(undefined),
    rework_restarts_round: z.boolean().optional().catch(undefined),
    retained_from_round: z.number().int().positive().optional().catch(undefined),
    rework_pending_delivery: z.boolean().optional().catch(undefined),
    input_rounds: z.record(z.string(), z.number().int().positive()).nullable().default({}),
  }).transform(({ node_id, issue_id, run_id, run_status, dependency_accepted, status_disposition, acceptance_evidence, input_rounds, allowed_actions, dispatch_epoch, rework_requests, rework_deliveries, pending_rework_requests, rework_pending_delivery, rework_restarts_round, retained_from_round, ...node }) => ({
    ...(retained_from_round ? {retainedFromRound: retained_from_round} : {}),
    ...(rework_deliveries?.length ? { reworkDeliveries: rework_deliveries.filter(row => row !== null) } : {}),
    ...(rework_restarts_round !== undefined ? { reworkRestartsRound: rework_restarts_round } : {}),
    ...(pending_rework_requests?.length ? { pendingReworkRequests: pending_rework_requests } : {}),
    ...(rework_pending_delivery !== undefined ? { reworkPendingDelivery: rework_pending_delivery } : {}),
    ...(acceptance_evidence ? { acceptanceEvidence: acceptance_evidence } : {}),
    ...(run_status ? { runStatus: run_status } : {}),
    ...(dependency_accepted !== undefined ? { dependencyAccepted: dependency_accepted } : {}),
    ...(status_disposition ? { statusDisposition: status_disposition } : {}),
    ...node, reworkRequests:rework_requests, dispatchEpoch:dispatch_epoch, allowedActions:allowed_actions, nodeId: node_id, issueId: issue_id, runId: run_id, inputRounds: input_rounds ?? {},
  }))),
  issue_facts: z.array(workflowIssueFactSchema).default([]),
}).transform(({ plan_hash, confirmed_plan_hash, plan_changed, plan_update_pending, rework_scope_reduced, pending_revision, credential_sharing_confirmed, authorization_required, waiting_runs, confirmed_by, issue_facts, allowed_actions, ...execution }) => ({
  ...(rework_scope_reduced ? {reworkScopeReduced: true} : {}),
  ...execution, waitingRuns:waiting_runs, credentialSharingConfirmed:credential_sharing_confirmed, authorizationRequired:authorization_required, allowedActions:allowed_actions, planHash: plan_hash, confirmedPlanHash: confirmed_plan_hash, planChanged: plan_changed, planUpdatePending: plan_update_pending, pendingRevision: pending_revision, confirmedBy: confirmed_by, issueFacts: issue_facts,
}));
export type WorkflowExecution = z.infer<typeof workflowExecutionSchema>;
export type WorkflowExecutionAction = "confirm" | "pause" | "resume" | "reconcile" | "rework" | "accept" | "takeover" | "retry";
export type WorkflowExecutionInput = {
  amendment?: boolean;
  nodeOnly?: boolean;
  observedDownstreamIds?: string[];
  acceptanceEvidence?: WorkflowAcceptanceEvidence;
  planHash?: string;
  version?: number;
  nodeId?: string;
  reason?: string;
  round?: number;
  issueRevision?: number;
  dispatchEpoch?: number;
  authorizeExecution?: boolean;
  confirmedStops?: Array<{taskId:string;dispatchedAt:string}>;
};

export function graphToWire(graph: WorkflowGraph) {
  return {
    ...graph,
    nodes: graph.nodes.map(({ issueId, requiresConfirmation, ...node }) => ({
      ...node,
      issue_id: issueId,
      requires_confirmation: requiresConfirmation,
    })),
  };
}

package workflows

import (
	"context"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Orchestrator persists coordination intent; execution remains with Issue services.
type Orchestrator struct {
	Q        *db.Queries
	TX       Beginner
	Executor OrchestrationExecutor
}
type OrchestrationExecutor interface {
	// Implementations must resolve Key against durable Issue/run receipts before
	// retrying. A timeout does not prove that the external operation did not commit.
	ExecuteWorkflowOperation(context.Context, WorkflowOperation) (WorkflowOperationResult, error)
}
type WorkflowOperation struct {
	AcceptanceEvidence         *AcceptanceEvidence `json:"acceptance_evidence,omitempty"`
	ActorType                  string              `json:"actor_type,omitempty"`
	ActorID                    pgtype.UUID         `json:"actor_id,omitempty"`
	SourceTaskID               pgtype.UUID         `json:"source_task_id,omitempty"`
	DispatchEpoch              int64               `json:"dispatch_epoch"`
	Generation                 int64               `json:"generation"`
	Key                        string              `json:"key"`
	WorkspaceID                pgtype.UUID         `json:"workspace_id"`
	DocumentID                 pgtype.UUID         `json:"document_id"`
	NodeID                     string              `json:"node_id"`
	Round                      int32               `json:"round"`
	Kind                       string              `json:"kind"`
	OriginatorID               pgtype.UUID         `json:"originator_id"`
	ParentIssueID              pgtype.UUID         `json:"parent_issue_id"`
	ProjectID                  pgtype.UUID         `json:"project_id"`
	IssueID                    pgtype.UUID         `json:"issue_id"`
	RunID                      pgtype.UUID         `json:"run_id"`
	IssueRevision              int64               `json:"issue_revision"`
	StartIssue                 *startIssueSnapshot `json:"start_issue,omitempty"`
	InputRounds                map[string]int32    `json:"input_rounds"`
	CompactIssueBrief          bool                `json:"compact_issue_brief,omitempty"`
	InputIssueIDs              []string            `json:"input_issue_ids,omitempty"`
	Node                       Node                `json:"node"`
	WorkflowDescription        string              `json:"workflow_description"`
	RequestContext             string              `json:"request_context"`
	ReworkRequests             []string            `json:"-"` // Resolved from the current execution at dispatch.
	PlanHash                   string              `json:"plan_hash"`
	CredentialSharingConfirmed bool                `json:"credential_sharing_confirmed"`
}
type WorkflowOperationResult struct {
	IssueID pgtype.UUID `json:"issue_id"`
	RunID   pgtype.UUID `json:"run_id"`
}
type ReworkDelivery struct {
	Reason string `json:"reason"`
	Status string `json:"status"`
}
type ExecutionNode struct {
	RetainedFromRound     int32               `json:"retained_from_round,omitempty"`
	ReworkDeliveries      []ReworkDelivery    `json:"rework_deliveries,omitempty"`
	AcceptHint            string              `json:"accept_hint,omitempty"`
	ReworkRestartsRound   *bool               `json:"rework_restarts_round,omitempty"`
	PendingReworkRequests []string            `json:"pending_rework_requests,omitempty"`
	ReworkPendingDelivery bool                `json:"rework_pending_delivery,omitempty"`
	DependencyAccepted    bool                `json:"dependency_accepted"`
	AcceptanceEvidence    *AcceptanceEvidence `json:"acceptance_evidence,omitempty"`
	AcceptanceReceipt     string              `json:"acceptance_receipt,omitempty"`
	RunStatus             string              `json:"run_status,omitempty"`
	StatusDisposition     string              `json:"status_disposition,omitempty"`
	ReworkRequests        []string            `json:"rework_requests,omitempty"`
	DispatchEpoch         int64               `json:"dispatch_epoch"`
	AllowedActions        []string            `json:"allowed_actions"`
	NodeID                string              `json:"node_id"`
	Round                 int32               `json:"round"`
	IssueID               string              `json:"issue_id"`
	RunID                 string              `json:"run_id"`
	State                 string              `json:"state"`
	Reason                string              `json:"reason"`
	InputRounds           map[string]int32    `json:"input_rounds"`
}
type ExecutionStatus struct {
	ReworkScopeReduced         bool                                 `json:"rework_scope_reduced,omitempty"`
	Participation              []db.SeeyonWorkflowParticipationRow  `json:"participation"`
	WaitingRuns                []WorkflowWaitingRun                 `json:"waiting_runs,omitempty"`
	CredentialSharingConfirmed bool                                 `json:"credential_sharing_confirmed"`
	AuthorizationRequired      bool                                 `json:"authorization_required"`
	PlanUpdatePending          bool                                 `json:"plan_update_pending,omitempty"`
	PendingRevision            int32                                `json:"pending_revision,omitempty"`
	ConversationConfirmation   *ConversationEvidence                `json:"conversation_confirmation,omitempty"`
	AllowedActions             []string                             `json:"allowed_actions"`
	Generation                 int64                                `json:"generation"`
	State                      string                               `json:"state"`
	Version                    int64                                `json:"version"`
	PlanHash                   string                               `json:"plan_hash"`
	ConfirmedPlanHash          string                               `json:"confirmed_plan_hash"`
	PlanChanged                bool                                 `json:"plan_changed"`
	Blocker                    string                               `json:"blocker"`
	ConfirmedBy                string                               `json:"confirmed_by"`
	Nodes                      []ExecutionNode                      `json:"nodes"`
	IssueFacts                 []db.SeeyonWorkflowExecutionFactsRow `json:"issue_facts"`
}

const (
	OperationCreate       = "create"
	OperationCreateParent = "create_parent"
	OperationStart        = "start"
	OperationAccept       = "accept"
	OperationReviewNotify = "review_notify"
	OperationReopenParent = "reopen_parent"
	OperationRework       = "rework"
	OperationTakeover     = "takeover"
	OperationRetry        = "retry"
	OperationPending      = "pending"
	OperationWorking      = "working"
	OperationCompleted    = "completed"
	OperationFailed       = "failed"
	OperationSuperseded   = "superseded"
	OperationAbandoned    = "abandoned"
)

const (
	ReasonTakeoverPending   = "workflow_takeover_pending"
	ReasonAcceptancePending = "workflow_acceptance_pending"
	RunCompleted            = "completed"
	RunFailed               = "failed"
	RunCancelled            = "cancelled"
)

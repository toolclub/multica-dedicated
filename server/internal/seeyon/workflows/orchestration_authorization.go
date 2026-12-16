package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type executionAuthorizationRecoveryKey struct{}

func existingWorkflowAuthorizationRecovery(ctx context.Context) bool {
	allowed, _ := ctx.Value(executionAuthorizationRecoveryKey{}).(bool)
	return allowed
}

// AuthorizeExecution explicitly replaces future dispatch authority with the
// checked caller. Existing runs keep their original LDAP principal and epoch.
func (o *Orchestrator) AuthorizeExecution(ctx context.Context, ws, id, user pgtype.UUID, hash string, consent bool) (ExecutionStatus, error) {
	ctx = context.WithValue(ctx, executionAuthorizationRecoveryKey{}, true)
	tx, err := o.TX.Begin(ctx)
	if err != nil {
		return ExecutionStatus{}, err
	}
	defer tx.Rollback(ctx)
	q := o.Q.WithTx(tx)
	if err = ConfirmInTransaction(ctx, q, ws, id, user, hash, false); err != nil {
		return ExecutionStatus{}, err
	}
	ex, err := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
	if err != nil {
		return ExecutionStatus{}, err
	}
	if err = authorizeExecutionInTransaction(ctx, q, ex, user, consent); err != nil {
		return ExecutionStatus{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ExecutionStatus{}, err
	}
	WakeWorkflowDocument(str(ws), str(id))
	return o.Status(ctx, ws, id)
}

func authorizeExecutionInTransaction(ctx context.Context, q *db.Queries, ex db.SeeyonWorkflowExecution, user pgtype.UUID, consent bool) error {
	// Same-principal acknowledgements never discard a prior consent; a different
	// principal must supply their own, rather than inherit somebody else's values.
	if ex.ConfirmedBy == user && ex.CredentialSharingConfirmed {
		consent = true
	}
	next, err := q.SeeyonAuthorizeWorkflowExecution(ctx, db.SeeyonAuthorizeWorkflowExecutionParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, UserID: user, Consent: consent})
	if err != nil {
		return err
	}
	if err = q.SeeyonReauthorizeWorkflowOperations(ctx, db.SeeyonReauthorizeWorkflowOperationsParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, UserID: user, PreviousUserID: ex.ConfirmedBy, Consent: consent}); err != nil {
		return err
	}
	row, update, pending, err := pendingPlanUpdate(ctx, q, ex.WorkspaceID, ex.DocumentID)
	if err != nil {
		return err
	}
	if pending {
		update.AuthorizationUser = user
		update.AuthorizationPlanHash = update.TargetHash
		update.CredentialSharingConfirmed = consent
		raw, err := json.Marshal(update)
		if err != nil {
			return err
		}
		if err = q.SeeyonSetWorkflowPlanUpdatePayload(ctx, db.SeeyonSetWorkflowPlanUpdatePayloadParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, OperationKey: row.OperationKey, Payload: raw, Error: row.Error}); err != nil {
			return err
		}
	}
	payload, _ := json.Marshal(operationAudit(ctx, user, map[string]any{"previous_originator_id": str(ex.ConfirmedBy), "credential_sharing_confirmed": consent, "plan_hash": ex.PlanHash}))
	key := fmt.Sprintf("authorize:%d", next.Version)
	if _, err = q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, OperationKey: key, Kind: "authorize", Payload: payload}); err != nil {
		return err
	}
	return q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, OperationKey: key, Result: []byte("{}")})
}

func planOwnedOperation(kind string) bool {
	switch kind {
	case OperationCreate, OperationCreateParent, OperationStart, OperationReviewNotify, OperationReopenParent:
		return true
	}
	return false
}

// These are observation fields, not additional admission checks. The native
// confirmation handler remains authoritative for invocation and variable use.
type agentSecretsKey struct{}

// WithAgentSecrets supplies the same column reader used by the native
// dispatch gate for the status shown to members and coordinators.
func WithAgentSecrets(ctx context.Context, c *agentsecret.Codec) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, agentSecretsKey{}, c)
}

func populateExecutionAuthorization(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, s *ExecutionStatus) error {
	ex, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: d.WorkspaceID, DocumentID: d.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	s.CredentialSharingConfirmed = ex.CredentialSharingConfirmed
	_, err = q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: d.WorkspaceID, UserID: ex.ConfirmedBy})
	if errors.Is(err, pgx.ErrNoRows) {
		s.AuthorizationRequired = true
	} else if err != nil {
		return err
	}
	switch s.Blocker {
	case "workflow_originator_required", "workflow_originator_unavailable", "credential_sharing_confirmation_required":
		s.AuthorizationRequired = true
	}
	if !s.AuthorizationRequired && !ex.CredentialSharingConfirmed {
		workspace, err := q.GetWorkspace(ctx, d.WorkspaceID)
		if err != nil {
			return err
		}
		if sharing.ConfirmationRequired(sharing.ParseConfirmationPolicy(workspace.Settings)) {
			_, g, err := appliedPlan(ctx, q, d.WorkspaceID, d.ID)
			if err != nil {
				return err
			}
			ids := map[pgtype.UUID]bool{}
			for _, node := range g.Nodes {
				if node.Assignee == nil || node.Assignee.Type == "member" {
					continue
				}
				id := uid(node.Assignee.ID)
				if node.Assignee.Type == "squad" {
					squad, err := q.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{WorkspaceID: d.WorkspaceID, ID: id})
					if err != nil {
						continue
					}
					id = squad.LeaderID
				}
				ids[id] = true
			}
			if coordinator, err := ResolveCoordinator(ctx, q, d); err == nil && coordinator.Type == "agent" {
				ids[coordinator.ID] = true
			}
			codec, _ := ctx.Value(agentSecretsKey{}).(*agentsecret.Codec)
			adapter := &sharing.Adapter{Queries: q, AgentSecrets: codec}
			for id := range ids {
				agent, err := q.GetAgent(ctx, id)
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				if err != nil {
					return err
				}
				confirmation, err := adapter.CredentialConfirmation(ctx, agent, str(d.WorkspaceID), ex.ConfirmedBy)
				if err != nil {
					return err
				}
				if confirmation.Required {
					s.AuthorizationRequired = true
					break
				}
			}
		}
	}
	if s.AuthorizationRequired {
		s.AllowedActions = append(s.AllowedActions, "authorize")
	}
	return nil
}

// An explicit handoff may land after an operation was claimed. Only an old
// authorization failure is replayed under that new permission, preserving the
// claim counter and the approver's immutable round/revision evidence.
func workflowAuthorizationChanged(ex db.SeeyonWorkflowExecution, stored db.SeeyonWorkflowOperation, intent WorkflowOperation, executeErr error) bool {
	var failure *Failure
	if !errors.As(executeErr, &failure) {
		return false
	}
	switch failure.ErrorCode {
	case "workflow_originator_required", "workflow_originator_unavailable", "credential_sharing_confirmation_required":
	default:
		return false
	}
	if ex.PlanHash != intent.PlanHash {
		return false
	}
	if planOwnedOperation(intent.Kind) {
		return ex.ConfirmedBy != intent.OriginatorID || ex.CredentialSharingConfirmed && !intent.CredentialSharingConfirmed
	}
	if intent.Kind == OperationAccept {
		var next WorkflowOperation
		if json.Unmarshal(stored.Payload, &next) != nil {
			return false
		}
		return next.OriginatorID.Valid && next.OriginatorID != intent.OriginatorID && next.OriginatorID == ex.ConfirmedBy
	}
	return false
}

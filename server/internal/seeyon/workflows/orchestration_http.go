package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// RegisterOrchestration keeps coordination endpoints behind the same workspace
// middleware as reference documents. Installed clients keep their existing API.
func RegisterOrchestration(r chi.Router, q *db.Queries, tx Beginner, executor OrchestrationExecutor) {
	a := &API{Q: q, TX: tx}
	o := &Orchestrator{Q: q, TX: tx, Executor: executor}
	handler := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		ws, user := scope(r)
		id := uid(chi.URLParam(r, "workflowID"))
		if !id.Valid {
			WriteError(w, Fail(400, "invalid_workflow_id"))
			return
		}
		d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: id, WorkspaceID: ws})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				err = Fail(404, "workflow_not_found")
			}
			WriteError(w, err)
			return
		}
		if d.Kind != "reference" || d.DeletedAt.Valid || !a.allowed(ctx, q, readRequest(r), d) {
			WriteError(w, Fail(404, "workflow_not_found"))
			return
		}
		featureEnabled, configErr := q.SeeyonWorkflowEnabled(ctx, ws)
		if configErr != nil {
			WriteError(w, configErr)
			return
		}
		canControl, authorityErr := humanExecutionAuthority(ctx, q, d, user)
		if authorityErr != nil {
			WriteError(w, authorityErr)
			return
		}
		if r.Method == http.MethodGet {
			if key := r.URL.Query().Get("receipt"); key != "" {
				evidence, err := frozenDispatchReceipt(ctx, q, ws, id, uid(r.Header.Get("X-Task-ID")), key)
				if err != nil {
					WriteError(w, err)
					return
				}
				write(w, http.StatusOK, evidence)
				return
			}
			status, err := o.Status(ctx, ws, id)
			if err != nil {
				WriteError(w, err)
				return
			}
			if r.URL.Query().Get("verification") == "1" && r.Header.Get("X-Actor-Source") == "task_token" {
				writeTaskReadback(w, r, q, d, status)
				return
			}
			if featureEnabled && r.Header.Get("X-Actor-Source") == "task_token" && taskMayCoordinateExecution(ctx, q, uid(r.Header.Get("X-Task-ID")), d) {
				if err = describeReviewFollowup(ctx, q, ws, id, uid(r.Header.Get("X-Task-ID")), &status); err != nil {
					WriteError(w, err)
					return
				}
				status.ConversationConfirmation, err = TaskConversationEvidence(ctx, q, ws, id, uid(r.Header.Get("X-Task-ID")))
				if err != nil {
					WriteError(w, err)
					return
				}
			}
			filterExecutionActions(ctx, q, r, d, &status, canControl, featureEnabled)
			write(w, http.StatusOK, status)
			return
		}

		action := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if !machine(r) && !canControl {
			WriteError(w, Fail(403, "workflow_control_forbidden"))
			return
		}
		if machine(r) {
			if r.Header.Get("X-Actor-Source") != "task_token" || !taskMayCoordinateExecution(ctx, q, uid(r.Header.Get("X-Task-ID")), d) {
				WriteError(w, Fail(403, "workflow_task_context_required"))
				return
			}
			task, err := q.GetAgentTask(ctx, uid(r.Header.Get("X-Task-ID")))
			if err != nil {
				WriteError(w, err)
				return
			}
			user = task.OriginatorUserID
			if !user.Valid {
				user = task.InitiatorUserID
			}
			if !user.Valid {
				WriteError(w, Fail(403, "workflow_originator_required"))
				return
			}
			member, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: ws, UserID: user})
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					err = Fail(403, "workflow_originator_required")
				}
				WriteError(w, err)
				return
			}
			ctx = middleware.SetMemberContext(ctx, str(ws), member)
			ctx = WithOperationActor(ctx, "agent", task.AgentID, task.ID)
			r = r.Clone(ctx)
			r.Header.Set("X-User-ID", str(user))
		}
		var body struct {
			AcceptanceEvidence    *AcceptanceEvidence     `json:"acceptance_evidence"`
			Version               int64                   `json:"version"`
			AuthorizeExecution    bool                    `json:"authorize_execution"`
			PlanHash              string                  `json:"plan_hash"`
			MessageID             string                  `json:"message_id"`
			NodeID                string                  `json:"node_id"`
			Reason                string                  `json:"reason"`
			Amendment             bool                    `json:"amendment"`
			NodeOnly              bool                    `json:"node_only"`
			ObservedDownstreamIDs []string                `json:"observed_downstream_ids"`
			Round                 int32                   `json:"round"`
			DispatchEpoch         int64                   `json:"dispatch_epoch"`
			IssueRevision         int64                   `json:"issue_revision"`
			ConfirmedStops        []WorkflowConfirmedStop `json:"confirmed_stops"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
			WriteError(w, Fail(400, "invalid_body"))
			return
		}
		if (action == "confirm" || action == "confirm-message") && !featureEnabled {
			_, existingErr := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
			if !body.AuthorizeExecution || existingErr != nil {
				WriteError(w, Fail(403, "workflow_disabled"))
				return
			}
		}
		ctx = context.WithValue(ctx, nodeCommandObservationKey{}, nodeCommandObservation{round: body.Round, epoch: body.DispatchEpoch, issueRevision: body.IssueRevision, amendment: body.Amendment, nodeOnly: body.NodeOnly, observedDownstream: body.ObservedDownstreamIDs})
		var status ExecutionStatus
		switch action {
		case "confirm-message":
			if r.Header.Get("X-Actor-Source") != "task_token" {
				WriteError(w, Fail(403, "workflow_task_context_required"))
				return
			}
			var checker ConversationConfirmationChecker
			if bridge, ok := executor.(interface {
				CheckWorkflowConversationConfirmation(context.Context, pgtype.UUID, db.SeeyonWorkflowDocument, bool) error
			}); ok {
				checker = bridge.CheckWorkflowConversationConfirmation
			}
			status, err = o.ConfirmMessage(ctx, ws, id, uid(r.Header.Get("X-Task-ID")), body.MessageID, body.PlanHash, checker)
		case "confirm":
			if checker, ok := executor.(interface {
				CheckWorkflowConfirmation(http.ResponseWriter, *http.Request, db.SeeyonWorkflowDocument) bool
			}); ok {
				if !checker.CheckWorkflowConfirmation(w, r, d) {
					return
				}
			}
			if body.AuthorizeExecution {
				status, err = o.AuthorizeExecution(ctx, ws, id, user, body.PlanHash, strings.TrimSpace(r.Header.Get(sharing.ConfirmationHeader)) == "1")
			} else {
				status, err = o.Confirm(ctx, ws, id, user, body.PlanHash, strings.TrimSpace(r.Header.Get(sharing.ConfirmationHeader)) == "1")
			}
		case "pause":
			status, err = o.Pause(ctx, ws, id, user, body.Version, true)
		case "resume":
			status, err = o.Pause(ctx, ws, id, user, body.Version, false)
		case "rework":
			status, err = o.Rework(ctx, ws, id, user, body.Version, body.NodeID, body.Reason)
			var failure *Failure
			if errors.As(err, &failure) && failure.ErrorCode == "workflow_execution_unsettled" {
				status, err = o.QueueWorkflowRework(ctx, ws, id, user, body.Version, body.NodeID, body.Reason)
			}
		case "accept":
			status, err = o.accept(ctx, ws, id, user, body.Version, body.NodeID, body.Round, body.IssueRevision, body.AcceptanceEvidence)
		case "takeover":
			status, err = o.Takeover(ctx, ws, id, user, body.Version, body.NodeID)
		case "retry":
			status, err = o.Retry(ctx, ws, id, user, body.Version, body.NodeID)
		case "reconcile":
			if len(body.ConfirmedStops) > 0 {
				err = o.ConfirmStoppedRuns(ctx, ws, id, user, body.ConfirmedStops)
				if err == nil {
					status, err = o.Status(ctx, ws, id)
				}
			} else {
				var pending int64
				pending, err = q.SeeyonRetryWorkflowStopRequests(ctx, db.SeeyonRetryWorkflowStopRequestsParams{WorkspaceID: ws, DocumentID: id})
				if err == nil {
					if pending == 0 && body.Version > 0 {
						status, err = o.RetryAbandoned(ctx, ws, id, user, body.Version)
					} else {
						status, err = o.Status(ctx, ws, id)
					}
				}
			}
		default:
			err = Fail(400, "invalid_workflow_transition")
		}
		if err != nil {
			WriteError(w, err)
			return
		}
		WakeWorkflowDocument(str(ws), str(id))
		filterExecutionActions(ctx, q, r, d, &status, canControl, featureEnabled)
		write(w, http.StatusOK, status)
	}
	r.Get("/api/seeyon/workflows/references/{workflowID}/execution", handler)
	for _, action := range []string{"confirm", "confirm-message", "reconcile", "pause", "resume", "rework", "accept", "takeover", "retry"} {
		r.Post("/api/seeyon/workflows/references/{workflowID}/execution/"+action, handler)
	}
}

func humanExecutionAuthority(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, user pgtype.UUID) (bool, error) {
	if member, ok := middleware.MemberFromContext(ctx); ok && member.ID.Valid && member.WorkspaceID == d.WorkspaceID && member.UserID == user {
		return true, nil
	}
	_, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: d.WorkspaceID, UserID: user})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func filterExecutionActions(ctx context.Context, q *db.Queries, r *http.Request, d db.SeeyonWorkflowDocument, status *ExecutionStatus, human bool, featureEnabled bool) {
	if !featureEnabled {
		actions := []string{}
		for _, action := range status.AllowedActions {
			if action != "confirm" {
				actions = append(actions, action)
			}
		}
		status.AllowedActions = actions
	}
	allowed := human
	if machine(r) {
		allowed = r.Header.Get("X-Actor-Source") == "task_token" && taskMayCoordinateExecution(ctx, q, uid(r.Header.Get("X-Task-ID")), d)
	}
	if !allowed {
		status.AllowedActions = []string{}
		for i := range status.Nodes {
			status.Nodes[i].AllowedActions = []string{}
		}
		return
	}
}

func readRequest(r *http.Request) *http.Request {
	copy := r.Clone(r.Context())
	copy.Method = http.MethodGet
	return copy
}
func workspaceAdministrator(member db.Member) bool {
	return member.Role == "owner" || member.Role == "admin"
}

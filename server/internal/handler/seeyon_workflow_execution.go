package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// workflowResponse captures the existing handler's typed refusal without using
// an HTTP loopback, authentication token, or externally supplied actor headers.
type workflowResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

type workflowActorKey struct{}

// workflowOperationActor is internal attribution for an already-authorized,
// durable operation. It does not revive the originating task's credentials.
func workflowOperationActor(ctx context.Context) (string, string, bool) {
	op, ok := ctx.Value(workflowActorKey{}).(workflows.WorkflowOperation)
	if !ok || !op.ActorID.Valid || (op.ActorType != "agent" && op.ActorType != "member") {
		return "", "", false
	}
	return op.ActorType, uuidToString(op.ActorID), true
}

func (w *workflowResponse) Header() http.Header { return w.header }
func (w *workflowResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *workflowResponse) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.body.Write(p)
}

func (h *Handler) workflowRequest(ctx context.Context, op workflows.WorkflowOperation, method, id string, body any, handler http.HandlerFunc) (json.RawMessage, error) {
	// Recheck the persisted human on every attempt; a confirmation is never a
	// replacement for current directory eligibility or workspace membership.
	if h.LDAP != nil {
		if _, err := h.LDAP.Check(ctx, op.OriginatorID); err != nil {
			if errors.Is(err, ldapauth.ErrUnavailable) {
				return nil, workflows.Fail(http.StatusServiceUnavailable, "workflow_originator_unavailable")
			}
			return nil, workflows.Fail(403, "workflow_originator_unavailable")
		}
	}
	member, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: op.OriginatorID, WorkspaceID: op.WorkspaceID})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, workflows.Fail(http.StatusServiceUnavailable, "workflow_originator_unavailable")
		}
		return nil, workflows.Fail(403, "workflow_originator_unavailable")
	}
	ctx = middleware.SetMemberContext(ctx, uuidToString(op.WorkspaceID), member)
	ctx = workflows.WithManagedOperation(ctx, op)
	ctx = context.WithValue(ctx, workflowActorKey{}, op)
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, "/api/issues/"+id, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-User-ID", uuidToString(op.OriginatorID))
	req.Header.Set("X-Workspace-ID", uuidToString(op.WorkspaceID))
	req.Header.Set("Content-Type", "application/json")
	if op.CredentialSharingConfirmed {
		req.Header.Set(sharing.ConfirmationHeader, "1")
	}
	route := chi.NewRouteContext()
	route.URLParams.Add("id", id)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, route))
	out := &workflowResponse{header: make(http.Header)}
	handler(out, req)
	if out.status < 200 || out.status >= 300 {
		var failure struct {
			Code   string `json:"code"`
			Error  string `json:"error"`
			Reason string `json:"reason_code"`
		}
		_ = json.Unmarshal(out.body.Bytes(), &failure)
		code := failure.Code
		if code == "" {
			code = failure.Reason
		}
		if code == "" {
			code = failure.Error
		}
		if code == "" {
			code = "workflow_issue_operation_failed"
		}
		return nil, workflows.Fail(out.status, code)
	}
	return json.RawMessage(out.body.Bytes()), nil
}

// CancelWorkflowRun stops one persisted run through the ordinary cancellation
// service. The coordinator waits for stop settlement before another dispatch.
func (h *Handler) CancelWorkflowRun(ctx context.Context, op workflows.WorkflowOperation, taskID pgtype.UUID) error {
	task, err := h.Queries.GetAgentTask(ctx, taskID)
	if err != nil {
		return err
	}
	if task.WorkspaceID != op.WorkspaceID || !task.IssueID.Valid {
		return workflows.Fail(http.StatusNotFound, "workflow_run_not_found")
	}
	node, err := h.Queries.SeeyonWorkflowNodeForDescendantIssue(ctx, db.SeeyonWorkflowNodeForDescendantIssueParams{WorkspaceID: op.WorkspaceID, ID: task.IssueID})
	if err != nil {
		return err
	}
	if node.DocumentID != op.DocumentID || node.NodeID != op.NodeID || node.DispatchEpoch != op.DispatchEpoch || node.Round != op.Round {
		return workflows.Fail(http.StatusConflict, "workflow_stale_dispatch")
	}
	_, err = h.workflowRequest(ctx, op, http.MethodPost, uuidToString(task.IssueID), map[string]any{}, func(w http.ResponseWriter, r *http.Request) {
		if task.Status == "cancelled" && !task.LdapStopAckAt.Valid {
			h.TaskService.RebroadcastCancelledTask(r.Context(), task.ID)
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
		chi.RouteContext(r.Context()).URLParams.Add("taskId", uuidToString(taskID))
		h.CancelTask(w, r)
	})
	return err
}

// ExecuteWorkflowOperation bridges the feature module to ordinary Issue handlers.
func (h *Handler) ExecuteWorkflowOperation(ctx context.Context, op workflows.WorkflowOperation) (workflows.WorkflowOperationResult, error) {
	if op.Kind == "review_notify" {
		return h.NotifyWorkflowReview(ctx, op)
	}
	return workflows.ExecuteNativeIssueOperation(ctx, h.Queries, op, func(ctx context.Context, op workflows.WorkflowOperation, method, id string, body any, action string) (json.RawMessage, error) {
		var target http.HandlerFunc
		switch action {
		case "create":
			target = h.CreateIssue
		case "update":
			target = h.UpdateIssue
		case "rerun":
			target = h.RerunIssue
		default:
			return nil, workflows.Fail(400, "workflow_unknown_operation")
		}
		return h.workflowRequest(ctx, op, method, id, body, target)
	})
}

// CheckWorkflowConfirmation reuses the existing credential-consent refusal
// contract so the ordinary client confirmation dialog can retry safely.
func (h *Handler) CheckWorkflowConfirmation(w http.ResponseWriter, r *http.Request, d db.SeeyonWorkflowDocument) bool {
	if !d.OrchestrationRequired {
		workflows.WriteError(w, workflows.Fail(409, "workflow_legacy_reference_not_managed"))
		return false
	}
	if !d.ActiveRevision.Valid {
		workflows.WriteError(w, workflows.Fail(409, "workflow_draft_not_applied"))
		return false
	}
	revision, err := h.Queries.SeeyonGetWorkflowRevision(r.Context(), db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
	if err != nil {
		workflows.WriteError(w, err)
		return false
	}
	g, err := workflows.DecodeGraph(revision.Graph)
	if err != nil {
		workflows.WriteError(w, err)
		return false
	}
	// The coordinator is part of the confirmed operation even if every node
	// is human-assigned. Check its invocation and credential consent too.
	coordinator, err := workflows.ResolveCoordinator(r.Context(), h.Queries, d)
	if err != nil {
		workflows.WriteError(w, err)
		return false
	}
	if coordinator.Type == "agent" {
		g.Nodes = append(g.Nodes, workflows.Node{Assignee: &workflows.Assignee{Type: "agent", ID: uuidToString(coordinator.ID)}})
	}
	for _, n := range g.Nodes {
		if n.Assignee == nil || n.Assignee.Type == "member" {
			continue
		}
		id, err := util.ParseUUID(n.Assignee.ID)
		if err != nil {
			workflows.WriteError(w, workflows.Fail(422, "workflow_assignee_unavailable"))
			return false
		}
		if n.Assignee.Type == "squad" {
			squad, err := h.Queries.GetSquadInWorkspace(r.Context(), db.GetSquadInWorkspaceParams{ID: id, WorkspaceID: d.WorkspaceID})
			if err != nil {
				workflows.WriteError(w, workflows.Fail(403, "workflow_assignee_unavailable"))
				return false
			}
			id = squad.LeaderID
		}
		agent, err := h.Queries.GetAgent(r.Context(), id)
		if err != nil {
			workflows.WriteError(w, workflows.Fail(403, "workflow_assignee_unavailable"))
			return false
		}
		if !h.canInvokeAgent(r.Context(), agent, "member", requestUserID(r), requestUserID(r), uuidToString(d.WorkspaceID)) {
			h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
			return false
		}
		if !h.requireCredentialSharingConfirmation(w, r, agent, uuidToString(d.WorkspaceID)) {
			return false
		}
	}
	return true
}

func (h *Handler) prepareWorkflowConversationConfirmation(w http.ResponseWriter, r *http.Request, referenceID, confirmHash, actorType string, chat db.ChatSession) (*http.Request, bool) {
	if confirmHash != "" && (actorType != "member" || r.Header.Get("X-Actor-Source") != "" || referenceID == "") {
		workflows.WriteError(w, workflows.Fail(403, "human_required"))
		return r, false
	}
	if actorType != "member" || r.Header.Get("X-Actor-Source") != "" || referenceID == "" {
		return r, true
	}
	enabled, configErr := h.Queries.SeeyonWorkflowEnabled(r.Context(), chat.WorkspaceID)
	if configErr != nil {
		workflows.WriteError(w, configErr)
		return r, false
	}
	if !enabled {
		if confirmHash != "" {
			workflows.WriteError(w, workflows.Fail(403, "workflow_disabled"))
			return r, false
		}
		return r, true
	}
	id, err := util.ParseUUID(referenceID)
	if err != nil {
		return r, true
	}
	d, err := h.Queries.SeeyonGetWorkflow(r.Context(), db.SeeyonGetWorkflowParams{WorkspaceID: chat.WorkspaceID, ID: id})
	if err != nil || d.ChatSessionID != chat.ID || !d.ActiveRevision.Valid || uuidToString(d.OwnerID) != requestUserID(r) {
		return r, true
	}
	status, err := (&workflows.Orchestrator{Q: h.Queries, TX: h.TxStarter}).Status(workflows.WithAgentSecrets(r.Context(), h.AgentSecrets), chat.WorkspaceID, id)
	if err != nil {
		workflows.WriteError(w, err)
		return r, false
	}
	if confirmHash != "" && confirmHash != status.PlanHash {
		workflows.WriteError(w, workflows.Fail(409, "workflow_plan_changed"))
		return r, false
	}
	// A repeated acknowledgement of an unchanged confirmed plan is ordinary
	// conversation, not another activation or an instruction to resume it.
	if status.ConfirmedPlanHash != "" && status.ConfirmedPlanHash == status.PlanHash && !slices.Contains(status.AllowedActions, "confirm") {
		return r, true
	}
	ready, err := h.Queries.SeeyonWorkflowProposalReady(r.Context(), db.SeeyonWorkflowProposalReadyParams{ChatSessionID: chat.ID, DocumentID: id, PlanHash: pgtype.Text{String: status.PlanHash, Valid: true}})
	if err != nil {
		workflows.WriteError(w, err)
		return r, false
	}
	if !ready {
		if confirmHash != "" {
			workflows.WriteError(w, workflows.Fail(409, "workflow_proposal_not_ready"))
			return r, false
		}
		return r, true
	}
	proposal, err := h.Queries.GetLatestAssistantChatMessageForSession(r.Context(), chat.ID)
	if err != nil {
		workflows.WriteError(w, err)
		return r, false
	}
	if confirmHash != "" && confirmHash != status.PlanHash {
		workflows.WriteError(w, workflows.Fail(409, "workflow_plan_changed"))
		return r, false
	}
	if confirmHash != "" && !h.CheckWorkflowConfirmation(w, r, d) {
		return r, false
	}
	proof := workflows.ConversationConfirmation{DocumentID: id, ChatID: chat.ID, UserID: d.OwnerID, ProposalMessageID: proposal.ID, PlanHash: status.PlanHash, CredentialConsent: confirmHash != "" && strings.TrimSpace(r.Header.Get(sharing.ConfirmationHeader)) == "1", Explicit: confirmHash != ""}
	return r.WithContext(workflows.WithConversationConfirmation(r.Context(), proof)), true
}

func (h *Handler) RunWorkflowOrchestration(ctx context.Context) {
	(&workflows.Orchestrator{Q: h.Queries, TX: h.TxStarter, Executor: h}).Run(workflows.WithAgentSecrets(ctx, h.AgentSecrets), workflows.WorkflowSignals(h.Bus))
}

// CheckWorkflowConversationConfirmation rebuilds human authority exclusively from
// persisted evidence, not actor or consent headers supplied by the model.
func (h *Handler) CheckWorkflowConversationConfirmation(ctx context.Context, user pgtype.UUID, d db.SeeyonWorkflowDocument, consent bool) error {
	if h.LDAP != nil {
		if _, err := h.LDAP.Check(ctx, user); err != nil {
			if errors.Is(err, ldapauth.ErrUnavailable) {
				return workflows.Fail(503, "workflow_originator_unavailable")
			}
			return workflows.Fail(403, "workflow_originator_unavailable")
		}
	}
	member, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: d.WorkspaceID, UserID: user})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return workflows.Fail(403, "workflow_originator_required")
		}
		return err
	}
	ctx = middleware.SetMemberContext(ctx, uuidToString(d.WorkspaceID), member)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/workflow-confirmation", nil)
	req.Header.Set("X-User-ID", uuidToString(user))
	req.Header.Set("X-Workspace-ID", uuidToString(d.WorkspaceID))
	if consent {
		req.Header.Set(sharing.ConfirmationHeader, "1")
	}
	out := &workflowResponse{header: make(http.Header)}
	if h.CheckWorkflowConfirmation(out, req, d) {
		return nil
	}
	var failure struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(out.body.Bytes(), &failure)
	if failure.Code == "" {
		failure.Code = failure.Error
	}
	if failure.Code == "" {
		failure.Code = "workflow_confirmation_forbidden"
	}
	return workflows.Fail(out.status, failure.Code)
}

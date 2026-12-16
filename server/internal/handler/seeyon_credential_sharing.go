// seeyon: 发起人凭据确认在 handler 侧的粘合（spec CB-4/CB-5）。
//
// 判定、顺序与两种拒绝都在 service 的装配接缝（TaskService.RequireCredential
// SharingConfirmation / resolveInvocationCredentials）里，本文件只做两件事：
//   - 把请求头翻译成 context 状态（确认 / 默认未确认 / 自动化 exempt）；
//   - 在"先落库、后入队"的入口上做 preflight，让拒绝发生在写之前。
//
// 顺序是**准入先于确认**（spec AR-1）：被拒绝的调用得到既有准入 403
// （`invocation_not_allowed`，不含变量名），只有准入通过才可能得到 409 + 变量名。
//
// 新增入口不需要在本文件登记：只要走 TaskService 的入队路径，服务接缝默认执行
// 判定（缺省未确认）；自动化的边界显式标 exempt。
//
// by AI.Coding
package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// credentialSharingConfirmationCode is the machine-readable refusal clients
// branch on (and localize).
const credentialSharingConfirmationCode = "credential_sharing_confirmation_required"

// credentialSharingContextFor builds the request context the service gate reads.
// Members are gated (confirmed only when the request carries the header); agent
// and system actors are automation — A2A comment hops, agent-authored issues, a
// CLI run — and are exempt, because nobody can answer a confirmation prompt
// there. The workspace-level policy still governs those runs.
func (h *Handler) credentialSharingContextFor(r *http.Request, actorType string) context.Context {
	ctx := r.Context()
	if actorType != "member" {
		return service.WithoutCredentialSharingConfirmation(ctx)
	}
	if strings.TrimSpace(r.Header.Get(sharing.ConfirmationHeader)) == "1" {
		return service.WithCredentialSharingConfirmed(ctx)
	}
	return ctx
}

// credentialSharingContext resolves the actor from the request and delegates.
func (h *Handler) credentialSharingContext(r *http.Request) context.Context {
	actorType, _ := h.resolveActor(r, requestUserID(r), h.resolveWorkspaceID(r))
	return h.credentialSharingContextFor(r, actorType)
}

// writeCredentialSharingRefusal maps the typed service refusals to their wire
// contracts. It reports whether it handled the error. Any OTHER error is left to
// the caller — including a failed decision read, which fails closed there.
//
// Admission denial comes first (spec AR-1) and reuses the SAME generic refusal
// every entry point already writes: 403 + `reason_code=invocation_not_allowed`,
// with no variable names. Only an admitted caller can receive the 409 contract
// carrying the names it is about to send.
func (h *Handler) writeCredentialSharingRefusal(w http.ResponseWriter, err error) bool {
	var notAllowed *service.CredentialSharingInvocationNotAllowedError
	if errors.As(err, &notAllowed) {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
		return true
	}
	var required *service.CredentialSharingConfirmationRequiredError
	if !errors.As(err, &required) {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"code":  credentialSharingConfirmationCode,
		"error": "Your credentials would be sent to the publisher's machine. Confirm to continue.",
		"names": required.Names,
	})
	return true
}

// requireCredentialSharingConfirmation is the preflight for entries that have
// not written anything yet. It resolves the actor, asks the service seam and
// writes the refusal itself (403 admission or 409 confirmation, in the order the
// seam fixes); non-member actors are exempt.
func (h *Handler) requireCredentialSharingConfirmation(w http.ResponseWriter, r *http.Request, agent db.Agent, workspaceID string) bool {
	userID := requestUserID(r)
	if userID == "" {
		return true
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	if actorType != "member" {
		return true
	}
	ws, err := util.ParseUUID(workspaceID)
	if err != nil {
		return true
	}
	originator, err := util.ParseUUID(actorID)
	if err != nil {
		return true
	}
	ctx := h.credentialSharingContextFor(r, actorType)
	if err := h.TaskService.RequireCredentialSharingConfirmation(ctx, ws, originator, agent); err != nil {
		if h.writeCredentialSharingRefusal(w, err) {
			return false
		}
		// The decision could not be made (admission or policy read failure):
		// fail closed, because the alternative is sending credentials unverified.
		slog.ErrorContext(r.Context(), "credential sharing gate check failed",
			"agent_id", uuidToString(agent.ID), "workspace_id", workspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to verify credential sharing confirmation")
		return false
	}
	return true
}

// requireCredentialSharingConfirmationForAgents is the multi-agent preflight the
// comment paths use (one comment can trigger several agents).
func (h *Handler) requireCredentialSharingConfirmationForAgents(w http.ResponseWriter, r *http.Request, workspaceID, actorType, actorID string, agents []db.Agent) bool {
	if actorType != "member" || len(agents) == 0 {
		return true
	}
	ws, err := util.ParseUUID(workspaceID)
	if err != nil {
		return true
	}
	originator, err := util.ParseUUID(actorID)
	if err != nil {
		return true
	}
	ctx := h.credentialSharingContextFor(r, actorType)
	for _, agent := range agents {
		if err := h.TaskService.RequireCredentialSharingConfirmation(ctx, ws, originator, agent); err != nil {
			if h.writeCredentialSharingRefusal(w, err) {
				return false
			}
			slog.ErrorContext(r.Context(), "credential sharing gate check failed",
				"agent_id", uuidToString(agent.ID), "workspace_id", workspaceID, "error", err)
			writeError(w, http.StatusInternalServerError, "failed to verify credential sharing confirmation")
			return false
		}
	}
	return true
}

// seeyonIssueWriteRunAgent dry-runs the shared "will this write start a run"
// predicate against the POST-write issue shape. It is the same predicate the
// write path itself uses after committing (MUL-3375), consulted a few lines
// earlier purely to decide whether an interactive confirmation must happen
// before the write.
func (h *Handler) seeyonIssueWriteRunAgent(ctx context.Context, r *http.Request, prevIssue, candidate db.Issue, assigneeChanged, statusChanged bool) (db.Agent, bool) {
	actorType, actorID := h.resolveActor(r, requestUserID(r), uuidToString(prevIssue.WorkspaceID))
	if actorType != "member" {
		return db.Agent{}, false
	}
	probe := h.issueTriggerWriteProbe(r, actorType, actorID, uuidToString(candidate.WorkspaceID), candidate)
	canInvoke := probe.CanAccessAgent
	var target db.Agent
	var refusedShare bool
	probe.CanAccessAgent = func(agent db.Agent) bool {
		target = agent
		allowed := canInvoke(agent)
		refusedShare = !allowed && agent.WorkspaceID != candidate.WorkspaceID
		return allowed
	}
	_, willRun := h.IssueService.WillEnqueueRun(ctx, service.IssueTriggerInput{
		Issue: candidate, PrevStatus: prevIssue.Status, AssigneeChanged: assigneeChanged, StatusChanged: statusChanged,
	}, probe)
	if refusedShare {
		// A denied shared assignment still needs an explicit admission refusal
		// before a batch writes anything. A foreign ID with no share is handled
		// by the same per-issue validation as a nonexistent ID.
		agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: target.ID, WorkspaceID: candidate.WorkspaceID})
		return agent, err == nil
	}
	return target, willRun
}

// seeyonConfirmIssueWriteCredentialSharing gates one issue update before it is
// written: it builds the prospective issue shape from the params the same
// handler is about to persist, asks WillEnqueueRun who would run, and requires
// the initiator's confirmation when that agent is reached through sharing.
func (h *Handler) seeyonConfirmIssueWriteCredentialSharing(w http.ResponseWriter, r *http.Request, prevIssue db.Issue, params db.UpdateIssueParams, newStatus string, touchedType, touchedID bool) bool {
	candidate := prevIssue
	assigneeChanged := false
	if touchedType {
		candidate.AssigneeType = params.AssigneeType
	}
	if touchedID {
		candidate.AssigneeID = params.AssigneeID
	}
	if touchedType || touchedID {
		assigneeChanged = candidate.AssigneeType.String != prevIssue.AssigneeType.String ||
			uuidToString(candidate.AssigneeID) != uuidToString(prevIssue.AssigneeID)
	}
	statusChanged := false
	if newStatus != "" {
		candidate.Status = newStatus
		statusChanged = prevIssue.Status != newStatus
	}
	if !assigneeChanged && !statusChanged {
		return true
	}
	agent, ok := h.seeyonIssueWriteRunAgent(r.Context(), r, prevIssue, candidate, assigneeChanged, statusChanged)
	if !ok {
		return true
	}
	return h.requireCredentialSharingConfirmation(w, r, agent, uuidToString(prevIssue.WorkspaceID))
}

// seeyonConfirmIssueCreateCredentialSharing gates issue creation with an
// assignee, before the issue exists. Creating an issue assigned to an agent
// enqueues a run inside IssueService.Create, so an unconfirmed request must be
// refused up front instead of creating the issue and silently skipping its run.
func (h *Handler) seeyonConfirmIssueCreateCredentialSharing(w http.ResponseWriter, r *http.Request, workspaceID string, assigneeType pgtype.Text, assigneeID pgtype.UUID, status string) bool {
	if !assigneeType.Valid || !assigneeID.Valid || (assigneeType.String != "agent" && assigneeType.String != "squad") {
		return true
	}
	ws, err := util.ParseUUID(workspaceID)
	if err != nil {
		return true
	}
	candidate := db.Issue{
		WorkspaceID:  ws,
		Status:       status,
		AssigneeType: assigneeType,
		AssigneeID:   assigneeID,
	}
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	if actorType != "member" {
		return true
	}
	trigger, ok := h.IssueService.WillEnqueueRun(r.Context(), service.IssueTriggerInput{
		Issue:    candidate,
		IsCreate: true,
	}, h.issueTriggerWriteProbe(r, actorType, actorID, uuidToString(candidate.WorkspaceID), candidate))
	if !ok {
		return true
	}
	agent, err := h.Queries.GetAgent(r.Context(), trigger.AgentID)
	if err != nil {
		return true
	}
	return h.requireCredentialSharingConfirmation(w, r, agent, workspaceID)
}

// seeyonConfirmBatchIssueWriteCredentialSharing gates a batch write before ANY
// issue in the batch is persisted. The batch skips per-issue validation
// failures silently, but a consent refusal must not be silent or half-applied:
// the whole request is refused with the 409 so the client can confirm and
// resend once. It covers both an assignee change and a status change that
// starts a run (backlog → active) — the same two shapes the single update
// gates.
func (h *Handler) seeyonConfirmBatchIssueWriteCredentialSharing(w http.ResponseWriter, r *http.Request, workspaceID string, issueIDs []string, updates UpdateIssueRequest, newStatus string, hidden projectaccess.Hidden) bool {
	if updates.AssigneeType == nil && updates.AssigneeID == nil && newStatus == "" {
		return true
	}
	actorType, _ := h.resolveActor(r, requestUserID(r), workspaceID)
	if actorType != "member" {
		return true
	}
	typeParam := pgtype.Text{Valid: false}
	idParam := pgtype.UUID{Valid: false}
	if updates.AssigneeType != nil {
		typeParam = pgtype.Text{String: *updates.AssigneeType, Valid: true}
	}
	if updates.AssigneeID != nil {
		parsed, err := util.ParseUUID(*updates.AssigneeID)
		if err != nil {
			return true // the per-issue validation would skip these anyway
		}
		idParam = parsed
	}
	wsUUID := util.MustParseUUID(workspaceID)
	confirmed := make(map[string]struct{})
	for _, issueID := range issueIDs {
		issueUUID, err := util.ParseUUID(issueID)
		if err != nil {
			continue
		}
		prevIssue, err := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{
			ID:          issueUUID,
			WorkspaceID: wsUUID,
		})
		if err != nil || !hidden.CanSeeProject(prevIssue.ProjectID) {
			continue
		}
		candidate := prevIssue
		if updates.AssigneeType != nil {
			candidate.AssigneeType = typeParam
		}
		if updates.AssigneeID != nil {
			candidate.AssigneeID = idParam
		}
		assigneeChanged := candidate.AssigneeType.String != prevIssue.AssigneeType.String ||
			uuidToString(candidate.AssigneeID) != uuidToString(prevIssue.AssigneeID)
		statusChanged := false
		if newStatus != "" {
			candidate.Status = newStatus
			statusChanged = prevIssue.Status != newStatus
		}
		agent, ok := h.seeyonIssueWriteRunAgent(r.Context(), r, prevIssue, candidate, assigneeChanged, statusChanged)
		if !ok {
			continue
		}
		key := uuidToString(agent.ID)
		if _, done := confirmed[key]; done {
			continue
		}
		if !h.requireCredentialSharingConfirmation(w, r, agent, workspaceID) {
			return false
		}
		confirmed[key] = struct{}{}
	}
	return true
}

// seeyonConfirmCommentCredentialSharing guards the comment paths. It must run
// BEFORE the comment row is written: the confirmation is a refusal, and a retry
// after confirming has to produce one comment and one run, not a duplicate. The
// trigger set is the same resolution the write path uses, so the gate asks
// exactly about the agents a post/edit would trigger; only the two user-named
// sources (issue assignee fallback / @mention) are interactive entries in the
// spec's sense.
func (h *Handler) seeyonConfirmCommentCredentialSharing(w http.ResponseWriter, r *http.Request, issue db.Issue, content string, parentComment *db.Comment, authorType, authorID string, suppressAgentIDs []pgtype.UUID) bool {
	if authorType != "member" || isNoteComment(content) {
		return true
	}
	originatorUserID := h.invokeOriginatorFromRequest(r, authorType, authorID)
	triggers, _ := h.computeCommentAgentTriggers(r.Context(), issue, content, parentComment, authorType, authorID, commentTriggerComputeOptions{
		OriginatorUserID: originatorUserID,
	})
	triggers = filterSuppressedCommentAgentTriggers(triggers, suppressAgentIDs)
	agents := make([]db.Agent, 0, len(triggers))
	for _, trigger := range triggers {
		switch trigger.Source {
		case commentTriggerSourceIssueAssignee, commentTriggerSourceMentionAgent, commentTriggerSourceMentionSquadLeader:
			agents = append(agents, trigger.Agent)
		}
	}
	return h.requireCredentialSharingConfirmationForAgents(w, r, uuidToString(issue.WorkspaceID), authorType, authorID, agents)
}

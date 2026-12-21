// seeyon: 发起人凭据确认在**装配凭据的服务接缝**上执行（spec CB-4）。
//
// 入口只负责两件事：把"本次请求是否已携带确认"放进 context（交互入口读请求头），
// 以及把"自动化、无人可确认"的路径标成 exempt。真正"跨区 ∧ 引用非空 ∧ 策略
// required"的判定与 409 拒绝都发生在 TaskService 装配 overlay 的地方，因此任何
// 新增的入队入口默认被覆盖，不需要逐个入口补门。
//
// 判定顺序（spec AR-1）也收在这一处：先过共享准入（sharing.Adapter），被拒时返回
// **准入错误**（403，与既有准入同文案，不含变量名），只有准入通过才进入确认策略与
// 引用判定。十个 409 入口与入队接缝共用该顺序，入口不各自拼。
//
// 工作区策略 `workspace.settings.credential_sharing_confirmation`（sharing 包解析，
// 缺省 off）决定是否要求确认；off 时准入通过后直接放行，已安装的 CLI/桌面完全不受影响。
//
// by AI.Coding
package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// CredentialSharingConfirmationRequiredError is the typed refusal the HTTP layer
// maps to `409 credential_sharing_confirmation_required`. Names lists the
// variables that would be sent (never their values); it is empty only if the
// decision somehow produced a requirement with no names.
type CredentialSharingConfirmationRequiredError struct {
	Names []string
}

func (e *CredentialSharingConfirmationRequiredError) Error() string {
	return "credential sharing confirmation required: " + strings.Join(e.Names, ", ")
}

// CredentialSharingInvocationNotAllowedError is the typed refusal for a caller
// the receiving workspace does not admit (spec AR-1). It deliberately carries no
// variable names: the confirmation gate must never become a way to learn which
// credentials a refused shared agent references. The HTTP layer maps it to the
// SAME generic admission refusal every other entry point writes — 403
// `invocation_not_allowed` — so the wire contract does not grow a second shape.
type CredentialSharingInvocationNotAllowedError struct{}

func (e *CredentialSharingInvocationNotAllowedError) Error() string {
	return "credential sharing admission denied"
}

// credentialSharingGateKey carries the per-request gate state. The zero value is
// "not confirmed and not exempt": the gate applies, which is the safe default
// for any call path that did not opt out explicitly.
type credentialSharingGateKey struct{}

type credentialSharingGateState struct {
	confirmed bool
	exempt    bool
	comment   *commentCredentialScope
}

// A queued comment keeps only the scope of a member's approval, never their
// credentials. A replay must still pass the live invocation and project checks.
type commentCredentialScope struct {
	input              db.CommentDeliveryObligation
	projectID, squadID pgtype.UUID
}

func (scope *commentCredentialScope) fingerprint(agent db.Agent, names []string) string {
	c := scope.input
	// User input and variable names are PostgreSQL text and cannot contain NUL.
	// Keep the accepted text revision across metadata-only edits.
	keys := slices.Clone(names)
	slices.Sort(keys)
	h := sha256.New()
	fmt.Fprintf(h, "comment-v1:%d:%s:", c.CommentRevision, c.ActorType)
	for _, id := range []pgtype.UUID{
		c.WorkspaceID, c.IssueID, scope.projectID, c.CommentID, c.AgentID, c.ActorID, c.OriginatorUserID, c.AuthoringTaskID,
		agent.WorkspaceID, agent.OwnerID, agent.RuntimeID, scope.squadID,
	} {
		fmt.Fprintf(h, "%s:", id)
	}
	fmt.Fprintf(h, "%s\x00%s", c.CommentContent, strings.Join(keys, "\x00"))
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (scope *commentCredentialScope) matches(workspaceID, memberID pgtype.UUID, agent db.Agent, names []string) bool {
	if scope == nil {
		return false
	}
	c := scope.input
	return c.ActorType == "member" && memberID.Valid && c.ActorID == memberID && c.OriginatorUserID == memberID &&
		c.WorkspaceID == workspaceID && c.AgentID == agent.ID && c.SeeyonCredentialConsent == scope.fingerprint(agent, names)
}

// CommentCredentialConsent captures an explicit confirmation only when the
// current sharing policy actually requires one for this member and agent.
func (s *TaskService) CommentCredentialConsent(ctx context.Context, issue db.Issue, agent db.Agent, squadID pgtype.UUID, p db.UpsertCommentDeliveryObligationParams) (string, error) {
	if !credentialSharingGateStateOf(ctx).confirmed || p.ActorType != "member" || !p.ActorID.Valid || p.ActorID != p.OriginatorUserID ||
		p.WorkspaceID != issue.WorkspaceID || agent.ID != p.AgentID || agent.WorkspaceID == p.WorkspaceID {
		return "", nil
	}
	confirmed, names, err := s.requireCredentialSharingConfirmation(ctx, p.WorkspaceID, p.ActorID, agent)
	if err != nil || !confirmed {
		return "", err
	}
	scope := commentCredentialScope{input: db.CommentDeliveryObligation{
		WorkspaceID: p.WorkspaceID, IssueID: issue.ID, CommentID: p.CommentID, AgentID: p.AgentID, CommentRevision: p.SourceRevision, CommentContent: p.SourceContent,
		ActorType: p.ActorType, ActorID: p.ActorID, OriginatorUserID: p.OriginatorUserID, AuthoringTaskID: p.AuthoringTaskID,
	}, projectID: issue.ProjectID, squadID: squadID}
	return scope.fingerprint(agent, names), nil
}

// WithCommentCredentialConsent narrows even an automatic reconciliation to
// the original approval. Recompute the fingerprint at credential assembly.
func WithCommentCredentialConsent(ctx context.Context, issue db.Issue, squadID pgtype.UUID, input db.CommentDeliveryObligation) context.Context {
	if input.SeeyonCredentialConsent == "" {
		return ctx
	}
	var gate credentialSharingGateState
	if input.WorkspaceID == issue.WorkspaceID && input.IssueID == issue.ID {
		gate.comment = &commentCredentialScope{input: input, projectID: issue.ProjectID, squadID: squadID}
	}
	return context.WithValue(ctx, credentialSharingGateKey{}, gate)
}

// WithCredentialSharingConfirmed marks a request as having the initiator's
// acknowledgement (the interactive entry saw the confirmation header).
func WithCredentialSharingConfirmed(ctx context.Context) context.Context {
	return context.WithValue(ctx, credentialSharingGateKey{}, credentialSharingGateState{confirmed: true})
}

// WithoutCredentialSharingConfirmation marks a call path as automation: nobody
// can confirm (autopilot, automatic retries, channel inbound, A2A, onboarding).
// The alternative controls are the workspace policy, the governance roster and
// the share revocation path (see the spec's boundary section).
func WithoutCredentialSharingConfirmation(ctx context.Context) context.Context {
	return context.WithValue(ctx, credentialSharingGateKey{}, credentialSharingGateState{exempt: true})
}

func credentialSharingGateStateOf(ctx context.Context) credentialSharingGateState {
	if ctx == nil {
		return credentialSharingGateState{}
	}
	state, _ := ctx.Value(credentialSharingGateKey{}).(credentialSharingGateState)
	return state
}

// RequireCredentialSharingConfirmation is the preflight half of the seam. A path
// that persists something BEFORE enqueueing (an issue assign, a comment edit, a
// quick action's comment) calls it first so a refusal happens before that write;
// the enforcing half (resolveInvocationCredentials) covers every other path,
// including future ones.
//
// The admission verdict comes FIRST (spec AR-1): a caller the receiving
// workspace does not admit is answered with the ordinary admission refusal,
// which carries no variable names, instead of a confirmation prompt that would
// disclose them. Only an admitted caller reaches the confirmation policy and
// the reference/value intersection. This is the one place the order is decided,
// so the interactive entries cannot drift from the enqueue seam.
//
// The decision itself is the shared one: sharing.Adapter.CredentialConfirmation
// reads the workspace policy, the agent's effective references and the
// initiator's usable values. A read failure fails closed — an unverifiable
// request must not send credentials.
func (s *TaskService) RequireCredentialSharingConfirmation(ctx context.Context, contextWorkspaceID, originatorUserID pgtype.UUID, agent db.Agent) error {
	_, _, err := s.requireCredentialSharingConfirmation(ctx, contextWorkspaceID, originatorUserID, agent)
	return err
}

// requireCredentialSharingConfirmation is the shared body. It reports whether
// this call actually carried a required confirmation: the preflight callers
// discard that bit, and the enforcing seam records the "confirmed" metric from
// it. Keeping the count there (and NOT in the preflight) prevents a path that
// runs both — issue assign preflights and then enqueues — from counting one
// user decision twice.
func (s *TaskService) requireCredentialSharingConfirmation(ctx context.Context, contextWorkspaceID, originatorUserID pgtype.UUID, agent db.Agent) (bool, []string, error) {
	if s == nil || s.Queries == nil {
		return false, nil, nil
	}
	gate := credentialSharingGateStateOf(ctx)
	if gate.exempt {
		return false, nil, nil
	}
	if !contextWorkspaceID.Valid || !agent.WorkspaceID.Valid || contextWorkspaceID == agent.WorkspaceID {
		return false, nil, nil
	}
	workspaceID := util.UUIDToString(contextWorkspaceID)
	userID := util.UUIDToString(originatorUserID)
	adapter := &sharing.Adapter{Queries: s.Queries, AgentSecrets: s.AgentSecrets}
	// Admission before confirmation (spec AR-1). AdmitCrossWorkspaceCaller folds
	// the archived precondition into the shared verdict, so deny / rejected /
	// archived all answer the same 403 without names. A read failure is NOT a
	// denial: it is returned so the caller fails closed with its own error.
	allowed, err := adapter.AdmitCrossWorkspaceCaller(ctx, agent, workspaceID, userID)
	if err != nil {
		return false, nil, fmt.Errorf("credential sharing admission: %w", err)
	}
	if !allowed {
		return false, nil, &CredentialSharingInvocationNotAllowedError{}
	}
	// An unattributed run (squad leader, autopilot schedule) resolves no
	// initiator values at all, so there is nothing to confirm (spec S-14).
	if !originatorUserID.Valid {
		return false, nil, nil
	}
	confirmation, err := adapter.CredentialConfirmation(ctx, agent, workspaceID, originatorUserID)
	if err != nil {
		return false, nil, fmt.Errorf("credential sharing confirmation: %w", err)
	}
	if !confirmation.Required {
		return false, nil, nil
	}
	if gate.confirmed || gate.comment.matches(contextWorkspaceID, originatorUserID, agent, confirmation.Names) {
		// The enforcing seam records the audit line and the metric, so a path
		// that preflights and then enqueues does not double-audit one click.
		return true, confirmation.Names, nil
	}
	// This is the first unconfirmed request, not a user's decision to decline:
	// the client can cancel the dialog locally without reporting it, so the
	// audit says "not confirmed" and the spec does not promise a decline record.
	auditCredentialSharingDecision(ctx, "not_confirmed", agent, userID, workspaceID, confirmation.Names)
	s.Metrics.RecordSharingCredentialConfirmation("required")
	return false, confirmation.Names, &CredentialSharingConfirmationRequiredError{Names: confirmation.Names}
}

// resolveInvocationCredentials is the single place every enqueue path resolves
// the initiator's values AND enforces the confirmation decision. Callers pass
// the workspace the run belongs to (issue / chat session / quick-create
// workspace), which is what makes "cross-workspace" decidable here.
//
// The gate runs BEFORE the overlay (spec AR-1): admission and confirmation
// decide whether the invocation may proceed at all, while the overlay resolves
// values for an invocation already allowed to proceed. With the old order a
// refused caller could still learn the agent's referenced names from a
// missing-variable refusal, which is the same disclosure the 409 order closes.
func (s *TaskService) resolveInvocationCredentials(ctx context.Context, contextWorkspaceID, originatorUserID pgtype.UUID, agent db.Agent) ([]byte, []variables.AuditUse, error) {
	confirmed, names, err := s.requireCredentialSharingConfirmation(ctx, contextWorkspaceID, originatorUserID, agent)
	if err != nil {
		return nil, nil, err
	}
	if confirmed {
		// One audit line and one metric per user decision, at the seam that
		// actually enqueues (the handler preflight runs the gate too).
		auditCredentialSharingDecision(ctx, "confirmed", agent,
			util.UUIDToString(originatorUserID), util.UUIDToString(contextWorkspaceID), names)
		s.Metrics.RecordSharingCredentialConfirmation("confirmed")
	}
	sealed, uses, err := s.buildVariableOverlay(ctx, originatorUserID, agent)
	if err != nil || len(sealed) == 0 {
		// A refusal from the resolver is already fail-closed; an empty overlay
		// means the agent references nothing (or the run is unattributed), so
		// no value would be sent.
		return sealed, uses, err
	}
	return sealed, uses, nil
}

// resolveWakeupCredentials assembles the credentials an issue-wakeup run
// carries (spec AU-2 / AU-3). It is deliberately a thin wrapper: the actual
// resolution, sealing and sharing admission stay in resolveInvocationCredentials,
// so wakeup cannot grow a second variable-resolution path.
//
// A wakeup is automation — nobody can confirm a firing — so the confirmation
// gate is exempt and no request header is involved. An empty assembly for an
// agent that references variables is fail-closed: the caller skips this run and
// records why, instead of waking the agent with literal $NAME placeholders. An
// unattributed run (no originator) injects nothing by design (spec S-14).
func (s *TaskService) resolveWakeupCredentials(ctx context.Context, contextWorkspaceID, originatorUserID pgtype.UUID, agent db.Agent) ([]byte, []variables.AuditUse, error) {
	if !originatorUserID.Valid {
		return nil, nil, nil
	}
	sealed, uses, err := s.resolveInvocationCredentials(
		WithoutCredentialSharingConfirmation(ctx), contextWorkspaceID, originatorUserID, agent)
	if err != nil {
		return nil, nil, err
	}
	if len(sealed) == 0 && s.agentReferencesVariables(ctx, agent) {
		return nil, nil, fmt.Errorf("agent references variables but no credential overlay could be assembled")
	}
	return sealed, uses, nil
}

// auditCredentialSharingDecision writes one structured audit record for a
// confirmation decision. There is no table for this (the spec forbids a new
// one), and `user_variable_reveal` means "the owner read a plaintext", so
// reusing it would corrupt a security trail. The line carries who / which agent
// / which names / when — never a value.
func auditCredentialSharingDecision(ctx context.Context, decision string, agent db.Agent, userID, workspaceID string, names []string) {
	slog.InfoContext(ctx, "credential sharing confirmation",
		"event", "credential_sharing",
		"decision", decision,
		"user_id", userID,
		"agent_id", util.UUIDToString(agent.ID),
		"agent_workspace_id", util.UUIDToString(agent.WorkspaceID),
		"workspace_id", workspaceID,
		"names", names,
		"at", time.Now().UTC().Format(time.RFC3339),
	)
}

// taskContextWorkspaceID resolves the workspace a queued task's context belongs
// to. Retry paths use it so the credential gate can
// still state the workspace even though retries are exempt.
func (s *TaskService) taskContextWorkspaceID(ctx context.Context, task db.AgentTaskQueue) pgtype.UUID {
	if task.WorkspaceID.Valid {
		return task.WorkspaceID
	}
	if task.IssueID.Valid {
		if issue, err := s.Queries.GetIssue(ctx, task.IssueID); err == nil {
			return issue.WorkspaceID
		}
	}
	if task.ChatSessionID.Valid {
		if session, err := s.Queries.GetChatSession(ctx, task.ChatSessionID); err == nil {
			return session.WorkspaceID
		}
	}
	return pgtype.UUID{}
}

// MergePendingComment updates the initiating member and all their credentials
// together. A refusal leaves the existing run and its audit trail untouched.
func (s *TaskService) MergePendingComment(ctx context.Context, issue db.Issue, agent db.Agent, accepted db.CommentDeliveryObligation, p db.MergeCommentIntoPendingTaskParams) (db.AgentTaskQueue, error) {
	if err := s.guardRunProjectAccess(ctx, issue, agent, p.NewOriginatorUserID, p.NewAccountableUserID); err != nil {
		return db.AgentTaskQueue{}, err
	}
	overlay, uses, err := s.resolveInvocationCredentials(ctx, issue.WorkspaceID, p.NewOriginatorUserID, agent)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	p.NewRuntimeCredentialOverlay = overlay
	var merged db.AgentTaskQueue
	err = s.WithAcceptedCommentWrite(ctx, issue, agent, accepted, p.NewOriginatorUserID, p.NewAccountableUserID, func(q *db.Queries, head pgtype.Text) error {
		p.HeadSha = head
		row, err := q.MergeCommentIntoPendingTask(ctx, p)
		if err != nil {
			return err
		}
		merged = row
		recordVariableAuditUseWith(ctx, q, row, p.NewOriginatorUserID, uses)
		return nil
	})
	return merged, err
}

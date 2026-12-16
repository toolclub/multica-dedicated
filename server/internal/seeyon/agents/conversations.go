package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type Conversation struct {
	Attempt       int       `json:"attempt"`
	SessionID     string    `json:"session_id"`
	TaskID        string    `json:"task_id"`
	State         string    `json:"state"`
	CreatedAt     time.Time `json:"created_at"`
	Current       bool      `json:"current"`
	CanSend       bool      `json:"can_send"`
	ResponseOnly  bool      `json:"response_only"`
	BlockedReason string    `json:"blocked_reason"`
}
type ConversationMessageRequest struct {
	Content    string `json:"content"`
	RequestKey string `json:"request_key"`
}
type ConversationMessageResult struct {
	MessageID     string    `json:"message_id"`
	TaskID        string    `json:"task_id"`
	SessionID     string    `json:"session_id"`
	Attempt       int       `json:"attempt"`
	Queued        bool      `json:"queued"`
	SupportsQueue bool      `json:"supports_queue"`
	ResponseOnly  bool      `json:"response_only"`
	CreatedAt     time.Time `json:"created_at"`
}
type conversationHost interface {
	Conversations(context.Context, Actor, Operation) ([]Conversation, error)
	SendConversation(context.Context, Actor, Operation, string, ConversationMessageRequest) (ConversationMessageResult, error)
}

func (s *Service) conversations(w http.ResponseWriter, r *http.Request) {
	a, op, ok := s.ownOperation(w, r, false)
	if !ok {
		return
	}
	host, ok := s.Host.(conversationHost)
	if !ok {
		failHTTP(w, problem(503, "conversation_unavailable"))
		return
	}
	items, err := host.Conversations(r.Context(), a, op)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, map[string]any{"items": items})
}
func (s *Service) conversationMessage(w http.ResponseWriter, r *http.Request) {
	a, op, ok := s.ownOperation(w, r, false)
	if !ok {
		return
	}
	host, ok := s.Host.(conversationHost)
	if !ok {
		failHTTP(w, problem(503, "conversation_unavailable"))
		return
	}
	id := chi.URLParam(r, "sessionID")
	var body ConversationMessageRequest
	if !decode(w, r, &body) {
		return
	}
	if !validID(id) || !validID(body.RequestKey) || strings.TrimSpace(body.Content) == "" || len(body.Content) > 64<<10 || strings.ContainsRune(body.Content, 0) {
		failHTTP(w, problem(400, "invalid_conversation_message"))
		return
	}
	result, err := host.SendConversation(r.Context(), a, op, id, body)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 201, result)
}

func recordConversation(ctx context.Context, q db.DBTX, op Operation) error {
	if !validID(op.SessionID) || !validID(op.Context.ExecutorID) || !validID(op.Selection.RuntimeID) {
		return nil
	}
	err := db.New(q).SeeyonPlazaConversationRecord(ctx, db.SeeyonPlazaConversationRecordParams{OperationID: op.ID, Attempt: int64(op.Attempt), OwnerID: op.OwnerID, WorkspaceID: op.WorkspaceID, SessionID: op.SessionID, ExecutorID: op.Context.ExecutorID, RuntimeID: op.Selection.RuntimeID, TaskID: op.TaskID, State: op.State})
	return err
}
func (p *PlatformHost) Conversations(ctx context.Context, a Actor, op Operation) ([]Conversation, error) {
	if a.UserID != op.OwnerID || a.WorkspaceID != op.WorkspaceID {
		return nil, problem(404, "not_found")
	}
	if err := p.member(ctx, a.UserID, a.WorkspaceID); err != nil {
		return nil, err
	}

	rows, err := db.New(p.Store.Pool).SeeyonPlazaConversationList(ctx, db.SeeyonPlazaConversationListParams{OperationID: op.ID, OwnerID: a.UserID, WorkspaceID: a.WorkspaceID})
	if err != nil {
		return nil, err
	}
	items := []Conversation{}
	reason := ""
	if _, err = p.runtime(ctx, a, op.Selection); err != nil {
		reason = "runtime_unavailable"
	}
	if p.Tasks == nil {
		reason = "conversation_unavailable"
	}
	if executor, parseErr := parseID(op.Context.ExecutorID); parseErr == nil {
		agent, loadErr := p.Queries.GetAgent(ctx, executor)
		if loadErr != nil {
			reason = "conversation_binding_changed"
		} else if agent.Kind != "system" && (p.CanInvoke == nil || !p.CanInvoke(ctx, agent, a.UserID, a.WorkspaceID)) {
			reason = "helper_not_available"
		}
	}

	for _, row := range rows {
		item := Conversation{Attempt: int(row.Attempt), SessionID: row.SessionID, TaskID: row.TaskID, State: row.State, CreatedAt: row.CreatedAt.Time}
		sessionStatus, boundRuntime, archived := row.SessionStatus, row.BoundRuntime, row.Archived
		item.Current = item.Attempt == op.Attempt && item.SessionID == op.SessionID
		if item.Current {
			item.State = op.State
			if item.TaskID == "" {
				item.TaskID = op.TaskID
			}
			item.ResponseOnly = op.State != "pending" && op.State != "running"
			item.BlockedReason = reason
			item.CanSend = reason == ""
			if sessionStatus != "active" || archived || boundRuntime != op.Selection.RuntimeID {
				item.CanSend = false
				item.BlockedReason = "conversation_binding_changed"
			}
		} else {
			item.BlockedReason = "past_attempt_read_only"
		}
		items = append(items, item)
	}
	return items, nil
}
func (p *PlatformHost) SendConversation(ctx context.Context, a Actor, op Operation, sessionID string, input ConversationMessageRequest) (ConversationMessageResult, error) {
	var result ConversationMessageResult
	if a.UserID != op.OwnerID || a.WorkspaceID != op.WorkspaceID {
		return result, problem(404, "not_found")
	}
	if _, err := p.runtime(ctx, a, op.Selection); err != nil {
		return result, err
	}
	if p.Tasks == nil {
		return result, problem(503, "conversation_unavailable")
	}
	tx, err := p.Store.Pool.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	locked, err := q.SeeyonPlazaConversationLockOwned(ctx, db.SeeyonPlazaConversationLockOwnedParams{OperationID: op.ID, OwnerID: a.UserID, WorkspaceID: a.WorkspaceID})
	if err != nil {
		return result, translateStoreError(err)
	}
	var current Operation
	if err = json.Unmarshal(locked.Data, &current); err != nil {
		return result, err
	}
	current.State = locked.State
	if current.Attempt != op.Attempt || current.SessionID != sessionID || current.SessionID == "" {
		return result, problem(409, "past_attempt_read_only")
	}
	replay, err := q.SeeyonPlazaConversationReplay(ctx, db.SeeyonPlazaConversationReplayParams{OperationID: op.ID, Attempt: int64(op.Attempt), RequestKey: input.RequestKey})
	if err == nil {
		if replay.ContentHash != Digest([]byte(input.Content)) {
			return result, problem(409, "request_key_reused")
		}
		result = ConversationMessageResult{MessageID: replay.MessageID, TaskID: replay.TaskID, SessionID: replay.SessionID, Attempt: int(replay.Attempt), Queued: replay.Queued, ResponseOnly: replay.ResponseOnly, CreatedAt: replay.CreatedAt.Time, SupportsQueue: true}
		return result, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	sid, _ := parseID(sessionID)
	session, err := p.Queries.GetChatSession(ctx, sid)
	if err != nil {
		return result, translateStoreError(err)
	}
	if util.UUIDToString(session.CreatorID) != a.UserID || util.UUIDToString(session.WorkspaceID) != a.WorkspaceID || util.UUIDToString(session.AgentID) != current.Context.ExecutorID || session.Status != "active" {
		return result, problem(409, "conversation_binding_changed")
	}
	agent, err := p.Queries.GetAgent(ctx, session.AgentID)
	if err != nil {
		return result, translateStoreError(err)
	}
	if agent.ArchivedAt.Valid || util.UUIDToString(agent.RuntimeID) != current.Selection.RuntimeID {
		return result, problem(409, "conversation_binding_changed")
	}
	if agent.Kind != "system" && (p.CanInvoke == nil || !p.CanInvoke(ctx, agent, a.UserID, a.WorkspaceID)) {
		return result, problem(403, "helper_not_available")
	}
	user, _ := parseID(a.UserID)
	// The operation lock serializes cancellation/retry/admission. The existing
	// service preserves chat input ownership, attribution, and daemon steering.
	sent, err := p.Tasks.SendDirectChatMessage(ctx, session, agent, user, input.Content, nil, "member", user)
	if err != nil {
		return result, err
	}
	result = ConversationMessageResult{MessageID: util.UUIDToString(sent.Message.ID), TaskID: util.UUIDToString(sent.Task.ID), SessionID: sessionID, Attempt: current.Attempt, Queued: sent.Queued, SupportsQueue: true, ResponseOnly: locked.State != "pending" && locked.State != "running", CreatedAt: sent.Message.CreatedAt.Time}
	err = q.SeeyonPlazaConversationAdmit(ctx, db.SeeyonPlazaConversationAdmitParams{OperationID: op.ID, Attempt: int64(current.Attempt), RequestKey: input.RequestKey, SessionID: sessionID, TaskID: result.TaskID, MessageID: result.MessageID, ContentHash: Digest([]byte(input.Content)), Queued: result.Queued, ResponseOnly: result.ResponseOnly, CreatedAt: pgtype.Timestamptz{Time: result.CreatedAt, Valid: true}})
	if err == nil {
		err = recordConversation(ctx, tx, current)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		_, _ = p.Tasks.CancelTaskByUser(context.WithoutCancel(ctx), sent.Task.ID, service.TaskCancellationActor{Type: "member", ID: user})
		return ConversationMessageResult{}, err
	}
	return result, nil
}

func (s *Store) resolveConversationDispatch(ctx context.Context, taskID, sessionID, agentID, runtimeID, daemonID, originatorID string) (Dispatch, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Dispatch{}, false, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	found, err := q.SeeyonPlazaConversationFind(ctx, db.SeeyonPlazaConversationFindParams{SessionID: sessionID, ExecutorID: agentID})
	operationID, attempt := found.OperationID, found.Attempt
	if errors.Is(err, pgx.ErrNoRows) {
		legacy, legacyErr := q.SeeyonPlazaConversationFindLegacy(ctx, db.SeeyonPlazaConversationFindLegacyParams{SessionID: sessionID, ExecutorID: agentID})
		operationID, attempt, err = legacy.ID, legacy.Attempt, legacyErr
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Dispatch{}, false, nil
	}
	if err != nil {
		return Dispatch{}, false, err
	}
	locked, err := q.SeeyonPlazaConversationLock(ctx, operationID)
	if err != nil {
		return Dispatch{}, true, translateStoreError(err)
	}
	var op Operation
	if err = json.Unmarshal(locked.Data, &op); err != nil {
		return Dispatch{}, true, err
	}
	op.State = locked.State
	if op.Attempt != int(attempt) || op.SessionID != sessionID || op.Context.ExecutorID != agentID || op.OwnerID != originatorID || op.Selection.RuntimeID != runtimeID || op.Context.DaemonID != daemonID {
		return Dispatch{}, true, problem(409, "operation_binding_changed")
	}
	active := op.State == "pending" || op.State == "running"
	if op.TaskID == "" {
		initial, err := q.SeeyonPlazaConversationInitialTask(ctx, db.SeeyonPlazaConversationInitialTaskParams{TaskID: taskID, SessionID: sessionID, ExecutorID: agentID, RuntimeID: runtimeID, OwnerID: op.OwnerID, Prompt: operationPrompt(op)})
		if err != nil {
			return Dispatch{}, true, err
		}
		if !initial {
			return Dispatch{}, true, problem(409, "conversation_task_not_admitted")
		}
		op.TaskID = taskID
		body, _ := json.Marshal(op)
		if err = q.SeeyonPlazaConversationBindTask(ctx, db.SeeyonPlazaConversationBindTaskParams{OperationID: op.ID, Data: body}); err != nil {
			return Dispatch{}, true, err
		}
		if err = recordConversation(ctx, tx, op); err != nil {
			return Dispatch{}, true, err
		}
	}
	responseOnly := false
	if op.TaskID != "" && op.TaskID != taskID {
		responseOnly, err = q.SeeyonPlazaConversationAdmittedTask(ctx, db.SeeyonPlazaConversationAdmittedTaskParams{OperationID: op.ID, Attempt: int64(op.Attempt), TaskID: taskID, SessionID: sessionID, ExecutorID: agentID, RuntimeID: runtimeID, OwnerID: op.OwnerID, WorkspaceID: op.WorkspaceID})
		if err != nil {
			return Dispatch{}, true, problem(409, "conversation_task_not_admitted")
		}
		if !active || responseOnly {
			responseOnly = true
		} else {
			previous, err := q.SeeyonPlazaConversationTaskStopped(ctx, op.TaskID)
			if err != nil {
				return Dispatch{}, true, err
			}
			if !previous.Stopped || (previous.Status != "completed" && previous.Status != "failed" && previous.Status != "cancelled") {
				return Dispatch{}, true, problem(409, "previous_operation_still_running")
			}
			op.TaskID = taskID
			body, _ := json.Marshal(op)
			if err = q.SeeyonPlazaConversationBindTask(ctx, db.SeeyonPlazaConversationBindTaskParams{OperationID: op.ID, Data: body}); err != nil {
				return Dispatch{}, true, err
			}
			if err = recordConversation(ctx, tx, op); err != nil {
				return Dispatch{}, true, err
			}
		}
	} else if !active {
		return Dispatch{}, true, problem(409, "operation_binding_changed")
	}
	if err = tx.Commit(ctx); err != nil {
		return Dispatch{}, true, err
	}
	d := Dispatch{OperationID: op.ID, ResponseOnly: responseOnly, FullAccess: active && !responseOnly && op.Kind == "install" && op.Selection.FullAccess}
	if responseOnly {
		d.OperationSummary = ResponseOnlySummary(op)
	}
	if op.Kind == "export" && !responseOnly {
		d.LocalRoot = op.Selection.Root
		d.DaemonID = daemonID
	}
	return d, true, nil
}

func (s *Store) hasAdmittedPendingTask(ctx context.Context, op Operation) (bool, error) {
	return db.New(s.Pool).SeeyonPlazaConversationHasPending(ctx, db.SeeyonPlazaConversationHasPendingParams{OperationID: op.ID, Attempt: int64(op.Attempt), SessionID: op.SessionID, TaskID: op.TaskID})
}

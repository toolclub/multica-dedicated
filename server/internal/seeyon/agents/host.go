package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

type PlatformHost struct {
	AgentSecrets       *agentsecret.Codec
	ResolveWorkspace   func(*http.Request) (string, error)
	Store              *Store
	Queries            *db.Queries
	Tasks              *service.TaskService
	CanInvoke          func(context.Context, db.Agent, string, string) bool
	AgentChanged       func(context.Context, db.Agent, string, bool)
	ResolveMCP         func(context.Context, db.Agent) (json.RawMessage, error)
	RequireStopReceipt bool
}

func parseID(value string) (pgtype.UUID, error) {
	id, err := util.ParseUUID(value)
	if err != nil || !id.Valid {
		return pgtype.UUID{}, problem(400, "invalid_id")
	}
	return id, nil
}
func (p *PlatformHost) Actor(r *http.Request) (Actor, error) {
	return p.resolveActor(r, false)
}

func (p *PlatformHost) resolveActor(r *http.Request, maintenance bool) (Actor, error) {
	a := Actor{UserID: r.Header.Get("X-User-ID"), WorkspaceID: r.Header.Get("X-Workspace-ID"), Human: r.Header.Get("X-Actor-Source") == ""}
	if !validID(a.UserID) {
		return a, problem(401, "authentication_required")
	}
	if !a.Human {
		if r.Header.Get("X-Actor-Source") != "task_token" {
			return a, problem(403, "human_or_task_identity_required")
		}
		a.TaskID = r.Header.Get("X-Task-ID")
		a.AgentID = r.Header.Get("X-Agent-ID")
		if !validID(a.TaskID) || !validID(a.AgentID) {
			return a, problem(403, "task_identity_required")
		}
	}
	if a.Human && p.ResolveWorkspace != nil {
		workspace, err := p.ResolveWorkspace(r)
		if err != nil {
			return a, err
		}
		a.WorkspaceID = workspace
	}
	if !validID(a.WorkspaceID) {
		return a, problem(400, "workspace_required")
	}
	if p.Queries == nil {
		return a, problem(503, "workspace_authorization_unavailable")
	}
	u, _ := parseID(a.UserID)
	w, _ := parseID(a.WorkspaceID)
	member, err := p.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{UserID: u, WorkspaceID: w})
	if maintenance && a.Human && (err == nil || errors.Is(err, pgx.ErrNoRows)) {
		user, e := p.Queries.GetUser(r.Context(), u)
		if e != nil {
			return a, translateStoreError(e)
		}
		if user.IsSuperAdmin {
			a.WorkspaceAdmin = true
			return a, nil
		}
	}
	if err != nil {
		return a, problem(404, "workspace_not_found")
	}
	a.WorkspaceAdmin = member.Role == "owner" || member.Role == "admin"
	return a, nil
}

func (p *PlatformHost) member(ctx context.Context, user, workspace string) error {
	u, err := parseID(user)
	if err != nil {
		return err
	}
	w, err := parseID(workspace)
	if err != nil {
		return err
	}
	_, err = p.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: u, WorkspaceID: w})
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "workspace_not_found")
	}
	return err
}
func (p *PlatformHost) runtime(ctx context.Context, a Actor, input Selection) (db.AgentRuntime, error) {
	if a.WorkspaceID != "" && a.WorkspaceID != input.WorkspaceID {
		return db.AgentRuntime{}, problem(404, "workspace_not_found")
	}
	if err := p.member(ctx, a.UserID, input.WorkspaceID); err != nil {
		return db.AgentRuntime{}, err
	}
	id, err := parseID(input.RuntimeID)
	if err != nil {
		return db.AgentRuntime{}, err
	}
	rt, err := p.Queries.GetAgentRuntime(ctx, id)
	if err != nil {
		return rt, translateStoreError(err)
	}
	if util.UUIDToString(rt.WorkspaceID) != input.WorkspaceID || util.UUIDToString(rt.OwnerID) != a.UserID || rt.RuntimeMode != "local" || !rt.DaemonID.Valid || rt.DaemonID.String == "" {
		return rt, problem(403, "own_local_runtime_required")
	}
	if rt.Status != "online" || !rt.LastSeenAt.Valid || time.Since(rt.LastSeenAt.Time) > 5*time.Minute {
		return rt, problem(409, "runtime_offline")
	}
	return rt, nil
}

func (p *PlatformHost) Options(ctx context.Context, a Actor, workspace string) (any, error) {
	if err := p.member(ctx, a.UserID, workspace); err != nil {
		return nil, err
	}
	w, _ := parseID(workspace)
	runtimes, err := p.Queries.ListAgentRuntimes(ctx, w)
	if err != nil {
		return nil, err
	}
	all, err := p.Queries.ListAgents(ctx, w)
	if err != nil {
		return nil, err
	}
	rt := make([]map[string]any, 0)
	available := map[string]bool{}
	for _, r := range runtimes {
		if util.UUIDToString(r.OwnerID) != a.UserID || r.RuntimeMode != "local" || !r.DaemonID.Valid {
			continue
		}
		id := util.UUIDToString(r.ID)
		available[id] = true
		var metadata any
		_ = json.Unmarshal(r.Metadata, &metadata)
		var custom *string
		if r.CustomName.Valid {
			value := r.CustomName.String
			custom = &value
		}
		rt = append(rt, map[string]any{"id": id, "workspace_id": workspace, "daemon_id": r.DaemonID.String, "name": r.Name, "custom_name": custom, "runtime_mode": "local", "provider": r.Provider, "launch_header": "", "status": r.Status, "device_info": r.DeviceInfo, "metadata": metadata, "owner_id": a.UserID, "visibility": r.Visibility, "profile_id": nil, "last_seen_at": r.LastSeenAt.Time, "created_at": r.CreatedAt.Time, "updated_at": r.UpdatedAt.Time})
	}
	items := make([]map[string]any, 0)
	for _, agent := range all {
		if agent.ArchivedAt.Valid || agent.Kind != "user" || !available[util.UUIDToString(agent.RuntimeID)] {
			continue
		}
		canRun := p.CanInvoke != nil && p.CanInvoke(ctx, agent, a.UserID, workspace)
		items = append(items, map[string]any{"id": util.UUIDToString(agent.ID), "name": agent.Name, "description": agent.Description, "runtime_id": util.UUIDToString(agent.RuntimeID), "can_export": util.UUIDToString(agent.OwnerID) == a.UserID && util.UUIDToString(agent.WorkspaceID) == workspace, "can_execute": canRun})
	}
	return map[string]any{"workspace_id": workspace, "runtimes": rt, "agents": items}, nil
}

func (p *PlatformHost) AuthorizeSelection(r *http.Request, a Actor, input Selection, kind string) (Context, error) {
	rt, err := p.runtime(r.Context(), a, input)
	if err != nil {
		return Context{}, err
	}
	result := Context{DaemonID: rt.DaemonID.String, Provider: rt.Provider}
	if kind == "install" && input.TargetAgentID != "" {
		previous, err := p.authorizeUpdate(r.Context(), a, input)
		if err != nil {
			return result, err
		}
		result.PreviousOperationID = previous.ID
		result.PreviousReleaseID = previous.ReleaseID
	}
	if kind == "install" && !SupportsAssembly(rt.Provider) {
		return result, problem(409, "full_access_provider_unsupported")
	}
	if input.ProjectID != "" {
		projectID, err := parseID(input.ProjectID)
		if err != nil {
			return result, err
		}
		workspaceID, _ := parseID(input.WorkspaceID)
		hidden, err := hiddenActorProjects(r.Context(), p.Queries, Actor{WorkspaceID: input.WorkspaceID, UserID: a.UserID})
		if err != nil {
			return result, err
		}
		if !hidden.CanSeeProject(projectID) {
			return result, problem(404, "not_found")
		}
		if _, err = p.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{ID: projectID, WorkspaceID: workspaceID}); err != nil {
			return result, translateStoreError(err)
		}
	}
	u, _ := parseID(a.UserID)
	user, err := p.Queries.GetUser(r.Context(), u)
	if err != nil {
		return result, err
	}
	result.OwnerName = user.Name
	var metadata map[string]any
	_ = json.Unmarshal(rt.Metadata, &metadata)
	if value, ok := metadata["version"].(string); ok {
		result.Version = value
	}
	if input.HelperID != "" {
		id, _ := parseID(input.HelperID)
		helper, err := p.Queries.GetAgent(r.Context(), id)
		if err != nil {
			return result, translateStoreError(err)
		}
		if helper.ArchivedAt.Valid || helper.RuntimeID != rt.ID || p.CanInvoke == nil || !p.CanInvoke(r.Context(), helper, a.UserID, input.WorkspaceID) {
			return result, problem(403, "helper_not_available")
		}
	}
	if kind == "export" {
		id, _ := parseID(input.SourceID)
		agent, err := p.Queries.GetAgent(r.Context(), id)
		if err != nil {
			return result, translateStoreError(err)
		}
		if util.UUIDToString(agent.OwnerID) != a.UserID || util.UUIDToString(agent.WorkspaceID) != input.WorkspaceID || agent.RuntimeID != rt.ID || agent.ArchivedAt.Valid || agent.Kind != "user" {
			return result, problem(403, "own_source_agent_required")
		}
		result.Blueprint = Blueprint{Description: agent.Description, Instructions: agent.Instructions, RecommendedProvider: rt.Provider, RecommendedModel: agent.Model.String, ConversationStarters: []Starter{}}
		mcp, err := p.AgentSecrets.AgentMCP(agent)
		if err != nil {
			return result, err
		}
		if p.ResolveMCP != nil {
			mcp, err = p.ResolveMCP(r.Context(), agent)
			if err != nil {
				return result, err
			}
		}
		mcp, err = mcpWorkspaceTemplate(mcp, input.Root)
		if err != nil {
			return result, err
		}
		result.Blueprint.MCP, err = portableMCP(mcp)
		if err != nil {
			return result, err
		}
		_ = json.Unmarshal(agent.ConversationStarters, &result.Blueprint.ConversationStarters)
		if strings.TrimSpace(result.Blueprint.Instructions) == "" {
			result.Blueprint.Instructions = "Follow the bound workspace's AGENTS.md and the installed capabilities to complete the user's request with verifiable results."
		}
		if input.PersonalSkills {
			if p.Tasks == nil {
				return result, problem(503, "skill_source_unavailable")
			}
			skills, err := p.Tasks.LoadExportableAgentSkills(r.Context(), agent.ID, agent.WorkspaceID)
			if err != nil {
				return result, err
			}
			files, guidance, err := PortablePlatformSkills(skills)
			if err != nil {
				return result, err
			}
			result.PlatformFiles = files
			for _, sk := range skills {
				result.Blueprint.Skills = append(result.Blueprint.Skills, PlatformSkill{Name: sk.Name, Directory: platformSkillDirectory(sk.ID, sk.Name)})
			}
			if guidance != "" {
				result.Blueprint.Instructions += "\n\nImported platform skill bindings:" + guidance
			}
		}
	}
	return result, nil
}

func (p *PlatformHost) PrepareOperation(r *http.Request, a Actor, op Operation) (TaskRef, error) {
	rt, err := p.runtime(r.Context(), a, op.Selection)
	if err != nil {
		return TaskRef{}, err
	}
	u, _ := parseID(a.UserID)
	w, _ := parseID(op.WorkspaceID)
	tx, err := p.Store.Pool.Begin(r.Context())
	if err != nil {
		return TaskRef{}, err
	}
	defer tx.Rollback(r.Context())
	q := p.Queries.WithTx(tx)
	if _, err = q.LockWorkspaceForChatSessionCreate(r.Context(), w); err != nil {
		return TaskRef{}, translateStoreError(err)
	}
	var agent db.Agent
	if op.Selection.HelperID == "" {
		model := pgtype.Text{String: op.Selection.Model, Valid: op.Selection.Model != ""}
		boundAgentID := op.Selection.TargetAgentID
		if op.Kind == "export" {
			boundAgentID = op.Selection.SourceID
		}
		if !model.Valid && boundAgentID != "" {
			id, err := parseID(boundAgentID)
			if err != nil {
				return TaskRef{}, err
			}
			bound, err := q.GetAgent(r.Context(), id)
			if err != nil {
				return TaskRef{}, translateStoreError(err)
			}
			if bound.ArchivedAt.Valid || bound.OwnerID != u || bound.WorkspaceID != w || bound.RuntimeID != rt.ID {
				return TaskRef{}, problem(409, "configuration_changed")
			}
			model = bound.Model
		}
		agent, err = q.CreateAgentBuilder(r.Context(), db.CreateAgentBuilderParams{WorkspaceID: w, Name: fmt.Sprintf(".seeyon-agent-plaza-%s-%d", op.ID, op.Attempt), RuntimeMode: rt.RuntimeMode, RuntimeID: rt.ID, OwnerID: u, Model: model, Instructions: "You are the private workspace capability assistant. Follow the exact platform operation, keep credentials and raw memories out of packages and reports, use its deterministic worker, and do not create agents or publish content yourself.", SystemKey: pgtype.Text{String: fmt.Sprintf("agent_builder:seeyon:%s:%d", op.ID, op.Attempt), Valid: true}})
	} else {
		id, _ := parseID(op.Selection.HelperID)
		agent, err = q.GetAgent(r.Context(), id)
		if err == nil && (agent.RuntimeID != rt.ID || agent.ArchivedAt.Valid || p.CanInvoke == nil || !p.CanInvoke(r.Context(), agent, a.UserID, op.WorkspaceID)) {
			err = problem(403, "helper_not_available")
		}
	}
	if err != nil {
		return TaskRef{}, err
	}
	cs, err := q.CreateChatSession(r.Context(), db.CreateChatSessionParams{ID: dbid.NewV7(), WorkspaceID: w, AgentID: agent.ID, CreatorID: u, Title: "Agent Plaza: " + op.Selection.Name})
	if err != nil {
		return TaskRef{}, err
	}
	if _, err = q.MarkChatSessionExplicitlyCreated(r.Context(), cs.ID); err != nil {
		return TaskRef{}, err
	}
	if err = tx.Commit(r.Context()); err != nil {
		return TaskRef{}, err
	}
	return TaskRef{SessionID: util.UUIDToString(cs.ID), AgentID: util.UUIDToString(agent.ID)}, nil
}

func (p *PlatformHost) StartOperation(r *http.Request, a Actor, op Operation, prompt string) (TaskRef, error) {
	if _, err := p.runtime(r.Context(), a, op.Selection); err != nil {
		return TaskRef{}, err
	}
	id, _ := parseID(op.SessionID)
	session, err := p.Queries.GetChatSession(r.Context(), id)
	if err != nil {
		return TaskRef{}, err
	}
	agent, err := p.Queries.GetAgent(r.Context(), session.AgentID)
	if err != nil {
		return TaskRef{}, err
	}
	u, _ := parseID(a.UserID)
	if agent.Kind != "system" && (p.CanInvoke == nil || !p.CanInvoke(r.Context(), agent, a.UserID, op.WorkspaceID)) {
		return TaskRef{}, problem(403, "helper_not_available")
	}
	result, err := p.Tasks.SendDirectChatMessage(r.Context(), session, agent, u, prompt, nil, "user", u)
	if err != nil {
		return TaskRef{}, err
	}
	return TaskRef{SessionID: op.SessionID, AgentID: util.UUIDToString(agent.ID), TaskID: util.UUIDToString(result.Task.ID)}, nil
}

func (p *PlatformHost) AuthorizeWorker(ctx context.Context, a Actor, op Operation) error {
	if a.Human || a.UserID != op.OwnerID || a.AgentID != op.Context.ExecutorID || a.WorkspaceID != op.WorkspaceID || (op.TaskID != "" && op.TaskID != a.TaskID) {
		return problem(404, "not_found")
	}
	id, err := parseID(a.TaskID)
	if err != nil {
		return err
	}
	task, err := p.Queries.GetAgentTask(ctx, id)
	if err != nil {
		return problem(404, "not_found")
	}
	if util.UUIDToString(task.ChatSessionID) != op.SessionID || util.UUIDToString(task.AgentID) != op.Context.ExecutorID || util.UUIDToString(task.RuntimeID) != op.Selection.RuntimeID || (task.Status != "running" && task.Status != "dispatched") {
		return problem(403, "operation_task_not_active")
	}
	_, err = p.runtime(ctx, Actor{UserID: op.OwnerID, WorkspaceID: op.WorkspaceID, Human: true}, op.Selection)
	return err
}

func (p *PlatformHost) TaskStatus(ctx context.Context, op Operation) (string, error) {
	if op.TaskID == "" {
		return "", nil
	}
	id, err := parseID(op.TaskID)
	if err != nil {
		return "", err
	}
	task, err := p.Queries.GetAgentTask(ctx, id)
	if err == nil && p.RequireStopReceipt && task.Status == "cancelled" && task.DispatchedAt.Valid && !task.LdapStopAckAt.Valid {
		return "stopping", nil
	}
	if err == nil && (task.Status == "completed" || task.Status == "failed") {
		pending, e := p.Store.hasAdmittedPendingTask(ctx, op)
		if e != nil {
			return "", e
		}
		if pending {
			return "queued", nil
		}
	}
	return task.Status, err
}
func (p *PlatformHost) Cancel(ctx context.Context, a Actor, op Operation) error {
	if op.OwnerID != a.UserID || op.WorkspaceID != a.WorkspaceID {
		return problem(404, "not_found")
	}
	tx, err := p.Store.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := p.Queries.WithTx(tx)
	locked, err := q.SeeyonPlazaConversationLockOwned(ctx, db.SeeyonPlazaConversationLockOwnedParams{OperationID: op.ID, OwnerID: a.UserID, WorkspaceID: a.WorkspaceID})
	if err != nil {
		return translateStoreError(err)
	}
	var current Operation
	if err = json.Unmarshal(locked.Data, &current); err != nil {
		return err
	}
	state := locked.State
	current.State = state
	if current.Attempt != op.Attempt {
		return problem(409, "operation_state_changed")
	}
	if state == "completed" || state == "published" {
		return problem(409, "operation_finished")
	}
	if current.TaskID != "" && p.Tasks == nil {
		return problem(503, "conversation_unavailable")
	}
	if validID(current.SessionID) {
		ids, e := q.SeeyonPlazaHostPendingTasks(ctx, db.SeeyonPlazaHostPendingTasksParams{SessionID: current.SessionID, ExecutorID: current.Context.ExecutorID, OwnerID: a.UserID})
		if e != nil {
			return e
		}
		user, _ := parseID(a.UserID)
		for _, id := range ids {
			task, _ := parseID(id)
			if _, e = p.Tasks.CancelTaskByUser(ctx, task, service.TaskCancellationActor{Type: "member", ID: user}); e != nil {
				return e
			}
		}
	}
	if state != "failed" && state != "cancelled" {
		current.State = "cancelled"
		body, _ := json.Marshal(current)
		if err = q.SeeyonPlazaHostCancel(ctx, db.SeeyonPlazaHostCancelParams{OperationID: op.ID, Data: body}); err != nil {
			return err
		}
		if err = recordConversation(ctx, tx, current); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (p *PlatformHost) Register(ctx context.Context, a Actor, op Operation, bundle Package, receipt Receipt) (string, error) {
	if a.UserID != op.OwnerID {
		return "", problem(404, "not_found")
	}
	rt, err := p.runtime(ctx, a, op.Selection)
	if err != nil {
		return "", err
	}
	if rt.DaemonID.String != op.Context.DaemonID {
		return "", problem(409, "runtime_changed")
	}
	tx, err := p.Store.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	q := p.Queries.WithTx(tx)
	locked, err := q.SeeyonPlazaHostLockRegistration(ctx, db.SeeyonPlazaHostLockRegistrationParams{OperationID: op.ID, OwnerID: a.UserID})
	if err != nil {
		return "", translateStoreError(err)
	}
	var saved Operation
	if err = json.Unmarshal(locked.Data, &saved); err != nil {
		return "", err
	}
	state := locked.State
	if state == "completed" {
		return saved.AgentID, nil
	}
	if saved.Attempt != op.Attempt || saved.TaskID != op.TaskID || saved.SessionID != op.SessionID || saved.ReleaseID != op.ReleaseID {
		return "", problem(409, "operation_attempt_changed")
	}
	if state != "installed" {
		return "", problem(409, "installation_receipt_required")
	}
	w, _ := parseID(op.WorkspaceID)
	u, _ := parseID(a.UserID)
	if _, err = q.LockWorkspaceForChatSessionCreate(ctx, w); err != nil {
		return "", translateStoreError(err)
	}
	starters := []byte(`[]`)
	if len(bundle.Agent.ConversationStarters) > 0 {
		starters, _ = json.Marshal(bundle.Agent.ConversationStarters)
	}
	var created db.Agent
	if saved.Selection.TargetAgentID != "" {
		previous, loadErr := p.Store.Operation(ctx, saved.Context.PreviousOperationID)
		if loadErr != nil {
			return "", loadErr
		}
		saved.Selection.ProjectID = previous.Selection.ProjectID
		created, err = p.updateInstalledAgent(ctx, tx, saved, bundle, starters)
	} else {
		params := db.CreateAgentParams{ReservedID: memoryUUID(memoryInstallationAgentID(saved)), WorkspaceID: w, Name: saved.Selection.Name, Description: bundle.Agent.Description, Instructions: InstalledInstructions(saved, bundle), RuntimeMode: rt.RuntimeMode, RuntimeID: rt.ID, OwnerID: u, Visibility: "private", PermissionMode: "private", IsGlobal: pgtype.Bool{Bool: false, Valid: true}, MaxConcurrentTasks: 1, RuntimeConfig: []byte(`{}`), Model: pgtype.Text{String: op.Selection.Model, Valid: op.Selection.Model != ""}, ConversationStarters: starters}
		if err = p.AgentSecrets.InitInstalledAgent(&params); err != nil {
			return "", err
		}
		created, err = q.CreateAgent(ctx, params)
	}
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return "", problem(409, "agent_name_conflict")
		}
		return "", err
	}
	id := util.UUIDToString(created.ID)
	created, saved.Context.InstalledSkills, err = p.installPlatformCapabilities(ctx, q, saved, bundle, created, receipt.ResolvedRoot)
	if err != nil {
		return "", err
	}
	if saved.Selection.TargetAgentID != "" {
		err = q.SeeyonPlazaHostUpdateInstallation(ctx, db.SeeyonPlazaHostUpdateInstallationParams{AgentID: id, OperationID: op.ID, ReleaseID: op.ReleaseID, PackageSha256: receipt.PackageSHA256})
	} else {
		err = q.SeeyonPlazaHostInstall(ctx, db.SeeyonPlazaHostInstallParams{AgentID: id, OperationID: op.ID, OwnerID: a.UserID, WorkspaceID: op.WorkspaceID, RuntimeID: op.Selection.RuntimeID, DaemonID: op.Context.DaemonID, LocalRoot: receipt.ResolvedRoot, ReleaseID: op.ReleaseID, PackageSha256: receipt.PackageSHA256})
	}
	if err != nil {
		return "", err
	}
	saved.State = "completed"
	saved.AgentID = id
	saved.ErrorCode = ""
	data, err := json.Marshal(saved)
	if err != nil {
		return "", err
	}
	if err = q.SeeyonPlazaHostComplete(ctx, db.SeeyonPlazaHostCompleteParams{OperationID: op.ID, Data: data}); err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	if p.AgentChanged != nil {
		p.AgentChanged(ctx, created, a.UserID, saved.Selection.TargetAgentID != "")
	}
	return id, nil
}

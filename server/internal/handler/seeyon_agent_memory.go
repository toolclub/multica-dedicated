package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

var (
	errTeamMemoryTimeout      = errors.New("team memory authorization timed out")
	errExtractionRouteTimeout = errors.New("memory extraction route timed out")
)

var legacyMemoryInstructions = regexp.MustCompile("\\n\\nFor this agent's reusable working guidance, read `[^`]+` from the bound workspace\\. Apply only relevant guidance and verify it against the current task; preserve the workspace's shared rules\\.")

// A batch may contain many large memory bundles. Reserve room below the
// daemon's 64 MiB WS frame ceiling for the ordinary task payload and envelope.
func reserveSeeyonMemoryClaim(resp AgentTaskResponse, used *int) bool {
	if resp.SeeyonMemory == nil {
		return true
	}
	raw, err := json.Marshal(resp.SeeyonMemory)
	if err != nil || *used+len(raw) > 24*1024*1024 {
		return false
	}
	*used += len(raw)
	return true
}

// Optional memory work shares the batch deadline with mandatory delivery
// checks. Keep time for those checks even for the last task in a batch.
func memoryBudget(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline)/2)
	}
	return context.WithTimeout(ctx, limit)
}

// A fresh claim must not inherit an unverified native session, workdir,
// compact prompt, or any of the hints computed against that session.
func dropClaimMemory(resp *AgentTaskResponse) {
	resp.SeeyonMemory, resp.SeeyonMemoryPrior = nil, nil
	resp.privateMemoryRecipient, resp.teamMemoryOwner = false, ""
	if resp.PriorSessionID != "" || resp.PriorWorkDir != "" {
		resp.PriorSessionResumeUnavailable = true
	}
	resp.PriorSessionID, resp.PriorWorkDir = "", ""
	resp.ChatResumeMessage = nil
	resp.IssueStateDeltaKnown, resp.IssueChangedFields = false, nil
	resp.NewCommentsDeltaKnown, resp.NewCommentCount, resp.NewCommentsSince = false, 0, ""
	if resp.Agent != nil {
		resp.Agent.Instructions = legacyMemoryInstructions.ReplaceAllString(resp.Agent.Instructions, "")
	}
}

func (h *Handler) prepareClaimMemory(ctx context.Context, request *http.Request, task *db.AgentTaskQueue, runtime db.AgentRuntime, agent db.Agent, resp *AgentTaskResponse) error {
	probe, cancel := memoryBudget(ctx, 1500*time.Millisecond)
	defer cancel()
	err := h.applySeeyonMemory(probe, request, task, runtime, agent, resp)
	if err == nil || ctx.Err() != nil || !errors.Is(probe.Err(), context.DeadlineExceeded) {
		return err
	}
	// Never turn a permanent policy rejection or an unverified legacy
	// installation into permission to run stale managed instructions.
	var problem *plaza.APIError
	if errors.As(err, &problem) || !runtimeHasCapability(runtime.Metadata, "seeyon-agent-memory-v2") || !requestHasClientCapability(request, "seeyon-agent-memory-v2") {
		return err
	}
	dropClaimMemory(resp)
	slog.Warn("task claim: memory budget expired; starting fresh without memory", "task_id", uuidToString(task.ID))
	return nil
}

func (h *Handler) applySeeyonMemory(ctx context.Context, request *http.Request, task *db.AgentTaskQueue, runtime db.AgentRuntime, agent db.Agent, resp *AgentTaskResponse) error {
	if h.SeeyonAgentStore == nil || resp.Agent == nil || agent.Kind != "user" {
		return nil
	}
	includePrivate := privateMemoryDestination(task, runtime, agent, resp.WorkspaceID)
	indexedExperiences := runtimeHasCapability(runtime.Metadata, agentmemory.IndexedExperiencesCapability) && requestHasClientCapability(request, agentmemory.IndexedExperiencesCapability)
	privateFiles := runtimeHasCapability(runtime.Metadata, agentmemory.PrivateTaskFilesCapability) && requestHasClientCapability(request, agentmemory.PrivateTaskFilesCapability)
	teamViewer := ""
	if indexedExperiences && privateFiles && task.OriginatorUserID.Valid && agent.OwnerID.Valid &&
		agent.PermissionMode == "public_to" && task.OriginatorUserID != agent.OwnerID && runtime.OwnerID == agent.OwnerID && uuidToString(agent.WorkspaceID) == resp.WorkspaceID {
		teamViewer = uuidToString(task.OriginatorUserID)
		if resp.PriorSessionID != "" || resp.PriorWorkDir != "" {
			allowed, err := plaza.CanReceiveTeamExperience(ctx, h.Queries, teamScope(task, agent), resp.ProjectID)
			if err != nil {
				return err
			}
			if allowed {
				resp.teamMemoryOwner = uuidToString(agent.OwnerID)
			} else {
				teamViewer = ""
			}
		}
	}
	memoryViewer := teamViewer
	if includePrivate {
		memoryViewer = uuidToString(task.OriginatorUserID)
	}
	// The current owner may have inherited an Agent from a previous owner.
	// Check both continuation pointers even when today's destination is private.
	if err := h.isolateMemoryContinuation(ctx, agent, resp, teamViewer, includePrivate); err != nil {
		return err
	}

	if uuidToString(agent.WorkspaceID) != resp.WorkspaceID {
		return nil
	}
	changed, err := h.SeeyonAgentStore.MemoryContinuationProjectChanged(ctx, resp.WorkspaceID, uuidToString(agent.ID), resp.ProjectID, resp.PriorSessionID, resp.PriorWorkDir)
	if err != nil {
		return err
	}
	if changed {
		resp.PriorSessionID = ""
		resp.PriorWorkDir = ""
		resp.PriorSessionResumeUnavailable = true
	}
	resp.privateMemoryRecipient = includePrivate && (resp.PriorSessionID != "" || resp.PriorWorkDir != "")
	taskType := "issue"
	switch {
	case task.DocID.Valid:
		taskType = "doc"
	case task.ChatSessionID.Valid:
		taskType = "chat"
	}
	// Agents without managed memory retain their ordinary compatibility path.
	// Managed memory must not silently fall back to an obsolete installed package.
	if !runtimeHasCapability(runtime.Metadata, "seeyon-agent-memory-v2") || !requestHasClientCapability(request, "seeyon-agent-memory-v2") {
		required, err := h.SeeyonAgentStore.MemoryRuntimeRequired(ctx, resp.WorkspaceID, uuidToString(agent.ID), plaza.LegacyMemoryClaim{
			TaskID: uuidToString(task.ID), ProjectID: resp.ProjectID, TaskType: taskType, IncludePrivate: includePrivate,
			PriorSession: resp.PriorSessionID, PriorWorkdir: resp.PriorWorkDir,
		})
		if err != nil {
			return err
		}
		if required {
			return &plaza.APIError{Status: http.StatusConflict, Code: "memory_runtime_upgrade_required"}
		}
		return nil
	}
	root := ""
	for _, resource := range resp.ProjectResources {
		if resource.ID == uuidToString(agent.ID) && resource.ResourceType == "local_directory" {
			var ref struct {
				LocalPath string `json:"local_path"`
				DaemonID  string `json:"daemon_id"`
			}
			if err := json.Unmarshal(resource.ResourceRef, &ref); err != nil {
				return err
			}
			if ref.DaemonID == runtime.DaemonID.String {
				root = ref.LocalPath
			}
		}
	}
	prompt := strings.Join([]string{resp.ChatMessage, resp.TriggerCommentContent, resp.QuickCreatePrompt}, "\n")
	contextText := []string{resp.TitleHint, resp.SeeyonMemoryMatchText, resp.AutopilotDescription}
	if task.DocID.Valid {
		// Only the discussion's own text drives recall. The document body stays out.
		prompt = resp.DocCommentContent
		contextText = []string{resp.DocTitle, resp.DocThreadQuote}
	}
	bundle, err := h.SeeyonAgentStore.MemoryDelivery(ctx, resp.WorkspaceID, uuidToString(agent.ID), uuidToString(agent.OwnerID), memoryViewer, uuidToString(task.ID), resp.ProjectID, taskType, prompt, root, indexedExperiences, contextText...)
	if err != nil || bundle == nil {
		return err
	}
	needsLargerLibrary := len(bundle.Entries) > agentmemory.PreviousIndexedEntries && !(runtimeHasCapability(runtime.Metadata, agentmemory.LargeMemoryLibraryCapability) && requestHasClientCapability(request, agentmemory.LargeMemoryLibraryCapability))
	if bundle.IndexedExperiences && !indexedExperiences || needsLargerLibrary {
		return &plaza.APIError{Status: http.StatusConflict, Code: "memory_runtime_upgrade_required"}
	}
	if bundle.HasPrivateEntries() {
		if requiresPrivateTaskFiles(resp, runtime, bundle.Root) && !privateFiles {
			return &plaza.APIError{Status: http.StatusConflict, Code: "memory_runtime_upgrade_required"}
		}
		if includePrivate {
			resp.privateMemoryRecipient = true
		} else {
			resp.teamMemoryOwner = uuidToString(agent.OwnerID)
		}
	}
	resp.SeeyonMemory = bundle
	if resp.PriorSessionID != "" && !resp.PriorSessionResumeUnavailable {
		prior, priorErr := h.SeeyonAgentStore.PriorSessionMemoryDelivery(ctx, resp.WorkspaceID, uuidToString(agent.ID), uuidToString(task.ID), resp.PriorSessionID)
		if priorErr != nil {
			slog.Warn("agent memory prior delivery lookup failed; falling back to full turn context", "task_id", uuidToString(task.ID), "error", priorErr)
		} else {
			resp.SeeyonMemoryPrior = prior
		}
	}
	resp.Agent.Instructions = legacyMemoryInstructions.ReplaceAllString(resp.Agent.Instructions, "")
	return nil
}

func (h *Handler) rejectSeeyonMemoryClaim(ctx context.Context, task *db.AgentTaskQueue, err error) *claimBuildFailure {
	var problem *plaza.APIError
	if errors.As(err, &problem) && problem.Status < 500 {
		detail := "Agent memory configuration needs attention: " + problem.Code
		if problem.Code == "memory_task_project_changed" {
			detail = "The project for this task's memory has changed. Start a new task in the current project to load its rules."
		} else if problem.Code == "memory_source_scope_unconfirmed" {
			detail = "A policy in this saved task has no identifiable project. Start a new task to load applicable guidance."
		}
		return h.failClaimedTaskBeforeLaunch(ctx, task, detail, taskfailure.ReasonEnvironmentPrepareFailed, "error_agent_memory_configuration", problem.Status, "agent memory configuration unavailable")
	}
	// Database/network read failures do not change task identity or consume a
	// model attempt. Release this exact claim for the existing scheduler retry.
	if _, requeueErr := h.TaskService.RequeueTaskAfterClaimFailure(ctx, *task); requeueErr != nil {
		slog.Warn("memory claim retry deferred to stale claim recovery", "task_id", uuidToString(task.ID), "error", requeueErr)
	}
	return &claimBuildFailure{outcome: "error_agent_memory_load", status: http.StatusServiceUnavailable, message: "agent memory is temporarily unavailable; task retained for retry"}
}

func privateMemoryDestination(task *db.AgentTaskQueue, runtime db.AgentRuntime, agent db.Agent, workspace string) bool {
	return agent.OwnerID.Valid && task.OriginatorUserID == agent.OwnerID && runtime.OwnerID == agent.OwnerID &&
		runtime.ID == agent.RuntimeID && runtime.WorkspaceID == agent.WorkspaceID && uuidToString(agent.WorkspaceID) == workspace
}

func (h *Handler) isolateMemoryContinuation(ctx context.Context, agent db.Agent, resp *AgentTaskResponse, teamViewer string, privateRecipient bool) error {
	unsafe := func(session, dir string) (bool, error) {
		return h.SeeyonAgentStore.UnsafeMemoryContinuation(ctx, resp.WorkspaceID, uuidToString(agent.WorkspaceID), uuidToString(agent.ID), uuidToString(agent.OwnerID), session, dir, teamViewer, privateRecipient)
	}
	sessionPrivate, err := unsafe(resp.PriorSessionID, "")
	if err != nil {
		return err
	}
	dirPrivate, err := unsafe("", resp.PriorWorkDir)
	if err != nil {
		return err
	}
	if sessionPrivate || dirPrivate {
		resp.PriorSessionID = ""
		resp.PriorWorkDir = ""
		resp.PriorSessionResumeUnavailable = true
	}
	return nil
}

// Earlier memory-v2 clients materialize into the working directory. A private
// task-managed workdir is safe when subsequent claims also check its history.
func requiresPrivateTaskFiles(resp *AgentTaskResponse, runtime db.AgentRuntime, boundRoot string) bool {
	if boundRoot != "" || resp.Agent.ConfinedWorkdir != "" {
		return true
	}
	if resp.IsLeaderTask {
		return false
	}
	for _, resource := range resp.ProjectResources {
		if resource.ResourceType != "local_directory" {
			continue
		}
		var ref struct {
			DaemonID string `json:"daemon_id"`
			Mode     string `json:"execution_mode"`
		}
		if json.Unmarshal(resource.ResourceRef, &ref) != nil {
			return true
		}
		if strings.TrimSpace(ref.DaemonID) == runtime.DaemonID.String && strings.TrimSpace(ref.Mode) != "worktree" {
			return true
		}
	}
	return false
}

func validMemoryDestination(ctx context.Context, q *db.Queries, task *db.AgentTaskQueue, rt db.AgentRuntime, a db.Agent, resp *AgentTaskResponse) bool {
	if resp.privateMemoryRecipient {
		return privateMemoryDestination(task, rt, a, resp.WorkspaceID)
	}
	if resp.teamMemoryOwner == "" {
		return true
	}
	if resp.teamMemoryOwner != uuidToString(a.OwnerID) || a.OwnerID != rt.OwnerID || rt.ID != a.RuntimeID || a.WorkspaceID != rt.WorkspaceID || uuidToString(a.WorkspaceID) != resp.WorkspaceID {
		return false
	}
	ok, err := plaza.CanReceiveTeamExperience(ctx, q, teamScope(task, a), resp.ProjectID)
	return err == nil && ok
}

func teamScope(task *db.AgentTaskQueue, a db.Agent) db.SeeyonTeamMemoryViewerParams {
	return db.SeeyonTeamMemoryViewerParams{Task: task.ID, Agent: a.ID, Workspace: a.WorkspaceID, Owner: a.OwnerID, Viewer: task.OriginatorUserID}
}

package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ConfigureSeeyonAgents is the only host-construction seam for the extension.
func (h *Handler) ConfigureSeeyonAgents(pool *pgxpool.Pool) {
	store := &plaza.Store{Pool: pool}
	host := &plaza.PlatformHost{AgentSecrets: h.AgentSecrets, Store: store, Queries: h.Queries, Tasks: h.TaskService, RequireStopReceipt: h.LDAP != nil,
		ResolveWorkspace: func(r *http.Request) (string, error) {
			id := r.Header.Get("X-Workspace-ID")
			if strings.TrimSpace(id) == "" && strings.TrimSpace(r.Header.Get("X-Workspace-Slug")) == "" {
				return "", &plaza.APIError{Status: 400, Code: "workspace_required"}
			}
			if id == "" {
				id = h.resolveWorkspaceID(r)
			}
			return id, nil
		},
		CanInvoke: func(ctx context.Context, a db.Agent, user, workspace string) bool {
			return h.canInvokeAgent(ctx, a, "member", user, user, workspace)
		},
		ResolveMCP: h.seeyonPlazaMCP,
		AgentChanged: func(ctx context.Context, a db.Agent, user string, updated bool) {
			h.TaskService.ReconcileAgentStatus(ctx, a.ID)
			if refreshed, err := h.Queries.GetAgent(ctx, a.ID); err == nil {
				a = refreshed
			}
			event := protocol.EventAgentCreated
			if updated {
				event = protocol.EventAgentStatus
			}
			response := h.agentToResponse(a)
			if err := h.attachAgentSkillsFor(ctx, &response, a.ID, skillViewer{}); err != nil {
				slog.Warn("agent plaza skill notification unavailable", "agent_id", uuidToString(a.ID), "error", err)
			}
			h.publish(event, uuidToString(a.WorkspaceID), "member", user, map[string]any{"agent": broadcastAgentResponse(response)})
		},
	}
	h.SeeyonAgentStore = store
	h.SeeyonAgents = &plaza.Service{Store: store, Host: host}
	h.configureSeeyonWorkspaceFiles()
	h.SeeyonAgents.WakeUploadExtractions = func(runtime string) { h.requestDaemonPendingWork(runtime, protocol.PendingWorkKindUploadExtraction) }
	if h.TaskService != nil {
		// seeyon: recognize exact runtime builtin copies during capability export.
		h.SeeyonAgents.RuntimeBuiltins = plaza.RuntimeBuiltinSkills(h.TaskService.AllBuiltinSkills())
	}
	if h.Variables != nil {
		h.SeeyonAgents.Sealer = h.Variables.Box
	}
	bootstrap, err := plaza.EmbeddedBootstrap()
	if err != nil {
		slog.Error("agent plaza bootstrap unavailable", "error", err)
	} else {
		h.SeeyonAgents.Bootstrap = bootstrap
		h.SeeyonAgents.Registry = &plaza.BootstrapRegistry{Pool: pool, Embedded: bootstrap}
		if pool != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			if err := h.SeeyonAgents.Registry.CaptureLegacy(ctx); err != nil {
				slog.Error("agent plaza legacy baseline pin unavailable", "error", err)
			}
			cancel()
		}
	}
}

// applySeeyonWorkspace reuses the existing local_directory wire contract. It
// does not mutate project resources, so two installed agents can bind distinct
// roots on the same project and daemon without changing upstream uniqueness.
func (h *Handler) applySeeyonWorkspace(ctx context.Context, task *db.AgentTaskQueue, runtime db.AgentRuntime, a db.Agent, resp *AgentTaskResponse) error {
	if h.SeeyonAgentStore == nil {
		return nil
	}
	d, err := h.SeeyonAgentStore.ResolveDispatch(ctx, uuidToString(task.ID), uuidToString(task.ChatSessionID), uuidToString(a.ID), uuidToString(runtime.ID), runtime.DaemonID.String, uuidToString(a.OwnerID), uuidToString(task.OriginatorUserID))
	if err != nil {
		return err
	}
	if d.OperationID != "" {
		if d.ResponseOnly {
			resp.Agent.Instructions += "\n\nThis operation is closed for execution. Answer the owner's follow-up about the existing results and diagnostics only. The verified operation record below takes precedence over an earlier chat task's Stopped/failed text. Use these facts directly for status questions; do not search the filesystem or run the CLI to infer completion. Do not run assembly, publication, installation, credential or worker actions. Further execution requires the explicit retry or new-operation control in Agent Plaza.\n" + d.OperationSummary
		}
		// Assembly has an explicit destination and must not run in a selected
		// helper's normal project root. New roots need not exist yet.
		filtered := resp.ProjectResources[:0]
		for _, resource := range resp.ProjectResources {
			if resource.ResourceType != "local_directory" {
				filtered = append(filtered, resource)
			}
		}
		resp.ProjectResources = filtered
		if d.FullAccess {
			args, err := plaza.AssemblyArgs(runtime.Provider, resp.Agent.CustomArgs)
			if err != nil {
				return err
			}
			resp.Agent.CustomArgs = args
			resp.Agent.Instructions += "\n\nThis workspace assembly was explicitly authorized with full access on this runtime. Use the platform worker for filesystem, dependency installation and Git operations. Do not weaken enterprise policy or report blocked actions as successful."
		}
		if d.LocalRoot == "" {
			return nil
		}
	}
	if d.LocalRoot == "" {
		return applySeeyonBoundWorkdir(a, runtime, resp)
	}
	if d.ProjectID != "" && resp.ProjectID == "" && resp.WorkspaceID == d.WorkspaceID {
		projectContext, err := h.resolveClaimProjectContext(ctx, parseUUID(d.ProjectID), parseUUID(d.WorkspaceID))
		if err != nil {
			return err
		}
		projectContext.applyTo(resp)
	}
	filtered := make([]ProjectResourceData, 0, len(resp.ProjectResources)+1)
	for _, resource := range resp.ProjectResources {
		if resource.ResourceType == "local_directory" {
			var ref struct {
				DaemonID string `json:"daemon_id"`
			}
			if json.Unmarshal(resource.ResourceRef, &ref) != nil {
				return &plaza.APIError{Status: 409, Code: "invalid_project_directory"}
			}
			if ref.DaemonID == d.DaemonID {
				continue
			}
		}
		filtered = append(filtered, resource)
	}
	ref, _ := json.Marshal(map[string]string{"local_path": d.LocalRoot, "daemon_id": d.DaemonID, "execution_mode": "in_place"})
	resp.ProjectResources = append(filtered, ProjectResourceData{ID: uuidToString(a.ID), ResourceType: "local_directory", ResourceRef: ref, Label: "Agent Workspace"})
	resp.Agent.Instructions += plaza.BindingInstructions(d.LocalRoot)
	return nil
}

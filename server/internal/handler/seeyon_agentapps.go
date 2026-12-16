package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/seeyon/agentapps"
	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (h *Handler) ConfigureSeeyonAgentApps(pool *pgxpool.Pool) {
	h.AgentAppCommands = agentapps.NewCommandQueue()
	h.SeeyonAgentApps = agentapps.NewService(&agentAppHost{handler: h}, &agentapps.Store{Pool: pool})
	h.SeeyonAgentApps.Registry = appcatalog.DefaultRegistry()
	// Native Figma currently accepts the tested loopback redirect. Other hosts
	// keep the native redirect and use the explicit manual callback UI.
	if parsed, err := url.Parse(h.cfg.PublicURL); err == nil && parsed.Scheme == "http" && (parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "localhost" || parsed.Hostname() == "::1") && (parsed.Path == "" || parsed.Path == "/") && parsed.RawQuery == "" && parsed.User == nil && parsed.Fragment == "" {
		h.SeeyonAgentApps.CallbackBaseURL = strings.TrimRight(h.cfg.PublicURL, "/")
	}
	resources := &agentapps.ResourceBundle{Registry: h.SeeyonAgentApps.Registry}
	h.SeeyonAgentApps.SkillsLoader = resources.Load
}

type agentAppHost struct{ handler *Handler }

func (p *agentAppHost) Agent(ctx context.Context, r *http.Request, id string, write bool) (agentapps.AgentContext, error) {
	h := p.handler
	failure := func(status int, code string) (agentapps.AgentContext, error) {
		return agentapps.AgentContext{}, agentapps.NewError(status, code)
	}
	userID := requestUserID(r)
	if userID == "" {
		return failure(401, "authentication_required")
	}
	workspaceID := h.resolveWorkspaceID(r)
	if _, err := util.ParseUUID(workspaceID); err != nil {
		return failure(400, "workspace_required")
	}
	member, err := h.getWorkspaceMember(ctx, userID, workspaceID)
	if err != nil {
		return failure(404, "agent_not_found")
	}
	agentID, err := util.ParseUUID(id)
	if err != nil {
		return failure(400, "invalid_agent_id")
	}
	a, err := h.Queries.GetAgent(ctx, agentID)
	if err != nil || a.Kind != "user" {
		return failure(404, "agent_not_found")
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	if !h.canAccessPrivateAgent(ctx, a, actorType, actorID, workspaceID) {
		return failure(404, "agent_not_found")
	}
	foreign := uuidToString(a.WorkspaceID) != workspaceID
	canEdit := !foreign && actorType == "member" && (uuidToString(a.OwnerID) == userID || roleAllowed(member.Role, "owner", "admin"))
	if write && !canEdit {
		return failure(403, "read_only")
	}
	result := agentapps.AgentContext{AgentID: uuidToString(a.ID), WorkspaceID: uuidToString(a.WorkspaceID), UserID: userID, OwnerID: uuidToString(a.OwnerID), Archived: a.ArchivedAt.Valid, CanEdit: canEdit, Foreign: foreign}
	if !a.RuntimeID.Valid {
		return result, nil
	}
	rt, err := h.Queries.GetAgentRuntime(ctx, a.RuntimeID)
	if err != nil {
		return result, nil
	}
	result.RuntimeID = uuidToString(rt.ID)
	result.DaemonID = rt.DaemonID.String
	result.Provider = rt.Provider
	result.RuntimeGeneration = fmt.Sprintf("%x", sha256.Sum256([]byte(result.RuntimeID+"|"+result.DaemonID+"|"+rt.Provider+"|"+uuidToString(rt.ProfileID))))
	result.RuntimeOnline = rt.Status == "online" && rt.LastSeenAt.Valid && time.Since(rt.LastSeenAt.Time) < 2*time.Minute
	result.NativeConnectorSupported = rt.RuntimeMode == "local" && runtimeHasCapability(rt.Metadata, protocol.DaemonCapabilityAgentAppConnectorsV1)
	result.ConnectorSelectionSupported = result.NativeConnectorSupported && runtimeHasCapability(rt.Metadata, protocol.DaemonCapabilityAgentAppConnectorSelectionV1)
	result.RuntimeSupported = result.NativeConnectorSupported || rt.RuntimeMode == "local" && !rt.ProfileID.Valid && rt.Provider == "codex" && runtimeHasCapability(rt.Metadata, protocol.DaemonCapabilityAgentAppsV2)
	if !result.NativeConnectorSupported {
		result.UnsupportedReason = "native_runtime_unavailable"
		if rt.Provider == "codex" && !runtimeHasCapability(rt.Metadata, protocol.DaemonCapabilityAgentAppsV2) {
			result.UnsupportedReason = "daemon_update_required"
		}
	}
	result.ApplicationSupport = map[string]bool{}
	registry := h.SeeyonAgentApps.Registry
	if registry == nil {
		registry = appcatalog.DefaultRegistry()
	}
	for _, d := range registry.List() {
		result.ApplicationSupport[d.ID] = agentAppRuntimeSupports(rt.Metadata, d)
	}
	return result, nil
}

func (p *agentAppHost) Command(ctx context.Context, a agentapps.AgentContext, command protocol.AgentAppCommand) (protocol.AgentAppResult, error) {
	h := p.handler
	runtimeID, err := util.ParseUUID(command.RuntimeID)
	if err != nil {
		return protocol.AgentAppResult{}, agentapps.NewError(400, "invalid_runtime_id")
	}
	rt, err := h.Queries.GetAgentRuntime(ctx, runtimeID)
	userID, parseErr := util.ParseUUID(a.UserID)
	if err != nil || parseErr != nil || !service.RuntimeAllowsUser(rt, userID) || rt.DaemonID.String != a.DaemonID || uuidToString(rt.ID) != a.RuntimeID || command.RuntimeID != a.RuntimeID || command.Provider != a.Provider || rt.Provider != command.Provider {
		return protocol.AgentAppResult{}, agentapps.NewError(403, "runtime_access_denied")
	}
	registry := h.SeeyonAgentApps.Registry
	if registry == nil {
		registry = appcatalog.DefaultRegistry()
	}
	definition, known := registry.Lookup(command.PluginID)
	if !known || !agentAppRuntimeSupports(rt.Metadata, definition) {
		return protocol.AgentAppResult{}, agentapps.NewError(409, "daemon_update_required")
	}
	authorizer := command.AuthorizationProvider
	if authorizer == "" {
		authorizer = command.Provider
	}
	capability := protocol.AgentAppCapability(authorizer)
	if command.Action == "select_authorizer" {
		capability = protocol.DaemonCapabilityAgentAppConnectorSelectionV1
	} else if authorizer == "codex" {
		if command.Provider != "codex" || rt.ProfileID.Valid || command.AuthorizationRuntimeID != "" && command.AuthorizationRuntimeID != command.RuntimeID {
			return protocol.AgentAppResult{}, agentapps.NewError(409, "app_runtime_unsupported")
		}
	}
	if rt.RuntimeMode != "local" || !runtimeHasCapability(rt.Metadata, capability) {
		return protocol.AgentAppResult{}, agentapps.NewError(409, "daemon_update_required")
	}
	return h.AgentAppCommands.Submit(ctx, a.DaemonID, command, func() { h.requestDaemonPendingWork(command.RuntimeID, "agent_apps") })
}

func (h *Handler) ReportAgentAppCommand(w http.ResponseWriter, r *http.Request) {
	if h.AgentAppCommands == nil {
		writeError(w, 503, "agent apps unavailable")
		return
	}
	id := chi.URLParam(r, "requestId")
	runtimeID, daemonID, exists := h.AgentAppCommands.Scope(id)
	if !exists {
		writeError(w, 410, "command expired")
		return
	}
	rt, ok := h.requireDaemonRuntimeAccess(w, r, runtimeID)
	if !ok {
		return
	}
	if rt.DaemonID.String != daemonID {
		writeError(w, 404, "runtime not found")
		return
	}
	var report protocol.AgentAppCommandReport
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&report); err != nil {
		writeError(w, 400, "invalid report")
		return
	}
	if !h.AgentAppCommands.Complete(id, runtimeID, daemonID, report.Result) {
		writeError(w, 409, "command changed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// seeyon: adapt authenticated task/runtime metadata to the application planner.
func (h *Handler) applySeeyonAgentApps(ctx context.Context, r *http.Request, taskWorkspaceID, aID, sourceWorkspaceID, runtimeID, daemonID, provider, ownerID string, resp *AgentTaskResponse) error {
	if h.SeeyonAgentApps == nil || resp.Agent == nil {
		return nil
	}
	runtimeUUID, err := util.ParseUUID(runtimeID)
	if err != nil {
		return err
	}
	rt, err := h.Queries.GetAgentRuntime(ctx, runtimeUUID)
	if err != nil {
		return err
	}
	var names []string
	for _, skill := range resp.Agent.Skills {
		names = append(names, skill.Name)
	}
	for _, skill := range resp.Agent.SkillRefs {
		names = append(names, skill.Name)
	}
	registry := h.SeeyonAgentApps.Registry
	if registry == nil {
		registry = appcatalog.DefaultRegistry()
	}
	planned, err := h.SeeyonAgentApps.PrepareTaskApplications(ctx, agentapps.TaskEnvironment{
		TaskWorkspace: taskWorkspaceID, SourceWorkspace: sourceWorkspaceID, AgentID: aID, RuntimeID: runtimeID, DaemonID: daemonID, Provider: provider, OwnerID: ownerID,
		Local: rt.RuntimeMode == "local", RuntimeMatches: rt.DaemonID.String == daemonID && rt.Provider == provider, CustomProfile: rt.ProfileID.Valid, ExistingSkillNames: names,
		SupportsApplication: func(id string) bool {
			d, ok := registry.Lookup(id)
			return ok && agentAppRuntimeSupports(rt.Metadata, d) && (requestHasClientCapability(r, appcatalog.DefinitionCapability(d)) || d.LegacyConnectorSupport && !requestHasClientCapability(r, appcatalog.CapabilityCatalog))
		},
		HasConnectorCapability: func(authorizer string) bool {
			capability := protocol.AgentAppCapability(authorizer)
			return runtimeHasCapability(rt.Metadata, capability) && requestHasClientCapability(r, capability)
		},
	})
	if err != nil {
		return err
	}
	resp.AgentAppWarnings = planned.Warnings
	resp.AgentAppInstructions = planned.AppInstructions
	if !requestHasClientCapability(r, protocol.DaemonCapabilityAgentAppContextV1) {
		// Installed clients without structured context still receive the original brief.
		resp.Agent.Instructions += planned.Instructions
		for _, binding := range planned.Bindings {
			resp.Agent.Instructions += "\n\n" + planned.AppInstructions[binding.PluginID]
		}
	}
	resp.AgentAppBindings = append(resp.AgentAppBindings, planned.Bindings...)
	for _, entry := range planned.Skills {
		skill := entry.Skill
		mapped := service.AgentSkillData{Source: "agentapp/" + entry.AppID, Name: skill.Name, Description: skill.Description, Content: skill.Content}
		for _, file := range skill.Files {
			mapped.Files = append(mapped.Files, service.AgentSkillFileData{Path: file.Path, Content: file.Content})
		}
		resp.Agent.Skills = append(resp.Agent.Skills, mapped)
	}
	return nil
}

func agentAppRuntimeSupports(metadata json.RawMessage, definition appcatalog.Definition) bool {
	if runtimeHasCapability(metadata, appcatalog.DefinitionCapability(definition)) {
		return true
	}
	return definition.LegacyConnectorSupport && !runtimeHasCapability(metadata, appcatalog.CapabilityCatalog)
}

func (h *Handler) popSeeyonAgentAppCommands(ctx context.Context, runtimeID string, ack *protocol.DaemonHeartbeatAckPayload) {
	if h.AgentAppCommands == nil || !h.AgentAppCommands.HasPending(runtimeID) {
		return
	}
	id, err := util.ParseUUID(runtimeID)
	if err != nil {
		return
	}
	rt, err := h.Queries.GetAgentRuntime(ctx, id)
	if err != nil {
		return
	}
	if !runtimeHasCapability(rt.Metadata, protocol.DaemonCapabilityAgentAppsV2) && !runtimeHasCapability(rt.Metadata, protocol.DaemonCapabilityAgentAppConnectorsV1) {
		return
	}
	// A daemon can be replaced while a command is waiting. A V2-only client
	// must not interpret managed authorization references as direct Codex.
	ack.PendingAgentAppCommands = h.AgentAppCommands.Pop(runtimeID, rt.DaemonID.String, func(command protocol.AgentAppCommand) bool {
		if command.Action == "select_authorizer" {
			return runtimeHasCapability(rt.Metadata, protocol.DaemonCapabilityAgentAppConnectorSelectionV1)
		}
		authorizer := command.AuthorizationProvider
		if authorizer == "" {
			authorizer = command.Provider
		}
		return runtimeHasCapability(rt.Metadata, protocol.AgentAppCapability(authorizer))
	})
}

func (h *Handler) validateSeeyonAgentAppsStart(ctx context.Context, taskID string, bindings []protocol.AgentAppTaskBinding) error {
	if h.SeeyonAgentApps == nil || len(bindings) == 0 {
		return nil
	}
	id, err := util.ParseUUID(taskID)
	if err != nil {
		return err
	}
	task, err := h.Queries.GetAgentTask(ctx, id)
	if err != nil {
		return err
	}
	a, err := h.Queries.GetAgent(ctx, task.AgentID)
	if err != nil {
		return err
	}
	rt, err := h.Queries.GetAgentRuntime(ctx, task.RuntimeID)
	if err != nil {
		return err
	}
	for _, binding := range bindings {
		authorizer := binding.AuthorizationProvider
		if authorizer == "" {
			authorizer = binding.Provider
		}
		capability := protocol.AgentAppCapability(authorizer)
		if authorizer == "codex" {
			if rt.Provider != "codex" || rt.ProfileID.Valid {
				return agentapps.NewError(409, "app_runtime_unsupported")
			}
		}
		if rt.RuntimeMode != "local" || !runtimeHasCapability(rt.Metadata, capability) {
			return agentapps.NewError(409, "daemon_update_required")
		}
	}
	if len(bindings) > 0 && uuidToString(a.WorkspaceID) != uuidToString(task.WorkspaceID) {
		return agentapps.NewError(409, "shared_app_authorization_required")
	}
	if len(bindings) > 0 && (a.RuntimeID != task.RuntimeID || a.ArchivedAt.Valid) {
		return agentapps.NewError(409, "app_runtime_changed")
	}
	expected := make([]agentapps.TaskBinding, 0, len(bindings))
	for _, b := range bindings {
		expected = append(expected, agentapps.TaskBinding{AuthorizationProvider: b.AuthorizationProvider, AuthorizationRuntimeID: b.AuthorizationRuntimeID, GrantID: b.GrantID, AppID: b.PluginID, AgentID: b.AgentID, AccountID: b.AccountID, RuntimeID: b.RuntimeID, DaemonID: rt.DaemonID.String, Provider: b.Provider, EnabledTools: b.EnabledTools, Revision: b.Revision})
	}
	return h.SeeyonAgentApps.ValidateTaskBindings(ctx, uuidToString(a.WorkspaceID), uuidToString(a.ID), uuidToString(rt.ID), rt.DaemonID.String, rt.Provider, expected, uuidToString(a.OwnerID))
}

func (p *agentAppHost) ValidateTarget(ctx context.Context, expected agentapps.AgentContext) error {
	fail := func() error { return agentapps.NewError(409, "runtime_changed") }
	agentID, err := util.ParseUUID(expected.AgentID)
	if err != nil {
		return fail()
	}
	a, err := p.handler.Queries.GetAgent(ctx, agentID)
	if err != nil || a.ArchivedAt.Valid || uuidToString(a.WorkspaceID) != expected.WorkspaceID || uuidToString(a.RuntimeID) != expected.RuntimeID || uuidToString(a.OwnerID) != expected.OwnerID {
		return fail()
	}
	member, err := p.handler.getWorkspaceMember(ctx, expected.UserID, expected.WorkspaceID)
	if err != nil || (!roleAllowed(member.Role, "owner", "admin") && uuidToString(a.OwnerID) != expected.UserID) {
		return fail()
	}
	rt, err := p.handler.Queries.GetAgentRuntime(ctx, a.RuntimeID)
	if err != nil || rt.DaemonID.String != expected.DaemonID || rt.Provider != expected.Provider || rt.RuntimeMode != "local" {
		return fail()
	}
	user, err := util.ParseUUID(expected.UserID)
	if err != nil || !service.RuntimeAllowsUser(rt, user) {
		return fail()
	}
	generation := fmt.Sprintf("%x", sha256.Sum256([]byte(uuidToString(rt.ID)+"|"+rt.DaemonID.String+"|"+rt.Provider+"|"+uuidToString(rt.ProfileID))))
	if generation != expected.RuntimeGeneration {
		return fail()
	}
	return nil
}

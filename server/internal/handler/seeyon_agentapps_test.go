package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/agentapps"
	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func agentAppsHandlerFixture(t *testing.T) (*Handler, *testutil.Fixture, string, string, string) {
	t.Helper()
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	h := *testHandler
	h.ConfigureSeeyonAgentApps(testPool)
	h.SeeyonAgentApps.SkillsLoader = func(context.Context, string) ([]agentapps.Skill, error) { return []agentapps.Skill{}, nil }
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	daemon := uuid.NewString()
	runtime := f.Runtime(t, "Figma Runtime", testutil.Cols{"runtime_mode": "local", "provider": "codex", "daemon_id": daemon, "metadata": testutil.Raw(`'{"capabilities":["seeyon-agent-apps-v2"]}'::jsonb`)})
	agent := f.Agent(t, "Figma Agent", runtime, testutil.Cols{"runtime_mode": "local"})
	t.Cleanup(func() { _ = (&agentapps.Store{Pool: testPool}).CleanupAgent(context.Background(), agent) })
	return &h, f, agent, runtime, daemon
}
func wantAppError(t *testing.T, err error, status int) {
	t.Helper()
	var api *agentapps.APIError
	if !errors.As(err, &api) || api.Status != status {
		t.Fatalf("expected API status %d, got %v", status, err)
	}
}
func TestSeeyonAgentAppsHostPermissionsAndOldDaemon(t *testing.T) {
	h, f, agent, runtime, _ := agentAppsHandlerFixture(t)
	host := agentAppHost{handler: h}
	ctx := context.Background()
	a, err := host.Agent(ctx, newRequest("GET", "/", nil), agent, true)
	if err != nil || !a.RuntimeSupported || !a.CanEdit {
		t.Fatalf("owner context %+v err=%v", a, err)
	}
	member := f.User(t, "Apps Other", "apps-other-"+uuid.NewString()+"@example.test")
	f.Member(t, testWorkspaceID, member, "member")
	_, err = host.Agent(ctx, newRequestAs(member, "GET", "/", nil), agent, false)
	wantAppError(t, err, 404)
	otherWS := f.Workspace(t, "Apps Receiver", "apps-receiver-"+uuid.NewString())
	f.Member(t, otherWS, testUserID, "owner")
	f.Exec(t, "UPDATE agent SET is_global=true WHERE id=$1", agent)
	foreign := newRequest("GET", "/", nil)
	foreign.Header.Set("X-Workspace-ID", otherWS)
	a, err = host.Agent(ctx, foreign, agent, false)
	if err != nil || !a.Foreign || a.CanEdit {
		t.Fatalf("foreign context %+v error=%v", a, err)
	}
	_, err = host.Agent(ctx, foreign, agent, true)
	wantAppError(t, err, 403)
	for _, metadata := range []string{`{}`, `{"capabilities":["seeyon-agent-apps-v1"]}`} {
		f.Exec(t, "UPDATE agent_runtime SET metadata=$2::jsonb WHERE id=$1", runtime, metadata)
		a, err = host.Agent(ctx, newRequest("GET", "/", nil), agent, false)
		if err != nil || a.RuntimeSupported || a.UnsupportedReason != "daemon_update_required" {
			t.Fatalf("old daemon context %+v error=%v", a, err)
		}
	}
}
func TestSeeyonAgentAppsCommandReportRejectsOtherDaemon(t *testing.T) {
	h, _, _, runtime, daemon := agentAppsHandlerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.AgentAppCommands.Submit(ctx, daemon, protocol.AgentAppCommand{RuntimeID: runtime, Provider: "codex", Action: "catalog"}, nil)
		done <- err
	}()
	var envelope protocol.AgentAppCommandEnvelope
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		commands := h.AgentAppCommands.Pop(runtime, daemon, nil)
		if len(commands) > 0 {
			envelope = commands[0]
			break
		}
		time.Sleep(time.Millisecond)
	}
	if envelope.ID == "" {
		t.Fatal("command not queued")
	}
	request := withURLParam(newRequest("POST", "/", protocol.AgentAppCommandReport{Result: protocol.AgentAppResult{Status: "connected"}}), "requestId", envelope.ID)
	forged := request.WithContext(middleware.WithDaemonTokenOwnerID(middleware.WithDaemonContext(request.Context(), testWorkspaceID, "other-daemon"), testUserID))
	testutil.Call(t, h.ReportAgentAppCommand, forged).Want(http.StatusNotFound)
	// Wrong identities cannot consume a pending command or prevent its real report.
	valid := request.WithContext(middleware.WithDaemonTokenOwnerID(middleware.WithDaemonContext(request.Context(), testWorkspaceID, daemon), testUserID))
	testutil.Call(t, h.ReportAgentAppCommand, valid).Want(http.StatusOK)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
func TestSeeyonAgentAppsClaimStartRechecksToolAndRuntime(t *testing.T) {
	h, f, agent, runtime, daemon := agentAppsHandlerFixture(t)
	ctx := context.Background()
	b := agentapps.Binding{WorkspaceID: testWorkspaceID, AgentID: agent, AppID: "figma", Enabled: true, SelectedAccountID: "account", Accounts: []agentapps.Account{{OwnerID: testUserID, ID: "account", Label: "design", GrantID: uuid.NewString(), RuntimeID: runtime, DaemonID: daemon, Provider: "codex", Status: "connected", Tools: []agentapps.Tool{{Name: "whoami"}}}}}
	store := &agentapps.Store{Pool: testPool}
	if err := store.Save(ctx, b, 0); err != nil {
		t.Fatal(err)
	}
	issue := f.Issue(t, "Figma task")
	task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "workspace_id": testWorkspaceID, "issue_id": issue})
	req := newRequest("POST", "/", nil)
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityAgentAppsV2)
	response := AgentTaskResponse{Agent: &TaskAgentData{}}
	if err := h.applySeeyonAgentApps(ctx, req, testWorkspaceID, agent, testWorkspaceID, runtime, daemon, "codex", testUserID, &response); err != nil {
		t.Fatal(err)
	}
	if len(response.AgentAppBindings) != 1 || response.AgentAppBindings[0].GrantID != b.Accounts[0].GrantID {
		t.Fatal("claim missing binding")
	}
	if err := h.validateSeeyonAgentAppsStart(ctx, task, response.AgentAppBindings); err != nil {
		t.Fatal(err)
	}
	forged := append([]protocol.AgentAppTaskBinding{}, response.AgentAppBindings...)
	forged[0].GrantID = uuid.NewString()
	if err := h.validateSeeyonAgentAppsStart(ctx, task, forged); err == nil {
		t.Fatal("forged grant identity accepted")
	}
	forged[0].GrantID = response.AgentAppBindings[0].GrantID
	forged[0].EnabledTools = []string{"whoami", "use_figma"}
	if err := h.validateSeeyonAgentAppsStart(ctx, task, forged); err == nil {
		t.Fatal("forged wider tool grant accepted")
	}
	b.EnabledTools = []string{}
	if err := store.Save(ctx, b, 1); err != nil {
		t.Fatal(err)
	}
	if err := h.validateSeeyonAgentAppsStart(ctx, task, response.AgentAppBindings); err == nil {
		t.Fatal("queued stale revision accepted")
	}
	testutil.Call(t, h.StartTask, withURLParam(newRequest("POST", "/", map[string]any{"agent_app_bindings": response.AgentAppBindings}), "taskId", task)).Want(http.StatusConflict)
	f.Exec(t, "UPDATE agent SET runtime_id=NULL WHERE id=$1", agent)
	if err := h.validateSeeyonAgentAppsStart(ctx, task, response.AgentAppBindings); err == nil {
		t.Fatal("runtime switch accepted stale task")
	}
}
func TestSeeyonAgentAppsClaimOmitsForeignAndMissingCapability(t *testing.T) {
	h, _, agent, runtime, daemon := agentAppsHandlerFixture(t)
	ctx := context.Background()
	b := agentapps.Binding{WorkspaceID: testWorkspaceID, AgentID: agent, AppID: "figma", Enabled: true, SelectedAccountID: "account", Accounts: []agentapps.Account{{OwnerID: testUserID, ID: "account", RuntimeID: runtime, DaemonID: daemon, Provider: "codex", Status: "connected", Tools: []agentapps.Tool{{Name: "whoami"}}}}}
	if err := (&agentapps.Store{Pool: testPool}).Save(ctx, b, 0); err != nil {
		t.Fatal(err)
	}
	req := newRequest("POST", "/", nil)
	response := AgentTaskResponse{Agent: &TaskAgentData{}}
	err := h.applySeeyonAgentApps(ctx, req, testWorkspaceID, agent, testWorkspaceID, runtime, daemon, "codex", testUserID, &response)
	if err != nil || len(response.AgentAppBindings) != 0 || !strings.Contains(response.Agent.Instructions, "daemon_update_required") {
		t.Fatalf("missing capability must omit application: %v %+v", err, response)
	}
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityAgentAppsV2)
	err = h.applySeeyonAgentApps(ctx, req, uuid.NewString(), agent, testWorkspaceID, runtime, daemon, "codex", testUserID, &response)
	if err != nil || len(response.AgentAppBindings) != 0 || !strings.Contains(response.Agent.Instructions, "shared_app_authorization_required") {
		t.Fatalf("shared task must continue without application: %v %+v", err, response)
	}
}

func TestSeeyonAgentAppsNativeProviderCapabilities(t *testing.T) {
	for _, provider := range []string{"claude", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			h, f, agent, runtime, daemon := agentAppsHandlerFixture(t)
			ctx := context.Background()
			f.Exec(t, "UPDATE agent_runtime SET provider=$2 WHERE id=$1", runtime, provider)
			host := agentAppHost{handler: h}
			a, err := host.Agent(ctx, newRequest("GET", "/", nil), agent, true)
			if err != nil || a.RuntimeSupported || a.UnsupportedReason != "native_runtime_unavailable" {
				t.Fatalf("old native runtime enabled: %+v err=%v", a, err)
			}
			f.Exec(t, "UPDATE agent_runtime SET metadata=$2::jsonb WHERE id=$1", runtime, `{"capabilities":["seeyon-agent-apps-v2","seeyon-agent-app-connectors-v1"]}`)
			a, err = host.Agent(ctx, newRequest("GET", "/", nil), agent, true)
			if err != nil || !a.RuntimeSupported {
				t.Fatalf("native provider unavailable: %+v err=%v", a, err)
			}
			binding := agentapps.Binding{WorkspaceID: testWorkspaceID, AgentID: agent, AppID: "figma", Enabled: true, SelectedAccountID: "native-account", Accounts: []agentapps.Account{{GrantID: uuid.NewString(), OwnerID: testUserID, ID: "native-account", RuntimeID: runtime, DaemonID: daemon, Provider: provider, Status: "connected", Tools: []agentapps.Tool{{Name: "whoami"}}}}}
			if err := (&agentapps.Store{Pool: testPool}).Save(ctx, binding, 0); err != nil {
				t.Fatal(err)
			}
			request := newRequest("POST", "/", nil)
			request.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityAgentAppsV2)
			response := AgentTaskResponse{Agent: &TaskAgentData{}}
			if err := h.applySeeyonAgentApps(ctx, request, testWorkspaceID, agent, testWorkspaceID, runtime, daemon, provider, testUserID, &response); err != nil || len(response.AgentAppBindings) != 0 {
				t.Fatalf("old client must omit optional application: %v", err)
			}
			response = AgentTaskResponse{Agent: &TaskAgentData{}}
			request.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityAgentAppConnectorsV1)
			if err := h.applySeeyonAgentApps(ctx, request, testWorkspaceID, agent, testWorkspaceID, runtime, daemon, provider, testUserID, &response); err != nil {
				t.Fatal(err)
			}
			if len(response.AgentAppBindings) != 1 || response.AgentAppBindings[0].Provider != provider || response.AgentAppBindings[0].GrantID != binding.Accounts[0].GrantID {
				t.Fatalf("native claim lost identity: %+v", response.AgentAppBindings)
			}
		})
	}
}

func TestSeeyonAgentAppsValidateCustomProfileTarget(t *testing.T) {
	for _, provider := range []string{"claude", "opencode", "codex", "pi"} {
		t.Run(provider, func(t *testing.T) {
			h, f, agent, runtime, _ := agentAppsHandlerFixture(t)
			ctx := context.Background()
			f.Exec(t, "UPDATE agent_runtime SET provider=$2, profile_id=$3, metadata=$4::jsonb WHERE id=$1", runtime, provider, uuid.NewString(), `{"capabilities":["seeyon-agent-apps-v2","seeyon-agent-app-connectors-v1"]}`)
			host := agentAppHost{handler: h}
			a, err := host.Agent(ctx, newRequest("GET", "/", nil), agent, true)
			if err != nil || !a.RuntimeSupported || !a.NativeConnectorSupported {
				t.Fatalf("managed custom profile unavailable: %+v, %v", a, err)
			}
			if err := host.ValidateTarget(ctx, a); err != nil {
				t.Fatalf("unchanged custom profile rejected: %v", err)
			}
			f.Exec(t, "UPDATE agent_runtime SET profile_id=$2 WHERE id=$1", runtime, uuid.NewString())
			wantAppError(t, host.ValidateTarget(ctx, a), http.StatusConflict)
			f.Exec(t, "UPDATE agent_runtime SET profile_id=NULL WHERE id=$1", runtime)
			wantAppError(t, host.ValidateTarget(ctx, a), http.StatusConflict)
		})
	}
}

func TestSeeyonAgentAppsLegacyCodexDoesNotSupportCustomProfile(t *testing.T) {
	h, f, agent, runtime, _ := agentAppsHandlerFixture(t)
	f.Exec(t, "UPDATE agent_runtime SET profile_id=$2 WHERE id=$1", runtime, uuid.NewString())
	host := agentAppHost{handler: h}
	a, err := host.Agent(context.Background(), newRequest("GET", "/", nil), agent, true)
	if err != nil || a.RuntimeSupported || a.NativeConnectorSupported {
		t.Fatalf("legacy Codex enabled a custom profile: %+v, %v", a, err)
	}
}

func TestSeeyonAgentAppSkillCannotOverwriteReferencedWorkspaceSkill(t *testing.T) {
	h, _, agent, runtime, daemon := agentAppsHandlerFixture(t)
	h.SeeyonAgentApps.SkillsLoader = func(context.Context, string) ([]agentapps.Skill, error) {
		return []agentapps.Skill{{Name: "figma-use", Content: "application skill"}}, nil
	}
	binding := agentapps.Binding{WorkspaceID: testWorkspaceID, AgentID: agent, AppID: "figma", Enabled: true, SelectedAccountID: "legacy-account", Accounts: []agentapps.Account{{OwnerID: testUserID, ID: "legacy-account", RuntimeID: runtime, DaemonID: daemon, Provider: "codex", Status: "connected"}}}
	if err := (&agentapps.Store{Pool: testPool}).Save(context.Background(), binding, 0); err != nil {
		t.Fatal(err)
	}
	response := AgentTaskResponse{Agent: &TaskAgentData{SkillRefs: []service.AgentSkillRefData{{Name: "Figma Use", Source: "workspace"}}}}
	request := newRequest("POST", "/", nil)
	request.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityAgentAppsV2)
	if err := h.applySeeyonAgentApps(context.Background(), request, testWorkspaceID, agent, testWorkspaceID, runtime, daemon, "codex", testUserID, &response); err != nil || len(response.AgentAppBindings) != 0 || len(response.Agent.Skills) != 0 || !strings.Contains(response.Agent.Instructions, "app_skill_name_conflict") {
		t.Fatalf("skill conflict should omit app, preserve task skills: %v %+v", err, response)
	}
}

func TestSeeyonAgentAppManagedCommandWaitsForCompatibleDaemon(t *testing.T) {
	h, f, agent, runtime, daemon := agentAppsHandlerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := h.AgentAppCommands.Submit(ctx, daemon, protocol.AgentAppCommand{AgentID: agent, RuntimeID: runtime, Provider: "codex", AuthorizationProvider: "claude", AuthorizationRuntimeID: uuid.NewString(), Action: "catalog"}, func() { close(ready) })
		done <- err
	}()
	<-ready
	var ack protocol.DaemonHeartbeatAckPayload
	h.popSeeyonAgentAppCommands(ctx, runtime, &ack)
	if len(ack.PendingAgentAppCommands) != 0 {
		t.Fatal("direct-only daemon received a managed connector command")
	}
	f.Exec(t, "UPDATE agent_runtime SET metadata=$2::jsonb WHERE id=$1", runtime, `{"capabilities":["seeyon-agent-apps-v2","seeyon-agent-app-connectors-v1"]}`)
	h.popSeeyonAgentAppCommands(ctx, runtime, &ack)
	if len(ack.PendingAgentAppCommands) != 1 || ack.PendingAgentAppCommands[0].Command.AuthorizationProvider != "claude" {
		t.Fatal("compatible daemon did not receive the original managed command")
	}
	if !h.AgentAppCommands.Complete(ack.PendingAgentAppCommands[0].ID, runtime, daemon, protocol.AgentAppResult{Status: "connected"}) {
		t.Fatal("compatible daemon could not report completion")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSeeyonAgentAppNegotiatesApplicationAndResourceRevision(t *testing.T) {
	figma := appcatalog.Figma()
	other := appcatalog.Definition{ID: "future-app", Version: "1", Revision: "abc"}
	metadata := func(caps ...string) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"capabilities": caps})
		return raw
	}
	if !agentAppRuntimeSupports(metadata(protocol.DaemonCapabilityAgentAppConnectorsV1), figma) {
		t.Fatal("known legacy Figma connector lost compatibility")
	}
	if agentAppRuntimeSupports(metadata(protocol.DaemonCapabilityAgentAppConnectorsV1), other) {
		t.Fatal("old daemon accepted unknown app")
	}
	if agentAppRuntimeSupports(metadata(appcatalog.CapabilityCatalog, appcatalog.Capability(figma.ID)), figma) {
		t.Fatal("manifest revision was not negotiated")
	}
	if !agentAppRuntimeSupports(metadata(appcatalog.CapabilityCatalog, appcatalog.DefinitionCapability(other)), other) {
		t.Fatal("supported application rejected")
	}
}

func TestSeeyonAgentAppClaimUsesRequestingDaemonCapabilities(t *testing.T) {
	h, f, agent, runtime, daemon := agentAppsHandlerFixture(t)
	definition := appcatalog.Definition{ID: "future-docs", Version: "1", Revision: "r1", DefaultAuthorizationProvider: "claude"}
	h.SeeyonAgentApps.Registry = appcatalog.NewRegistry(definition)
	capabilities := []string{protocol.DaemonCapabilityAgentAppConnectorsV1, appcatalog.CapabilityCatalog, appcatalog.DefinitionCapability(definition)}
	raw, _ := json.Marshal(map[string]any{"capabilities": capabilities})
	f.Exec(t, "UPDATE agent_runtime SET metadata=$2::jsonb WHERE id=$1", runtime, string(raw))
	b := agentapps.Binding{WorkspaceID: testWorkspaceID, AgentID: agent, AppID: definition.ID, Enabled: true, SelectedAccountID: "account", Accounts: []agentapps.Account{{ID: "account", OwnerID: testUserID, GrantID: uuid.NewString(), RuntimeID: runtime, DaemonID: daemon, Provider: "codex", AuthorizationProvider: "claude", Status: "connected", Tools: []agentapps.Tool{{Name: "read"}}}}}
	if err := (&agentapps.Store{Pool: testPool}).Save(context.Background(), b, 0); err != nil {
		t.Fatal(err)
	}
	request := newRequest("POST", "/", nil)
	request.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityAgentAppConnectorsV1)
	response := AgentTaskResponse{Agent: &TaskAgentData{}}
	if err := h.applySeeyonAgentApps(context.Background(), request, testWorkspaceID, agent, testWorkspaceID, runtime, daemon, "codex", testUserID, &response); err != nil || len(response.AgentAppBindings) != 0 || !strings.Contains(response.Agent.Instructions, "daemon_update_required") {
		t.Fatalf("older process inherited another process's capability: %v %+v", err, response)
	}
	request.Header.Set("X-Client-Capabilities", strings.Join(capabilities, ","))
	response = AgentTaskResponse{Agent: &TaskAgentData{}}
	if err := h.applySeeyonAgentApps(context.Background(), request, testWorkspaceID, agent, testWorkspaceID, runtime, daemon, "codex", testUserID, &response); err != nil || len(response.AgentAppBindings) != 1 {
		t.Fatalf("matching client could not receive tool-only app: %v %+v", err, response)
	}
}

func TestSeeyonAgentAppsClaimSeparatesApplicationContextAndWarnings(t *testing.T) {
	h, _, agent, runtime, daemon := agentAppsHandlerFixture(t)
	binding := agentapps.Binding{WorkspaceID: testWorkspaceID, AgentID: agent, AppID: "figma", Enabled: true, SelectedAccountID: "account", Accounts: []agentapps.Account{{OwnerID: testUserID, ID: "account", RuntimeID: runtime, DaemonID: daemon, Provider: "codex", Status: "connected"}}}
	if err := (&agentapps.Store{Pool: testPool}).Save(context.Background(), binding, 0); err != nil {
		t.Fatal(err)
	}
	req := newRequest("POST", "/", nil)
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityAgentAppsV2+","+protocol.DaemonCapabilityAgentAppContextV1)
	response := AgentTaskResponse{Agent: &TaskAgentData{Instructions: "Persona"}}
	if err := h.applySeeyonAgentApps(context.Background(), req, testWorkspaceID, agent, testWorkspaceID, runtime, daemon, "codex", testUserID, &response); err != nil {
		t.Fatal(err)
	}
	if response.Agent.Instructions != "Persona" || response.AgentAppInstructions["figma"] == "" {
		t.Fatalf("application instructions were mixed into persona: %+v", response)
	}
	response = AgentTaskResponse{Agent: &TaskAgentData{Instructions: "Persona"}}
	if err := h.applySeeyonAgentApps(context.Background(), req, "receiver", agent, testWorkspaceID, runtime, daemon, "codex", testUserID, &response); err != nil {
		t.Fatal(err)
	}
	if len(response.AgentAppWarnings) != 1 || len(response.AgentAppInstructions) != 0 || len(response.AgentAppBindings) != 0 || response.Agent.Instructions != "Persona" {
		t.Fatalf("omitted app context not isolated: %+v", response)
	}
}

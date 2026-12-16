package agentapps

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type memoryRepository struct{ rows []Binding }

func cloneBinding(b Binding) Binding {
	raw, _ := json.Marshal(b)
	var copy Binding
	_ = json.Unmarshal(raw, &copy)
	copy.WorkspaceID = b.WorkspaceID
	copy.AgentID = b.AgentID
	copy.AppID = b.AppID
	copy.Revision = b.Revision
	return copy
}
func (m *memoryRepository) List(_ context.Context, ws, agent string) ([]Binding, error) {
	out := []Binding{}
	for _, b := range m.rows {
		if b.WorkspaceID == ws && b.AgentID == agent {
			out = append(out, cloneBinding(b))
		}
	}
	return out, nil
}
func (m *memoryRepository) Save(_ context.Context, b Binding, revision int64) error {
	for i, row := range m.rows {
		if row.WorkspaceID == b.WorkspaceID && row.AgentID == b.AgentID && row.AppID == b.AppID {
			if row.Revision != revision {
				return problem(409, "binding_changed")
			}
			b.Revision = revision + 1
			m.rows[i] = cloneBinding(b)
			return nil
		}
	}
	if revision != 0 {
		return problem(409, "binding_changed")
	}
	b.Revision = 1
	m.rows = append(m.rows, cloneBinding(b))
	return nil
}
func (m *memoryRepository) Delete(_ context.Context, b Binding) error {
	for i, row := range m.rows {
		if row.AgentID == b.AgentID && row.AppID == b.AppID && row.WorkspaceID == b.WorkspaceID {
			m.rows = append(m.rows[:i], m.rows[i+1:]...)
			return nil
		}
	}
	return problem(404, "missing")
}

type fakeHost struct {
	catalogResult *protocol.AgentAppResult
	selection     protocol.AgentAppResult
	a             AgentContext
	busy          bool
	disconnected  atomic.Int32
}

func (h *fakeHost) Agent(_ context.Context, _ *http.Request, _ string, _ bool) (AgentContext, error) {
	return h.a, nil
}
func (h *fakeHost) Command(_ context.Context, _ AgentContext, cmd protocol.AgentAppCommand) (protocol.AgentAppResult, error) {
	if cmd.Action == "catalog" && h.catalogResult != nil {
		return *h.catalogResult, nil
	}
	switch cmd.Action {
	case "select_authorizer":
		return h.selection, nil
	case "connect_start":
		auth := "https://www.figma.com/oauth/mcp?state=test"
		if cmd.OAuthRedirectURI != "" {
			auth += "&redirect_uri=" + url.QueryEscape(cmd.OAuthRedirectURI)
		}
		return protocol.AgentAppResult{Status: "awaiting_authorization", AuthorizationURL: auth}, nil
	case "disconnect":
		if h.busy {
			return protocol.AgentAppResult{Status: "failed", ErrorCode: "busy"}, nil
		}
		h.disconnected.Add(1)
		return protocol.AgentAppResult{Status: "disconnected"}, nil
	default:
		return protocol.AgentAppResult{Status: "connected", GrantID: cmd.OperationID, AccountName: "design", Tools: []protocol.AgentAppTool{{Name: "whoami", Description: "Account", InputSchema: json.RawMessage(`{"type":"object"}`)}, {Name: "get_metadata"}}}, nil
	}
}

func TestAuthorizerSelectionKeepsManagedCodexSeparateFromExecution(t *testing.T) {
	s, h, repo := setupService()
	h.a.Provider = "pi"
	h.a.ConnectorSelectionSupported = true
	host := &managedCommandHost{fakeHost: h}
	s.Host = host
	h.selection = protocol.AgentAppResult{ErrorCode: "authorizer_install_required"}
	if _, err := s.Start(context.Background(), h.a, "figma", ""); err == nil || err.Error() != "authorizer_install_required" {
		t.Fatalf("missing CLIs: %v", err)
	}
	for _, state := range s.operations {
		if state.pending || state.public.ErrorCode != "authorizer_install_required" {
			t.Fatal("missing CLI did not finish its operation")
		}
	}
	h.selection = protocol.AgentAppResult{Status: "available", AuthorizationProvider: protocol.AgentAppManagedCodex}
	op := connectService(t, s, h)
	probe := host.lastCommand(t, "select_authorizer")
	if got := probe.AuthorizationCandidates; len(got) != 3 || got[0] != "claude" || got[1] != "opencode" || got[2] != protocol.AgentAppManagedCodex {
		t.Fatalf("unexpected authorizer order: %v", got)
	}
	start := host.lastCommand(t, "connect_start")
	if start.Provider != "pi" || start.AuthorizationProvider != protocol.AgentAppManagedCodex || repo.rows[0].Accounts[0].GrantID != op.ID {
		t.Fatal("connection did not use the selected Codex connector")
	}
	bindings, err := s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-b", "daemon-a", "cursor", "owner")
	if err != nil || len(bindings) != 1 || bindings[0].AuthorizationProvider != protocol.AgentAppManagedCodex || bindings[0].AuthorizationRuntimeID != "runtime-a" {
		t.Fatalf("same-machine runtime switch lost its Codex authorization: %v", err)
	}
}
func setupService() (*Service, *fakeHost, *memoryRepository) {
	h := &fakeHost{a: AgentContext{AgentID: "agent-a", WorkspaceID: "ws", UserID: "owner", OwnerID: "owner", RuntimeID: "runtime-a", DaemonID: "daemon-a", Provider: "codex", RuntimeGeneration: "runtime-a", RuntimeOnline: true, RuntimeSupported: true, NativeConnectorSupported: true, CanEdit: true}}
	m := &memoryRepository{}
	return NewService(h, m), h, m
}

type managedCommandHost struct {
	*fakeHost
	mu       sync.Mutex
	commands []protocol.AgentAppCommand
}

func (h *managedCommandHost) Command(ctx context.Context, a AgentContext, c protocol.AgentAppCommand) (protocol.AgentAppResult, error) {
	h.mu.Lock()
	h.commands = append(h.commands, c)
	h.mu.Unlock()
	return h.fakeHost.Command(ctx, a, c)
}
func (h *managedCommandHost) lastCommand(t *testing.T, action string) protocol.AgentAppCommand {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.commands) - 1; i >= 0; i-- {
		if h.commands[i].Action == action {
			return h.commands[i]
		}
	}
	t.Fatalf("missing command %s", action)
	return protocol.AgentAppCommand{}
}

func TestManagedConnectorDefaultAndExecutionScopeFences(t *testing.T) {
	s, h, m := setupService()
	h.a.Provider = "pi"
	connectService(t, s, h)
	account := m.rows[0].Accounts[0]
	if account.AuthorizationProvider != "claude" || account.Provider != "pi" || account.RuntimeID != "runtime-a" {
		t.Fatal("new connection did not use the default native authorizer")
	}
	for _, provider := range []string{"codex", "claude", "opencode", "pi", "another-executor"} {
		current := h.a
		current.Provider = provider
		current.RuntimeID = "runtime-b"
		views, err := s.Views(context.Background(), current)
		if err != nil || views[0].Status != "connected" || views[0].RuntimeID != "runtime-b" || views[0].Provider != provider || views[0].DaemonID != "daemon-a" {
			t.Fatal("managed connection was tied to a model runtime")
		}
		bindings, err := s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-b", "daemon-a", provider, "owner")
		if err != nil || len(bindings) != 1 || bindings[0].AuthorizationProvider != "claude" || bindings[0].AuthorizationRuntimeID != "runtime-a" || bindings[0].RuntimeID != "runtime-b" || bindings[0].Provider != provider {
			t.Fatalf("authorization and execution scopes were mixed: %v", err)
		}
		if err = s.ValidateTaskBindings(context.Background(), "ws", "agent-a", "runtime-b", "daemon-a", provider, bindings, "owner"); err != nil {
			t.Fatal(err)
		}
		for _, forge := range []func(*TaskBinding){func(b *TaskBinding) { b.AuthorizationProvider = "opencode" }, func(b *TaskBinding) { b.AuthorizationRuntimeID = "foreign-scope" }, func(b *TaskBinding) { b.AgentID = "foreign-agent" }, func(b *TaskBinding) { b.GrantID = "foreign-grant" }, func(b *TaskBinding) { b.AccountID = "foreign-account" }, func(b *TaskBinding) { b.EnabledTools = []string{"whoami", "whoami"} }} {
			forged := append([]TaskBinding{}, bindings...)
			forge(&forged[0])
			if s.ValidateTaskBindings(context.Background(), "ws", "agent-a", "runtime-b", "daemon-a", provider, forged, "owner") == nil {
				t.Fatal("forged authorization scope passed start validation")
			}
		}
		if s.ValidateTaskBindings(context.Background(), "ws", "agent-a", "runtime-c", "daemon-a", provider, bindings, "owner") == nil {
			t.Fatal("queued task reused an old execution runtime")
		}
	}
	if _, err := s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-b", "daemon-b", "pi", "owner"); err == nil {
		t.Fatal("managed grant crossed daemons")
	}
	if _, err := s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-b", "daemon-a", "pi", "new-owner"); err == nil {
		t.Fatal("managed grant crossed owners")
	}
	if _, err := s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-b", "daemon-a", "pi"); err == nil {
		t.Fatal("managed grant resolved without owner identity")
	}
	for _, scope := range [][2]string{{"foreign-ws", "agent-a"}, {"ws", "foreign-agent"}} {
		rows, err := s.ResolveTaskBindings(context.Background(), scope[0], scope[1], "runtime-b", "daemon-a", "pi", "owner")
		if err != nil || len(rows) != 0 {
			t.Fatal("managed grant crossed agent/workspace scope")
		}
	}
}

func TestManagedAccountOperationsRetainOriginalConnectorScope(t *testing.T) {
	s, base, m := setupService()
	base.a.Provider = "pi"
	h := &managedCommandHost{fakeHost: base}
	s.Host = h
	connectService(t, s, base)
	account := m.rows[0].Accounts[0]
	definition := appcatalog.Figma()
	definition.DefaultAuthorizationProvider = "opencode"
	s.Registry = appcatalog.NewRegistry(definition)
	base.a.RuntimeID = "runtime-b"
	base.a.RuntimeGeneration = "runtime-b"
	base.a.Provider = "another-executor"
	base.catalogResult = &protocol.AgentAppResult{Status: "connected", GrantID: account.GrantID, Tools: []protocol.AgentAppTool{{Name: "whoami"}}}
	if _, err := s.Refresh(context.Background(), base.a, "figma"); err != nil {
		t.Fatal(err)
	}
	assertScope := func(c protocol.AgentAppCommand) {
		t.Helper()
		if c.RuntimeID != "runtime-b" || c.Provider != "another-executor" || c.AuthorizationRuntimeID != "runtime-a" || c.AuthorizationProvider != "claude" {
			t.Fatal("connector policy change redirected an existing account")
		}
	}
	assertScope(h.lastCommand(t, "catalog"))
	op, err := s.Start(context.Background(), base.a, "figma", "", account.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertScope(h.lastCommand(t, "connect_start"))
	s.cleanup(&op)
	assertScope(h.lastCommand(t, "disconnect"))
	op, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "")
	if err != nil || op.Status != "connected" {
		t.Fatal("reauthorization did not finish")
	}
	if got := m.rows[0].Accounts[0]; got.RuntimeID != "runtime-a" || got.Provider != "pi" || got.AuthorizationProvider != "claude" {
		t.Fatal("reauthorization moved the native credential scope")
	}
	if err = s.Remove(context.Background(), base.a, "figma", account.ID); err != nil {
		t.Fatal(err)
	}
	assertScope(h.lastCommand(t, "disconnect"))
}

func TestLegacyCodexDirectGrantNeverBecomesManaged(t *testing.T) {
	s, h, m := setupService()
	connectService(t, s, h)
	m.rows[0].Accounts[0].AuthorizationProvider = ""
	bindings, err := s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-a", "daemon-a", "codex", "owner")
	if err != nil || len(bindings) != 1 || bindings[0].AuthorizationProvider != "" || bindings[0].AuthorizationRuntimeID != "" {
		t.Fatal("legacy V2 task no longer uses its original optional-field semantics")
	}
	if _, err = s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-b", "daemon-a", "pi", "owner"); err == nil {
		t.Fatal("Pi borrowed a direct Codex OAuth store")
	}
	h.a.RuntimeID = "runtime-b"
	h.a.Provider = "pi"
	if _, err = s.Start(context.Background(), h.a, "figma", "", m.rows[0].Accounts[0].ID); err == nil {
		t.Fatal("direct store silently migrated into managed authorization")
	}
}

func TestExistingNativeGrantGetsExplicitManagedTaskScope(t *testing.T) {
	s, h, m := setupService()
	h.a.Provider = "claude"
	connectService(t, s, h)
	m.rows[0].Accounts[0].AuthorizationProvider = ""
	bindings, err := s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-b", "daemon-a", "pi", "owner")
	if err != nil || bindings[0].AuthorizationProvider != "claude" || bindings[0].AuthorizationRuntimeID != "runtime-a" {
		t.Fatal("existing native grant lost its original scope")
	}
}

func TestNativeCapabilityRequiredForDefaultButNotLegacyDirect(t *testing.T) {
	s, h, m := setupService()
	connectService(t, s, h)
	h.a.NativeConnectorSupported = false
	views, err := s.Views(context.Background(), h.a)
	if err != nil || views[0].Status != "unsupported" || views[0].Reason != "daemon_update_required" {
		t.Fatal("managed grant appeared usable on a V2-only daemon")
	}
	if _, err = s.Start(context.Background(), h.a, "figma", ""); err == nil {
		t.Fatal("V2-only daemon started a default managed connection")
	}
	if _, err = s.Refresh(context.Background(), h.a, "figma"); err == nil {
		t.Fatal("V2-only daemon refreshed managed native credentials")
	}
	m.rows[0].Accounts[0].AuthorizationProvider = ""
	views, err = s.Views(context.Background(), h.a)
	if err != nil || views[0].Status != "connected" {
		t.Fatal("V2-only daemon lost its existing direct Codex grant")
	}
	if _, err = s.Start(context.Background(), h.a, "figma", "", m.rows[0].Accounts[0].ID); err != nil {
		t.Fatal("original direct Codex reauthorization was disabled")
	}
}

func TestDefaultAuthorizerDoesNotDependOnExecutorAndOverrideIsExplicit(t *testing.T) {
	s, h, m := setupService()
	h.a.Provider = "executor-without-an-adapter"
	op := connectService(t, s, h)
	if op.AuthorizationProvider != "claude" || m.rows[0].Accounts[0].AuthorizationProvider != "claude" {
		t.Fatal("executor without an adapter did not use the default connector")
	}
	definition := appcatalog.Figma()
	definition.AuthorizationProviders = map[string]string{h.a.Provider: "opencode"}
	s.Registry = appcatalog.NewRegistry(definition)
	started, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil || started.AuthorizationProvider != "opencode" {
		t.Fatal("code-defined authorizer override was ignored")
	}
}
func connectService(t *testing.T, s *Service, h *fakeHost) Operation {
	t.Helper()
	op, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	op, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "")
	if err != nil || op.Status != "connected" {
		t.Fatalf("connect: %+v %v", op, err)
	}
	return op
}

type rejectedCallbackHost struct{ *fakeHost }

func (h rejectedCallbackHost) Command(ctx context.Context, a AgentContext, cmd protocol.AgentAppCommand) (protocol.AgentAppResult, error) {
	if cmd.Action == "connect_callback" && cmd.CallbackURL == "old-callback" {
		return protocol.AgentAppResult{Status: "failed", ErrorCode: "invalid_callback"}, nil
	}
	return h.fakeHost.Command(ctx, a, cmd)
}

func TestRejectedCallbackLeavesAuthorizationOpen(t *testing.T) {
	s, h, _ := setupService()
	s.Host = rejectedCallbackHost{h}
	ctx := context.Background()
	started, err := s.Start(ctx, h.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	if _, err = s.Poll(ctx, req, started.ID, "old-callback"); err == nil || err.Error() != "invalid_callback" {
		t.Fatalf("expected an invalid callback error, got %v", err)
	}
	connected, err := s.Poll(ctx, req, started.ID, "current-callback")
	if err != nil || connected.Status != "connected" {
		t.Fatalf("the current callback should still connect: %s, %v", connected.Status, err)
	}
}

func TestConnectedAccountPersistsToolsAndTaskSelection(t *testing.T) {
	s, h, m := setupService()
	connectService(t, s, h)
	if len(m.rows) != 1 || len(m.rows[0].Accounts[0].Tools) != 2 {
		t.Fatal("metadata lost")
	}
	bindings, err := s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-a", "daemon-a", "codex", "owner")
	if err != nil || len(bindings) != 1 || len(bindings[0].EnabledTools) != 2 || bindings[0].Revision != 1 {
		t.Fatalf("bindings=%+v error=%v", bindings, err)
	}
	bindings, err = s.ResolveTaskBindings(context.Background(), "other-ws", "agent-a", "runtime-a", "daemon-a", "codex", "owner")
	if err != nil || len(bindings) != 0 {
		t.Fatal("cross-workspace query escaped scope")
	}
	_, err = s.Update(context.Background(), h.a, "figma", "tools", false, []string{}, "")
	if err != nil {
		t.Fatal(err)
	}
	bindings, err = s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-a", "daemon-a", "codex", "owner")
	if err != nil || len(bindings[0].EnabledTools) != 0 {
		t.Fatal("empty tool selection treated as all")
	}
}
func TestRuntimeSwitchBlocksClaimAndCanReturn(t *testing.T) {
	s, h, store := setupService()
	connectService(t, s, h)
	store.rows[0].Accounts[0].AuthorizationProvider = ""
	h.a.RuntimeID = "runtime-b"
	views, err := s.Views(context.Background(), h.a)
	if err != nil || views[0].Status != "runtime_changed" {
		t.Fatalf("views %+v err %v", views, err)
	}
	if _, err = s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-b", "daemon-a", "codex", "owner"); err == nil {
		t.Fatal("stale runtime accepted")
	}
	h.a.RuntimeID = "runtime-a"
	views, _ = s.Views(context.Background(), h.a)
	if views[0].Status != "connected" {
		t.Fatal("original account could not resume")
	}
}
func TestOAuthCancelledAcrossRuntimeRoundTrip(t *testing.T) {
	s, h, m := setupService()
	op, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	s.RuntimeChanged("agent-a")
	op, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "http://127.0.0.1/callback?code=stale")
	if err != nil || op.Status != "cancelled" || op.AuthorizationURL != "" || len(m.rows) != 0 {
		t.Fatalf("stale callback persisted %+v %v", op, err)
	}
}
func TestOAuthIsActorBoundAndExpires(t *testing.T) {
	s, h, m := setupService()
	op, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	h.a.UserID = "other"
	if _, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, ""); err == nil {
		t.Fatal("other actor inspected OAuth")
	}
	h.a.UserID = "owner"
	s.operations[op.ID].op.ExpiresAt = time.Now().Add(-time.Minute)
	op, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "")
	if err != nil || op.Status != "expired" || h.disconnected.Load() > 1 || len(m.rows) != 0 {
		t.Fatal("expiry did not clean pending authorization")
	}
}
func TestBusyDisconnectRetainsBinding(t *testing.T) {
	s, h, m := setupService()
	connectService(t, s, h)
	h.busy = true
	if err := s.Remove(context.Background(), h.a, "figma", ""); err == nil {
		t.Fatal("busy disconnect succeeded")
	}
	if len(m.rows) != 1 || len(m.rows[0].Accounts) != 1 {
		t.Fatal("busy account removed")
	}
}
func TestReadOnlyAndUnsupportedConnectionsRejected(t *testing.T) {
	s, h, _ := setupService()
	h.a.CanEdit = false
	if _, err := s.Start(context.Background(), h.a, "figma", ""); err == nil {
		t.Fatal("read-only connection accepted")
	}
	h.a.CanEdit = true
	h.a.RuntimeSupported = false
	if _, err := s.Start(context.Background(), h.a, "figma", ""); err == nil {
		t.Fatal("unsupported connection accepted")
	}
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, httptest.NewRequest("GET", "/agents/agent-a/apps/unknown", nil))
	if w.Code != 404 {
		t.Fatalf("unknown plugin status %d", w.Code)
	}
}
func TestReauthorizationDoesNotEnableNewTools(t *testing.T) {
	s, h, m := setupService()
	connectService(t, s, h)
	account := m.rows[0].Accounts[0].ID
	_, err := s.Update(context.Background(), h.a, "figma", "tools", false, []string{"whoami"}, "")
	if err != nil {
		t.Fatal(err)
	}
	op, err := s.Start(context.Background(), h.a, "figma", "", account)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.rows[0].Accounts) != 1 || len(m.rows[0].EnabledTools) != 1 || m.rows[0].EnabledTools[0] != "whoami" {
		t.Fatal("reauthorization widened tool access")
	}
}

func TestRegistryDrivesMultipleApplications(t *testing.T) {
	s, h, m := setupService()
	extra := appcatalog.Definition{ID: "internal-docs", Name: "Internal Docs", SupportedProviders: []string{"codex"}}
	s.Registry = appcatalog.NewRegistry(appcatalog.Figma(), extra)
	views, err := s.Views(context.Background(), h.a)
	if err != nil || len(views) != 2 {
		t.Fatal("registry missing application")
	}
	op, err := s.Start(context.Background(), h.a, "internal-docs", "")
	if err != nil {
		t.Fatal(err)
	}
	op, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "")
	if err != nil || op.AppID != "internal-docs" || len(m.rows) != 1 || m.rows[0].AppID != "internal-docs" {
		t.Fatal("application id was hardcoded")
	}
}
func TestExpiredOperationCanBeRestarted(t *testing.T) {
	s, h, _ := setupService()
	op, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	s.operations[op.ID].op.ExpiresAt = time.Now().Add(-time.Second)
	next, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil || next.ID == op.ID || h.disconnected.Load() > 1 {
		t.Fatal("expired operation prevented restart")
	}
}

func TestForeignViewHidesAccountAndToolDetails(t *testing.T) {
	s, h, _ := setupService()
	connectService(t, s, h)
	h.a.Foreign = true
	views, err := s.Views(context.Background(), h.a)
	if err != nil {
		t.Fatal(err)
	}
	v := views[0]
	if v.Status != "shared_unavailable" || v.CanEdit || len(v.Accounts) != 0 || len(v.Tools) != 0 || v.SelectedAccountID != "" || v.ToolCount != 2 {
		t.Fatalf("foreign view leaked connection details: %+v", v)
	}
	if _, err = s.Start(context.Background(), h.a, "figma", ""); err == nil {
		t.Fatal("foreign write accepted")
	}
}
func TestTaskSnapshotRejectsChangedToolGrant(t *testing.T) {
	s, h, _ := setupService()
	connectService(t, s, h)
	ctx := context.Background()
	snapshot, err := s.ResolveTaskBindings(ctx, "ws", "agent-a", "runtime-a", "daemon-a", "codex", "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ValidateTaskBindings(ctx, "ws", "agent-a", "runtime-a", "daemon-a", "codex", snapshot, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Update(ctx, h.a, "figma", "tools", false, []string{"whoami"}, ""); err != nil {
		t.Fatal(err)
	}
	if err = s.ValidateTaskBindings(ctx, "ws", "agent-a", "runtime-a", "daemon-a", "codex", snapshot, "owner"); err == nil {
		t.Fatal("queued task retained stale wider tool grant")
	}
}

func (h *fakeHost) ValidateTarget(_ context.Context, a AgentContext) error {
	if !sameTarget(h.a, a) || !h.a.CanEdit || h.a.Foreign || h.a.Archived {
		return problem(403, "target_changed")
	}
	return nil
}

type blockedPollHost struct {
	*fakeHost
	entered chan struct{}
	release chan struct{}
}

func (h *blockedPollHost) Command(ctx context.Context, a AgentContext, c protocol.AgentAppCommand) (protocol.AgentAppResult, error) {
	if c.Action == "connect_poll" {
		close(h.entered)
		select {
		case <-h.release:
		case <-ctx.Done():
			return protocol.AgentAppResult{}, ctx.Err()
		}
	}
	return h.fakeHost.Command(ctx, a, c)
}
func TestBlockedOAuthDoesNotBlockOtherAgentOrRuntimeCancellation(t *testing.T) {
	s, h, m := setupService()
	slow := &blockedPollHost{fakeHost: h, entered: make(chan struct{}), release: make(chan struct{})}
	s.Host = slow
	op, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan Operation, 1)
	go func() {
		result, _ := s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "")
		done <- result
	}()
	<-slow.entered
	cancelled := make(chan struct{})
	go func() { s.RuntimeChanged("agent-a"); close(cancelled) }()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("runtime change blocked behind remote command")
	}
	other := h.a
	other.AgentID = "agent-b"
	if _, err = s.Start(context.Background(), other, "figma", ""); err != nil {
		t.Fatal("other agent blocked by pending OAuth")
	}
	close(slow.release)
	if result := <-done; result.Status != "cancelled" || len(m.rows) != 0 {
		t.Fatal("late callback persisted cancelled connection")
	}
}
func TestPublicCallbackDefersPersistenceToAuthenticatedPoll(t *testing.T) {
	s, h, m := setupService()
	s.CallbackBaseURL = "https://multica.example.test"
	op, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	serve := func(query string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/callback?"+query, nil)
		r = withAppOperationParam(r, op.ID)
		w := httptest.NewRecorder()
		s.PublicCallback(w, r)
		return w
	}
	if got := serve("state=wrong&code=secret"); got.Code != 410 {
		t.Fatal("forged OAuth state accepted")
	}
	w := serve("state=test&code=secret&iss=https%3A%2F%2Fapi.figma.com")
	if w.Code != 200 || len(m.rows) != 0 {
		t.Fatalf("anonymous callback persisted binding: %d", w.Code)
	}
	if got := serve("state=test&code=secret"); got.Code != 410 {
		t.Fatal("callback replay accepted")
	}
	op, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "")
	if err != nil || op.Status != "connected" || len(m.rows) != 1 {
		t.Fatalf("authenticated completion failed: %+v %v", op, err)
	}
}
func withAppOperationParam(r *http.Request, id string) *http.Request {
	ctx := chi.NewRouteContext()
	ctx.URLParams.Add("operationID", id)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, ctx))
}

func TestOwnerTransferRequiresNewAuthorization(t *testing.T) {
	s, h, m := setupService()
	h.a.OwnerID = "old-owner"
	connectService(t, s, h)
	h.a.OwnerID = "new-owner"
	views, err := s.Views(context.Background(), h.a)
	if err != nil || views[0].Status != "needs_authorization" {
		t.Fatal("new owner inherited old OAuth")
	}
	if _, err = s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-a", "daemon-a", "codex", "new-owner"); err == nil {
		t.Fatal("old owner grant was dispatched")
	}
	if _, err = s.Start(context.Background(), h.a, "figma", "", m.rows[0].SelectedAccountID); err == nil {
		t.Fatal("old native credential store reused for new owner")
	}
}
func TestResourceManifestRejectsMissingAndUnlistedSkills(t *testing.T) {
	d := appcatalog.Definition{Skills: []string{"one", "two"}}
	if err := validateSkillManifest(d, []Skill{{Name: "one"}}); err == nil {
		t.Fatal("missing skill accepted")
	}
	if err := validateSkillManifest(d, []Skill{{Name: "one"}, {Name: "extra"}}); err == nil {
		t.Fatal("unlisted skill accepted")
	}
	if err := validateSkillManifest(d, []Skill{{Name: "one"}, {Name: "two"}}); err != nil {
		t.Fatal(err)
	}
}
func TestRegistryRejectsPathIdentifiers(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("path-like application id accepted")
		}
	}()
	_ = appcatalog.NewRegistry(appcatalog.Definition{ID: "../outside"})
}

type blockedSaveRepository struct {
	*memoryRepository
	entered chan struct{}
	release chan struct{}
}

func (m *blockedSaveRepository) Save(ctx context.Context, b Binding, rev int64) error {
	close(m.entered)
	<-m.release
	return m.memoryRepository.Save(ctx, b, rev)
}
func TestRuntimeCancellationDuringBindingWriteRollsBackGrant(t *testing.T) {
	s, h, m := setupService()
	blocked := &blockedSaveRepository{memoryRepository: m, entered: make(chan struct{}), release: make(chan struct{})}
	s.Store = blocked
	op, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan Operation, 1)
	go func() {
		result, _ := s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "")
		done <- result
	}()
	<-blocked.entered
	s.RuntimeChanged("agent-a")
	close(blocked.release)
	result := <-done
	if result.Status != "cancelled" || len(m.rows) != 0 {
		t.Fatal("in-flight write revived cancelled authorization")
	}
}

func TestRefreshPreservesToolGrantAndDisablesNewTools(t *testing.T) {
	s, h, m := setupService()
	connectService(t, s, h)
	h.catalogResult = &protocol.AgentAppResult{GrantID: m.rows[0].Accounts[0].GrantID, Status: "connected", Tools: []protocol.AgentAppTool{{Name: "whoami"}, {Name: "new_write"}}}
	view, err := s.Refresh(context.Background(), h.a, "figma")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.rows[0].EnabledTools) != 1 || m.rows[0].EnabledTools[0] != "whoami" || len(view.Tools) != 2 || view.Tools[1].Enabled {
		t.Fatal("refresh automatically expanded tool grant")
	}
}
func TestRefreshRevocationAndBusyStates(t *testing.T) {
	s, h, m := setupService()
	connectService(t, s, h)
	revision := m.rows[0].Revision
	h.catalogResult = &protocol.AgentAppResult{Status: "busy", ErrorCode: "busy"}
	if _, err := s.Refresh(context.Background(), h.a, "figma"); err == nil || m.rows[0].Revision != revision {
		t.Fatal("busy refresh changed metadata")
	}
	h.catalogResult = &protocol.AgentAppResult{Status: "failed", ErrorCode: "reauthorization_required"}
	view, err := s.Refresh(context.Background(), h.a, "figma")
	if err != nil || view.Status != "needs_authorization" || view.Reason != "reauthorization_required" {
		t.Fatalf("revoked grant still connected: %+v %v", view, err)
	}
	if _, err = s.ResolveTaskBindings(context.Background(), "ws", "agent-a", "runtime-a", "daemon-a", "codex", "owner"); err == nil {
		t.Fatal("revoked grant dispatched")
	}
}

func TestStartRecoversPendingAuthorizationForSameActorOnly(t *testing.T) {
	s, h, _ := setupService()
	ctx := context.Background()
	first, err := s.Start(ctx, h.a, "figma", "design")
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := s.Start(ctx, h.a, "figma", "")
	if err != nil || recovered.ID != first.ID || recovered.AuthorizationURL != first.AuthorizationURL || recovered.ActorID != "" || recovered.AccountID != "" {
		t.Fatalf("pending authorization not safely recovered: %+v %v", recovered, err)
	}
	other := h.a
	other.UserID = "other-admin"
	denied, err := s.Start(ctx, other, "figma", "")
	if err == nil || denied.AuthorizationURL != "" || denied.ID != "" {
		t.Fatal("another actor received authorization")
	}
	changed := h.a
	changed.RuntimeID = "runtime-b"
	changed.RuntimeGeneration = "runtime-b"
	next, err := s.Start(ctx, changed, "figma", "")
	if err != nil || next.ID == first.ID {
		t.Fatal("changed target resumed stale authorization")
	}
}

type blockedStartHost struct {
	*fakeHost
	entered chan struct{}
	release chan struct{}
	starts  atomic.Int32
}

func (h *blockedStartHost) Command(ctx context.Context, a AgentContext, c protocol.AgentAppCommand) (protocol.AgentAppResult, error) {
	if c.Action == "connect_start" {
		h.starts.Add(1)
		close(h.entered)
		select {
		case <-h.release:
		case <-ctx.Done():
			return protocol.AgentAppResult{}, ctx.Err()
		}
	}
	return h.fakeHost.Command(ctx, a, c)
}
func TestConcurrentStartRecoversSnapshotWithoutWaitingForNativeCommand(t *testing.T) {
	s, h, _ := setupService()
	slow := &blockedStartHost{fakeHost: h, entered: make(chan struct{}), release: make(chan struct{})}
	s.Host = slow
	first := make(chan Operation, 1)
	go func() { result, _ := s.Start(context.Background(), h.a, "figma", ""); first <- result }()
	<-slow.entered
	second := make(chan Operation, 1)
	go func() { result, _ := s.Start(context.Background(), h.a, "figma", ""); second <- result }()
	var recovered Operation
	select {
	case recovered = <-second:
	case <-time.After(time.Second):
		close(slow.release)
		t.Fatal("recovery waited for operation lock/native command")
	}
	if recovered.ID == "" || recovered.Status != "pending" || slow.starts.Load() != 1 {
		close(slow.release)
		t.Fatal("concurrent retry launched another native authorization")
	}
	close(slow.release)
	completed := <-first
	if completed.ID != recovered.ID {
		t.Fatal("concurrent callers saw different operations")
	}
	final, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil || final.ID != completed.ID || final.AuthorizationURL != completed.AuthorizationURL {
		t.Fatal("completed startup snapshot lost authorization URL")
	}
}

func TestStartRecoveryPrecedesAccountLimitAndSuccessExpiryDoesNotRevoke(t *testing.T) {
	s, h, m := setupService()
	account := Account{OwnerID: "owner", ID: "account", RuntimeID: h.a.RuntimeID, DaemonID: h.a.DaemonID, Provider: h.a.Provider, Status: "connected"}
	accounts := make([]Account, 16)
	for i := range accounts {
		accounts[i] = account
	}
	m.rows = []Binding{{WorkspaceID: "ws", AgentID: "agent-a", AppID: "figma", Revision: 1, Accounts: accounts}}
	first, err := s.Start(context.Background(), h.a, "figma", "", "account")
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil || recovered.ID != first.ID {
		t.Fatal("hard-refresh recovery blocked by account limit")
	}
	s2, h2, _ := setupService()
	finished := connectService(t, s2, h2)
	s2.operations[finished.ID].op.ExpiresAt = time.Now().Add(-time.Second)
	if _, err = s2.Start(context.Background(), h2.a, "figma", ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(25 * time.Millisecond)
	if h2.disconnected.Load() != 0 {
		t.Fatal("expiring an OAuth operation revoked the durable connected account")
	}
}

type wrongGrantHost struct {
	*fakeHost
	grant string
}

func (h *wrongGrantHost) Command(ctx context.Context, a AgentContext, c protocol.AgentAppCommand) (protocol.AgentAppResult, error) {
	result, err := h.fakeHost.Command(ctx, a, c)
	if result.Status == "connected" {
		result.GrantID = h.grant
	}
	return result, err
}
func TestConnectionRejectsUnrelatedNativeGrant(t *testing.T) {
	s, h, m := setupService()
	s.Host = &wrongGrantHost{fakeHost: h, grant: "another-operation"}
	op, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	op, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "")
	if err != nil || op.Status != "failed" || op.ErrorCode != "authorization_changed" || len(m.rows) != 0 {
		t.Fatalf("unrelated grant adopted: %+v %v", op, err)
	}
}
func TestRefreshCannotAdoptUnconfirmedNativeGrant(t *testing.T) {
	s, h, m := setupService()
	connected := connectService(t, s, h)
	oldGrant := m.rows[0].Accounts[0].GrantID
	if oldGrant != connected.ID {
		t.Fatal("connection grant was not pinned to its operation")
	}
	revision := m.rows[0].Revision
	for _, nativeGrant := range []string{"unconfirmed-reauth-operation", ""} {
		h.catalogResult = &protocol.AgentAppResult{Status: "connected", GrantID: nativeGrant, Tools: []protocol.AgentAppTool{{Name: "whoami"}, {Name: "new_write"}}}
		_, err := s.Refresh(context.Background(), h.a, "figma")
		var api *APIError
		if !errors.As(err, &api) || api.Code != "authorization_changed" || m.rows[0].Revision != revision || m.rows[0].Accounts[0].GrantID != oldGrant {
			t.Fatal("refresh adopted another grant before authenticated completion")
		}
	}
}
func TestTaskGrantSnapshotMustMatchEvenAtSameRevision(t *testing.T) {
	s, h, _ := setupService()
	connectService(t, s, h)
	ctx := context.Background()
	snapshot, err := s.ResolveTaskBindings(ctx, "ws", "agent-a", "runtime-a", "daemon-a", "codex", "owner")
	if err != nil || snapshot[0].GrantID == "" {
		t.Fatal("claim omitted grant fence")
	}
	snapshot[0].GrantID = "different-native-grant"
	if err = s.ValidateTaskBindings(ctx, "ws", "agent-a", "runtime-a", "daemon-a", "codex", snapshot, "owner"); err == nil {
		t.Fatal("task accepted another native grant at same account/revision")
	}
}
func TestRefreshLegacyScopeAllowsOnlyBothEmptyGrants(t *testing.T) {
	s, h, m := setupService()
	connectService(t, s, h)
	m.rows[0].Accounts[0].GrantID = ""
	h.catalogResult = &protocol.AgentAppResult{Status: "connected", Tools: []protocol.AgentAppTool{{Name: "whoami"}}}
	if _, err := s.Refresh(context.Background(), h.a, "figma"); err != nil {
		t.Fatal(err)
	}
	h.catalogResult.GrantID = "new-unconfirmed-grant"
	if _, err := s.Refresh(context.Background(), h.a, "figma"); err == nil || m.rows[0].Accounts[0].GrantID != "" {
		t.Fatal("legacy scope adopted a new grant through refresh")
	}
}

func TestAccountSwitchPreservesEachToolSelection(t *testing.T) {
	s, h, repo := setupService()
	ctx := context.Background()
	first := connectService(t, s, h)
	firstID := first.AccountID
	if firstID == "" {
		firstID = repo.rows[0].SelectedAccountID
	}
	if _, err := s.Update(ctx, h.a, "figma", "tools", false, []string{}, ""); err != nil {
		t.Fatal(err)
	}
	connectService(t, s, h)
	secondID := repo.rows[0].SelectedAccountID
	if secondID == firstID {
		t.Fatal("second account missing")
	}
	if _, err := s.Update(ctx, h.a, "figma", "tools", false, []string{"whoami"}, ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id    string
		count int
	}{{firstID, 0}, {secondID, 1}, {firstID, 0}} {
		view, err := s.Update(ctx, h.a, "figma", "account", false, nil, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		enabled := 0
		for _, tool := range view.Tools {
			if tool.Enabled {
				enabled++
			}
		}
		if enabled != tc.count {
			t.Fatalf("account %s enabled %d, want %d", tc.id, enabled, tc.count)
		}
	}
}

func TestReconnectDropsRemovedToolsWithoutEnablingNewTools(t *testing.T) {
	s, h, repo := setupService()
	connectService(t, s, h)
	account := repo.rows[0].SelectedAccountID
	repo.rows[0].Accounts[0].Tools = []Tool{{Name: "removed"}, {Name: "whoami"}}
	repo.rows[0].EnabledTools = []string{"removed", "whoami"}
	op, err := s.Start(context.Background(), h.a, "figma", "", account)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, ""); err != nil {
		t.Fatal(err)
	}
	if !sameTools(repo.rows[0].EnabledTools, []string{"whoami"}) {
		t.Fatalf("tool grant widened or retained removed tool: %v", repo.rows[0].EnabledTools)
	}
}

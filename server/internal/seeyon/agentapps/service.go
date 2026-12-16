package agentapps

import (
	"context"
	"crypto/sha256"
	"errors"
	"hash/fnv"
	"net/http"
	"net/url"
	"sync"
	"time"

	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type APIError struct {
	Status int
	Code   string
}

func (e *APIError) Error() string           { return e.Code }
func problem(status int, code string) error { return &APIError{status, code} }

const maxOperations = 256

type Service struct {
	CallbackBaseURL string
	SkillsLoader    func(context.Context, string) ([]Skill, error)
	Registry        *appcatalog.Registry
	Host            Host
	Store           Repository
	// Skills is an immutable bundle loaded from the code-pinned catalog.
	Skills       map[string][]Skill
	mu           sync.Mutex
	operations   map[string]*operationState
	bindingLocks [64]sync.Mutex
}

type operationState struct {
	fallbackProviders []string
	public            Operation
	callbackKey       [32]byte
	callbackUsed      bool
	callbackResult    *protocol.AgentAppResult
	mu                sync.Mutex
	op                Operation
	pending           bool
	cancelled         bool
}

func (s *Service) lockBinding(a AgentContext, app string) func() {
	h := fnv.New32a()
	_, _ = h.Write([]byte(a.WorkspaceID + "/" + a.AgentID + "/" + app))
	mu := &s.bindingLocks[h.Sum32()%64]
	mu.Lock()
	return mu.Unlock
}
func (s *Service) cancelled(state *operationState) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return state.cancelled
}
func (s *Service) finish(state *operationState) {
	s.mu.Lock()
	state.pending = !terminal(state.op.Status) && !state.cancelled
	state.public = publicOperation(state.op)
	if state.cancelled {
		cancelOperation(&state.public)
	}
	s.mu.Unlock()
}
func cancelOperation(op *Operation) {
	op.Status = "cancelled"
	op.AuthorizationURL = ""
	op.ErrorCode = "runtime_changed"
}
func NewService(host Host, store Repository) *Service {
	return &Service{Host: host, Store: store, operations: make(map[string]*operationState)}
}
func (s *Service) binding(ctx context.Context, a AgentContext, app string) (Binding, error) {
	rows, err := s.Store.List(ctx, a.WorkspaceID, a.AgentID)
	if err != nil {
		return Binding{}, err
	}
	for _, b := range rows {
		if b.AppID == app {
			return b, nil
		}
	}
	return Binding{WorkspaceID: a.WorkspaceID, AgentID: a.AgentID, AppID: app, Accounts: []Account{}}, nil
}
func sameRuntime(a Account, c AgentContext) bool {
	if managedAuthorization(accountAuthorizationProvider(a)) {
		return a.DaemonID != "" && a.DaemonID == c.DaemonID && a.RuntimeID != "" && c.RuntimeID != ""
	}
	if accountAuthorizationProvider(a) != "codex" || a.Provider != "codex" {
		return false
	}
	return a.RuntimeID == c.RuntimeID && a.DaemonID == c.DaemonID && a.Provider == c.Provider
}
func accountAuthorizationProvider(a Account) string {
	if a.AuthorizationProvider != "" {
		return a.AuthorizationProvider
	}
	return a.Provider
}
func managedAuthorization(provider string) bool {
	return appcatalog.Managed(provider)
}
func authorizationProvider(d appcatalog.Definition, executor string) string {
	if provider := d.AuthorizationProviders[executor]; provider != "" {
		return provider
	}
	if d.DefaultAuthorizationProvider != "" {
		return d.DefaultAuthorizationProvider
	}
	return "claude"
}
func operationCommand(op *Operation, action string) protocol.AgentAppCommand {
	id := op.NativeOperationID
	if id == "" {
		id = op.ID
	}
	cmd := command(op.Target, action, op.AppID, op.AccountID, id)
	cmd.AuthorizationProvider = op.AuthorizationProvider
	if op.ScopeRuntimeID != "" {
		cmd.AuthorizationRuntimeID = op.ScopeRuntimeID
	}
	return cmd
}
func accountCommand(a AgentContext, account Account, action, app string) protocol.AgentAppCommand {
	cmd := command(a, action, app, account.ID, "")
	if managedAuthorization(accountAuthorizationProvider(account)) {
		cmd.AuthorizationProvider = accountAuthorizationProvider(account)
		cmd.AuthorizationRuntimeID = account.RuntimeID
	}
	return cmd
}
func sameTarget(a, b AgentContext) bool {
	return a.OwnerID == b.OwnerID && a.AgentID == b.AgentID && a.WorkspaceID == b.WorkspaceID && a.RuntimeID == b.RuntimeID && a.DaemonID == b.DaemonID && a.Provider == b.Provider && a.RuntimeGeneration == b.RuntimeGeneration
}
func selected(b Binding) (Account, bool) {
	for _, a := range b.Accounts {
		if a.ID == b.SelectedAccountID {
			return a, true
		}
	}
	return Account{}, false
}
func connectionStatus(a AgentContext, b Binding, definition appcatalog.Definition) string {
	if a.Archived {
		return "disabled"
	}
	if a.RuntimeID == "" {
		return "needs_authorization"
	}
	if !a.RuntimeSupported || a.ApplicationSupport != nil && !a.ApplicationSupport[definition.ID] {
		return "unsupported"
	}
	authorizer := authorizationProvider(definition, a.Provider)
	if account, ok := selected(b); ok {
		authorizer = accountAuthorizationProvider(account)
	}
	if !authorizationSupported(a, authorizer) {
		return "unsupported"
	}
	if !a.RuntimeOnline {
		return "runtime_offline"
	}
	account, ok := selected(b)
	if !ok {
		return "not_connected"
	}
	if !sameRuntime(account, a) {
		return "runtime_changed"
	}
	if account.OwnerID != a.OwnerID {
		return "needs_authorization"
	}
	if account.Status != "connected" {
		return "needs_authorization"
	}
	if !b.Enabled {
		return "disabled"
	}
	return "connected"
}
func (s *Service) view(a AgentContext, b Binding, definition appcatalog.Definition) AppView {
	accounts := append([]Account{}, b.Accounts...)
	for i := range accounts {
		accounts[i].Managed = managedAuthorization(accountAuthorizationProvider(accounts[i]))
		if accounts[i].OwnerID != a.OwnerID {
			accounts[i].Status = "needs_authorization"
		} else if !sameRuntime(accounts[i], a) {
			accounts[i].Status = "runtime_changed"
		}
	}
	out := AppView{Definition: definition, Installed: b.Revision > 0, Enabled: b.Enabled, Status: connectionStatus(a, b, definition), RuntimeID: a.RuntimeID, Provider: a.Provider, DaemonID: a.DaemonID, CanEdit: a.CanEdit && !a.Archived, SelectedAccountID: b.SelectedAccountID, Accounts: accounts, Tools: []Tool{}, SkillCount: len(definition.Skills)}
	if out.Status == "unsupported" {
		out.Reason = a.UnsupportedReason
		if out.Reason == "" {
			out.Reason = "daemon_update_required"
		}
	}
	if a.Foreign {
		out.Status = "shared_unavailable"
		out.CanEdit = false
		out.Accounts = []Account{}
		out.SelectedAccountID = ""
		if account, ok := selected(b); ok {
			out.ToolCount = len(account.Tools)
		}
		return out
	}
	if account, ok := selected(b); ok {
		out.ToolCount = len(account.Tools)
		if out.Status == "needs_authorization" && account.ErrorCode != "" {
			out.Reason = account.ErrorCode
		}
		for _, tool := range account.Tools {
			tool.Enabled = b.EnabledTools == nil || contains(b.EnabledTools, tool.Name)
			out.Tools = append(out.Tools, tool)
		}
	}
	return out
}
func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
func (s *Service) registry() *appcatalog.Registry {
	if s.Registry != nil {
		return s.Registry
	}
	return appcatalog.DefaultRegistry()
}
func (s *Service) Views(ctx context.Context, a AgentContext) ([]AppView, error) {
	out := []AppView{}
	for _, definition := range s.registry().List() {
		b, err := s.binding(ctx, a, definition.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, s.view(a, b, definition))
	}
	return out, nil
}
func (s *Service) writable(a AgentContext) error {
	if !a.CanEdit || a.Foreign {
		return problem(403, "forbidden")
	}
	if a.Archived {
		return problem(409, "agent_archived")
	}
	return nil
}
func (s *Service) ready(a AgentContext) error {
	if err := s.writable(a); err != nil {
		return err
	}
	if a.RuntimeID == "" {
		return problem(409, "runtime_required")
	}
	if !a.RuntimeSupported {
		return problem(409, "runtime_unsupported")
	}
	if !a.RuntimeOnline {
		return problem(409, "runtime_offline")
	}
	return nil
}
func (s *Service) connectorReady(a AgentContext, authorizer string) error {
	if err := s.ready(a); err != nil {
		return err
	}
	if !authorizationSupported(a, authorizer) {
		return problem(409, "daemon_update_required")
	}
	return nil
}

func authorizationSupported(a AgentContext, authorizer string) bool {
	if authorizer == protocol.AgentAppManagedCodex {
		return a.ConnectorSelectionSupported
	}
	return !managedAuthorization(authorizer) || a.NativeConnectorSupported
}
func command(a AgentContext, action, app, account, operation string) protocol.AgentAppCommand {
	return protocol.AgentAppCommand{Action: action, PluginID: app, AgentID: a.AgentID, RuntimeID: a.RuntimeID, Provider: a.Provider, AccountID: account, OperationID: operation}
}
func terminal(status string) bool {
	return status == "connected" || status == "failed" || status == "cancelled" || status == "expired"
}
func (s *Service) apply(op *Operation, result protocol.AgentAppResult) {
	op.Status = result.Status
	if op.Status == "busy" {
		op.Status = "failed"
		result.ErrorCode = "runtime_busy"
	}
	op.AuthorizationURL = result.AuthorizationURL
	op.ErrorCode = result.ErrorCode
	switch op.Status {
	case "pending", "awaiting_authorization", "connected", "failed", "cancelled", "expired":
	default:
		op.Status = "failed"
		op.ErrorCode = "invalid_runtime_response"
	}
	if terminal(op.Status) {
		op.AuthorizationURL = ""
	}
}
func (s *Service) Poll(ctx context.Context, r *http.Request, id, callback string) (Operation, error) {
	s.mu.Lock()
	state, ok := s.operations[id]
	s.mu.Unlock()
	if !ok {
		return Operation{}, problem(404, "operation_not_found")
	}
	if callback == "" && !state.mu.TryLock() {
		a, err := s.Host.Agent(ctx, r, state.op.AgentID, true)
		if err != nil {
			return Operation{}, err
		}
		if a.UserID != state.op.ActorID {
			return Operation{}, problem(404, "operation_not_found")
		}
		s.mu.Lock()
		snapshot := state.public
		s.mu.Unlock()
		return snapshot, nil
	}
	if callback != "" {
		state.mu.Lock()
	}
	defer state.mu.Unlock()
	defer s.finish(state)
	op := &state.op
	a, err := s.Host.Agent(ctx, r, op.AgentID, true)
	if err != nil {
		return Operation{}, err
	}
	if a.UserID != op.ActorID {
		return Operation{}, problem(404, "operation_not_found")
	}
	if s.cancelled(state) {
		cancelOperation(op)
		return *op, nil
	}
	if terminal(op.Status) {
		return *op, nil
	}
	if !sameTarget(a, op.Target) || a.Archived {
		op.Status = "cancelled"
		op.AuthorizationURL = ""
		op.ErrorCode = "runtime_changed"
		s.cleanup(op)
		return *op, nil
	}
	if time.Now().After(op.ExpiresAt) {
		op.Status = "expired"
		op.AuthorizationURL = ""
		s.cleanup(op)
		return *op, nil
	}
	if err = s.ready(a); err != nil {
		return Operation{}, err
	}
	action := "connect_poll"
	if callback != "" {
		action = "connect_callback"
	}
	cmd := operationCommand(op, action)
	cmd.CallbackURL = callback
	var result protocol.AgentAppResult
	if state.callbackResult != nil {
		result = *state.callbackResult
		state.callbackResult = nil
	} else {
		result, err = s.Host.Command(ctx, a, cmd)
	}
	if err != nil {
		return Operation{}, problem(503, "runtime_unavailable")
	}
	fresh, err := s.Host.Agent(ctx, r, op.AgentID, true)
	if err != nil || !sameTarget(a, fresh) || fresh.Archived || s.cancelled(state) {
		op.Status = "cancelled"
		op.AuthorizationURL = ""
		op.ErrorCode = "runtime_changed"
		s.cleanup(op)
		return *op, nil
	}
	if callback != "" && result.ErrorCode == "invalid_callback" {
		return Operation{}, problem(400, "invalid_callback")
	}
	if callback == "" {
		result = s.retryAuthorizationStartup(ctx, state, result)
	}
	s.apply(op, result)
	s.indexCallback(state)
	if op.Status == "connected" {
		if result.GrantID != operationCommand(op, "connect_poll").OperationID {
			op.Status = "failed"
			op.ErrorCode = "authorization_changed"
			return *op, nil
		}
		unlock := s.lockBinding(a, op.AppID)
		defer unlock()
		if s.cancelled(state) {
			cancelOperation(op)
			return *op, nil
		}
		b, err := s.binding(ctx, a, op.AppID)
		if err != nil {
			return Operation{}, err
		}
		if b.Revision != op.BindingRevision {
			op.Status = "failed"
			op.ErrorCode = "binding_changed"
			s.cleanup(op)
			return *op, nil
		}
		previous := b
		previous.Accounts = append([]Account{}, b.Accounts...)
		if b.EnabledTools != nil {
			previous.EnabledTools = append([]string{}, b.EnabledTools...)
		}
		label := op.Label
		if label == "" && result.AccountName != "" {
			label = result.AccountName
		}
		if label == "" {
			label = "default"
		}
		account := Account{AuthorizationProvider: op.AuthorizationProvider, GrantID: result.GrantID, OwnerID: a.OwnerID, ID: op.AccountID, Label: label, RuntimeID: op.ScopeRuntimeID, DaemonID: a.DaemonID, Provider: op.ScopeProvider, Status: "connected", ConnectedAt: time.Now(), Tools: []Tool{}, ResourceCount: result.ResourceCount}
		for _, tool := range result.Tools {
			account.Tools = append(account.Tools, Tool{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema, Enabled: true})
		}
		replaced := false
		for i, old := range b.Accounts {
			if old.ID == b.SelectedAccountID {
				b.Accounts[i].EnabledTools = b.EnabledTools
				old.EnabledTools = b.EnabledTools
			}
			if old.ID != account.ID {
				continue
			}
			account.EnabledTools = old.EnabledTools
			if account.EnabledTools == nil {
				account.EnabledTools = []string{}
				for _, tool := range old.Tools {
					account.EnabledTools = append(account.EnabledTools, tool.Name)
				}
			}
			available := map[string]bool{}
			for _, tool := range account.Tools {
				available[tool.Name] = true
			}
			retained := []string{}
			for _, name := range account.EnabledTools {
				if available[name] {
					retained = append(retained, name)
				}
			}
			account.EnabledTools = retained
			b.Accounts[i] = account
			replaced = true
		}
		if !replaced {
			b.Accounts = append(b.Accounts, account)
		}
		b.EnabledTools = account.EnabledTools
		b.SelectedAccountID = account.ID
		b.Enabled = true
		if err = s.Store.Save(ctx, b, b.Revision); err != nil {
			op.Status = "failed"
			op.ErrorCode = "binding_changed"
			s.cleanup(op)
			return *op, nil
		}
		if s.cancelled(state) {
			// A runtime change may commit while the binding write is in flight.
			// Restore only this write's revision, never a subsequent user's update.
			if previous.Revision == 0 {
				b.Revision++
				_ = s.Store.Delete(ctx, b)
			} else {
				_ = s.Store.Save(ctx, previous, b.Revision+1)
			}
			cancelOperation(op)
			s.cleanupAsync(op)
			return *op, nil
		}

	}
	return *op, nil
}
func (s *Service) cleanup(op *Operation) {
	s.cleanupCommand(op.Target, operationCommand(op, "disconnect"))
}
func (s *Service) cleanupAsync(op *Operation) {
	go s.cleanupCommand(op.Target, operationCommand(op, "disconnect"))
}
func (s *Service) cleanupCommand(target AgentContext, command protocol.AgentAppCommand) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = s.Host.Command(ctx, target, command)
}
func (s *Service) RuntimeChanged(agent string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, state := range s.operations {
		if state.op.AgentID == agent && state.pending {
			state.cancelled = true
			state.pending = false
			cancelOperation(&state.public)
			s.cleanupAsync(&state.op)
		}
	}
}
func (s *Service) Update(ctx context.Context, a AgentContext, app, kind string, enabled bool, tools []string, accountID string) (AppView, error) {
	if err := s.writable(a); err != nil {
		return AppView{}, err
	}
	unlock := s.lockBinding(a, app)
	defer unlock()
	b, err := s.binding(ctx, a, app)
	if err != nil {
		return AppView{}, err
	}
	if b.Revision == 0 {
		return AppView{}, problem(404, "app_not_connected")
	}
	switch kind {
	case "enabled":
		if enabled {
			if err := s.ready(a); err != nil {
				return AppView{}, err
			}
			account, ok := selected(b)
			if !ok || !sameRuntime(account, a) {
				return AppView{}, problem(409, "runtime_changed")
			}
			if account.OwnerID != a.OwnerID {
				return AppView{}, problem(409, "app_owner_changed")
			}
			if err := s.connectorReady(a, accountAuthorizationProvider(account)); err != nil {
				return AppView{}, err
			}
		}
		b.Enabled = enabled
	case "account":
		var found bool
		for _, account := range b.Accounts {
			if account.ID == accountID {
				if account.OwnerID != a.OwnerID {
					return AppView{}, problem(409, "app_owner_changed")
				}
				found = true
				if !sameRuntime(account, a) {
					return AppView{}, problem(409, "runtime_changed")
				}
			}
		}
		if !found {
			return AppView{}, problem(404, "account_not_found")
		}
		for i, account := range b.Accounts {
			if account.ID == b.SelectedAccountID {
				b.Accounts[i].EnabledTools = b.EnabledTools
			}
		}
		b.SelectedAccountID = accountID
		for _, account := range b.Accounts {
			if account.ID == accountID {
				b.EnabledTools = account.EnabledTools
			}
		}

	case "tools":
		account, ok := selected(b)
		if !ok {
			return AppView{}, problem(409, "account_required")
		}
		names := map[string]bool{}
		for _, tool := range account.Tools {
			names[tool.Name] = true
		}
		seenTools := map[string]bool{}
		for _, name := range tools {
			if !names[name] || seenTools[name] {
				return AppView{}, problem(400, "unknown_tool")
			}
			seenTools[name] = true
		}
		b.EnabledTools = append([]string{}, tools...)
		for i := range b.Accounts {
			if b.Accounts[i].ID == b.SelectedAccountID {
				b.Accounts[i].EnabledTools = append([]string{}, tools...)
			}
		}
	default:
		return AppView{}, problem(400, "invalid_update")
	}
	if err = s.Store.Save(ctx, b, b.Revision); err != nil {
		return AppView{}, err
	}
	b.Revision++
	return s.view(a, b, func() appcatalog.Definition { d, _ := s.registry().Lookup(app); return d }()), nil
}
func (s *Service) Remove(ctx context.Context, a AgentContext, app, accountID string) error {
	if err := s.writable(a); err != nil {
		return err
	}
	unlock := s.lockBinding(a, app)
	defer unlock()
	b, err := s.binding(ctx, a, app)
	if err != nil {
		return err
	}
	if b.Revision == 0 {
		return problem(404, "app_not_connected")
	}
	targets := []Account{}
	for _, account := range b.Accounts {
		if accountID == "" || account.ID == accountID {
			targets = append(targets, account)
		}
	}
	if len(targets) == 0 {
		return problem(404, "account_not_found")
	}
	// Remote credential removal is not transactional. Persist each successful
	// removal before continuing so a later busy runtime cannot leave a false
	// connected account in the database.
	for _, account := range targets {
		if account.OwnerID != a.OwnerID {
			return problem(409, "app_owner_changed")
		}
		if !sameRuntime(account, a) {
			return problem(409, "runtime_changed")
		}
		result, err := s.Host.Command(ctx, a, accountCommand(a, account, "disconnect", app))
		if err != nil {
			return problem(503, "runtime_unavailable")
		}
		if result.ErrorCode != "" {
			if result.ErrorCode == "busy" {
				return problem(409, "runtime_busy")
			}
			return problem(409, result.ErrorCode)
		}
		remaining := []Account{}
		for _, other := range b.Accounts {
			if other.ID != account.ID {
				remaining = append(remaining, other)
			}
		}
		if len(remaining) == 0 {
			return s.Store.Delete(ctx, b)
		}
		b.Accounts = remaining
		if b.SelectedAccountID == account.ID {
			b.SelectedAccountID = ""
			b.Enabled = false
		}
		if err := s.Store.Save(ctx, b, b.Revision); err != nil {
			return err
		}
		b.Revision++
	}
	return nil
}

func (s *Service) ResolveTaskBindings(ctx context.Context, workspace, agent, runtime, daemon, provider string, owner ...string) ([]TaskBinding, error) {
	bindings, warnings, err := s.PlanTaskBindings(ctx, workspace, agent, runtime, daemon, provider, owner...)
	if err != nil {
		return nil, err
	}
	if len(warnings) > 0 {
		return nil, problem(409, warnings[0].Code)
	}
	return bindings, nil
}
func (s *Service) resolveTaskBinding(b Binding, agent, runtime, daemon, provider string, owner ...string) (TaskBinding, error) {
	a, ok := selected(b)
	if !ok || a.Status != "connected" {
		return TaskBinding{}, problem(409, "app_needs_authorization")
	}
	if managedAuthorization(accountAuthorizationProvider(a)) && (len(owner) == 0 || owner[0] == "" || a.OwnerID == "") {
		return TaskBinding{}, problem(409, "app_owner_changed")
	}
	if managedAuthorization(accountAuthorizationProvider(a)) && a.GrantID == "" {
		return TaskBinding{}, problem(409, "app_needs_authorization")
	}
	if len(owner) > 0 && a.OwnerID != owner[0] {
		return TaskBinding{}, problem(409, "app_owner_changed")
	}
	if !sameRuntime(a, AgentContext{RuntimeID: runtime, DaemonID: daemon, Provider: provider}) {
		return TaskBinding{}, problem(409, "app_runtime_changed")
	}
	definition, found := s.registry().Lookup(b.AppID)
	if !found || (len(definition.SupportedProviders) > 0 && !contains(definition.SupportedProviders, provider)) {
		return TaskBinding{}, problem(409, "app_runtime_unsupported")
	}
	tools := b.EnabledTools
	if tools == nil {
		tools = []string{}
		for _, t := range a.Tools {
			tools = append(tools, t.Name)
		}
	}
	binding := TaskBinding{GrantID: a.GrantID, Revision: b.Revision, AppID: b.AppID, AgentID: agent, AccountID: a.ID, RuntimeID: runtime, DaemonID: daemon, Provider: provider, EnabledTools: tools}
	if managedAuthorization(accountAuthorizationProvider(a)) {
		binding.AuthorizationProvider, binding.AuthorizationRuntimeID = accountAuthorizationProvider(a), a.RuntimeID
	}
	return binding, nil
}
func errorStatus(err error) (int, string) {
	var e *APIError
	if errors.As(err, &e) {
		return e.Status, e.Code
	}
	return 500, "agent_app_unavailable"
}

func (s *Service) GetSkills(ctx context.Context, app string) ([]Skill, error) {
	if !s.known(app) {
		return nil, problem(404, "app_not_found")
	}
	if s.SkillsLoader != nil {
		return s.SkillsLoader(ctx, app)
	}
	return s.Skills[app], nil
}

// ValidateTaskBindings fences a queued snapshot against changed tool grants,
// account selection, uninstall, disablement, or runtime changes at task start.
func (s *Service) ValidateTaskBindings(ctx context.Context, workspace, agent, runtime, daemon, provider string, expected []TaskBinding, owner ...string) error {
	current, _, err := s.PlanTaskBindings(ctx, workspace, agent, runtime, daemon, provider, owner...)
	if err != nil {
		return err
	}
	if len(current) < len(expected) {
		return problem(409, "app_binding_changed")
	}
	seen := map[string]bool{}
	for _, wanted := range expected {
		if seen[wanted.AppID] {
			return problem(409, "app_binding_changed")
		}
		seen[wanted.AppID] = true
		found := false
		for _, actual := range current {
			if actual.AuthorizationProvider == wanted.AuthorizationProvider && actual.AuthorizationRuntimeID == wanted.AuthorizationRuntimeID && actual.GrantID == wanted.GrantID && actual.AgentID == wanted.AgentID && sameTools(actual.EnabledTools, wanted.EnabledTools) && actual.AppID == wanted.AppID && actual.AccountID == wanted.AccountID && actual.Revision == wanted.Revision && actual.RuntimeID == wanted.RuntimeID && actual.Provider == wanted.Provider && actual.DaemonID == wanted.DaemonID {
				found = true
				break
			}
		}
		if !found {
			return problem(409, "app_binding_changed")
		}
	}
	return nil
}

func sameTools(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]bool{}
	for _, v := range a {
		if seen[v] {
			return false
		}
		seen[v] = true
	}
	for _, v := range b {
		if !seen[v] {
			return false
		}
		delete(seen, v)
		delete(seen, v)
	}
	return len(seen) == 0
}

func (s *Service) indexCallback(state *operationState) {
	u, err := url.Parse(state.op.AuthorizationURL)
	if err != nil {
		return
	}
	value := u.Query().Get("state")
	if value == "" {
		return
	}
	s.mu.Lock()
	state.callbackKey = sha256.Sum256([]byte(value))
	s.mu.Unlock()
}

// Refresh is an explicit health check. Ordinary GETs never launch native CLIs.
func (s *Service) Refresh(ctx context.Context, a AgentContext, app string) (AppView, error) {
	if err := s.ready(a); err != nil {
		return AppView{}, err
	}
	unlock := s.lockBinding(a, app)
	defer unlock()
	b, err := s.binding(ctx, a, app)
	if err != nil {
		return AppView{}, err
	}
	account, ok := selected(b)
	if !ok {
		return AppView{}, problem(404, "account_not_found")
	}
	if !sameRuntime(account, a) {
		return AppView{}, problem(409, "runtime_changed")
	}
	if account.OwnerID != a.OwnerID {
		return AppView{}, problem(409, "app_owner_changed")
	}
	if err := s.connectorReady(a, accountAuthorizationProvider(account)); err != nil {
		return AppView{}, err
	}
	result, err := s.Host.Command(ctx, a, accountCommand(a, account, "catalog", app))
	if err != nil {
		return AppView{}, err
	}
	if err = s.Host.ValidateTarget(ctx, a); err != nil {
		return AppView{}, err
	}
	switch result.ErrorCode {
	case "busy", "account_busy":
		return AppView{}, problem(409, "runtime_busy")
	case "reauthorization_required", "credential_recovery_required", "native_start_failed":
		account.Status = "needs_authorization"
		account.ErrorCode = result.ErrorCode
	case "":
		if result.Status != "connected" {
			return AppView{}, problem(503, "runtime_unavailable")
		}
		if result.GrantID != account.GrantID {
			return AppView{}, problem(409, "authorization_changed")
		}
		allowed := b.EnabledTools
		if allowed == nil {
			allowed = []string{}
			for _, t := range account.Tools {
				allowed = append(allowed, t.Name)
			}
		}
		available := map[string]bool{}
		account.Tools = []Tool{}
		for _, t := range result.Tools {
			available[t.Name] = true
			account.Tools = append(account.Tools, Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema, Enabled: true})
		}
		b.EnabledTools = []string{}
		for _, name := range allowed {
			if available[name] {
				b.EnabledTools = append(b.EnabledTools, name)
			}
		}
		account.EnabledTools = b.EnabledTools
		account.Status = "connected"
		account.ErrorCode = ""
		account.ResourceCount = result.ResourceCount
	default:
		return AppView{}, problem(503, result.ErrorCode)
	}
	for i, old := range b.Accounts {
		if old.ID == account.ID {
			b.Accounts[i] = account
		}
	}
	if err = s.Store.Save(ctx, b, b.Revision); err != nil {
		return AppView{}, err
	}
	b.Revision++
	definition, _ := s.registry().Lookup(app)
	return s.view(a, b, definition), nil
}

// publicOperation never includes internal actor or native-account identities.
func publicOperation(op Operation) Operation {
	return Operation{AuthorizationProvider: op.AuthorizationProvider, ID: op.ID, AgentID: op.AgentID, AppID: op.AppID, Status: op.Status, AuthorizationURL: op.AuthorizationURL, ErrorCode: op.ErrorCode, ExpiresAt: op.ExpiresAt, AutomaticCallback: op.AutomaticCallback}
}

// Retain terminal results for polling until capacity is needed. Evict only
// history, never a pending authorization or its durable account credentials.
func (s *Service) reserveOperationLocked() bool {
	for len(s.operations) >= maxOperations {
		var oldestID string
		var oldestExpiry time.Time
		for id, state := range s.operations {
			if state.pending || !terminal(state.public.Status) {
				continue
			}
			if oldestID == "" || state.op.ExpiresAt.Before(oldestExpiry) {
				oldestID, oldestExpiry = id, state.op.ExpiresAt
			}
		}
		if oldestID == "" {
			return false
		}
		delete(s.operations, oldestID)
	}
	return true
}

// recoverOperationLocked inspects only immutable identifiers and snapshots
// protected by the map lock. Never acquire an operation lock here: an existing
// command may be waiting on a native process while holding that lock.
func (s *Service) recoverOperationLocked(a AgentContext, app string) (Operation, bool, error) {
	for id, existing := range s.operations {
		if time.Now().After(existing.op.ExpiresAt) {
			pending := existing.pending
			existing.cancelled = true
			existing.pending = false
			delete(s.operations, id)
			// Expiring the ephemeral success record must not revoke its durable account.
			if pending {
				s.cleanupAsync(&existing.op)
			}
			continue
		}
		if existing.op.AgentID != a.AgentID || existing.op.AppID != app || !existing.pending {
			continue
		}
		if !sameTarget(existing.op.Target, a) {
			existing.cancelled = true
			existing.pending = false
			cancelOperation(&existing.public)
			s.cleanupAsync(&existing.op)
			continue
		}
		if existing.op.ActorID != a.UserID {
			return Operation{}, false, problem(409, "connection_in_progress")
		}
		if err := s.connectorReady(a, existing.op.AuthorizationProvider); err != nil {
			return Operation{}, false, err
		}
		return existing.public, true, nil
	}
	return Operation{}, false, nil
}

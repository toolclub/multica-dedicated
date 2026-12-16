package agentapps

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (s *Service) Start(ctx context.Context, a AgentContext, app, label string, accountIDs ...string) (Operation, error) {
	return s.start(ctx, a, app, label, false, accountIDs...)
}
func (s *Service) StartAsync(ctx context.Context, a AgentContext, app, label string, accountIDs ...string) (Operation, error) {
	return s.start(ctx, a, app, label, true, accountIDs...)
}
func (s *Service) start(ctx context.Context, a AgentContext, app, label string, async bool, accountIDs ...string) (Operation, error) {
	if err := s.ready(a); err != nil {
		return Operation{}, err
	}
	definition, known := s.registry().Lookup(app)
	if !known {
		return Operation{}, problem(404, "app_not_found")
	}
	if a.ApplicationSupport != nil && !a.ApplicationSupport[app] {
		return Operation{}, problem(409, "daemon_update_required")
	}
	authorizer := authorizationProvider(definition, a.Provider)
	if !managedAuthorization(authorizer) && authorizer != "codex" {
		return Operation{}, problem(409, "authorization_provider_unsupported")
	}
	scopeRuntimeID, scopeProvider := a.RuntimeID, a.Provider
	s.mu.Lock()
	recovered, found, recoverErr := s.recoverOperationLocked(a, app)
	s.mu.Unlock()
	if found || recoverErr != nil {
		return recovered, recoverErr
	}
	b, err := s.binding(ctx, a, app)
	if err != nil {
		return Operation{}, err
	}
	if len(b.Accounts) >= 16 && (len(accountIDs) == 0 || accountIDs[0] == "") {
		return Operation{}, problem(409, "account_limit")
	}
	accountID := uuid.NewString()
	if len(accountIDs) > 0 && accountIDs[0] != "" {
		found := false
		for _, account := range b.Accounts {
			if account.ID == accountIDs[0] {
				if account.OwnerID != a.OwnerID {
					return Operation{}, problem(409, "app_owner_changed")
				}
				if !sameRuntime(account, a) {
					return Operation{}, problem(409, "runtime_changed")
				}
				accountID = account.ID
				authorizer = accountAuthorizationProvider(account)
				scopeRuntimeID, scopeProvider = account.RuntimeID, account.Provider
				if label == "" {
					label = account.Label
				}
				found = true
			}
		}
		if !found {
			return Operation{}, problem(404, "account_not_found")
		}
	}
	if err := s.connectorReady(a, authorizer); err != nil {
		return Operation{}, err
	}
	op := &Operation{AuthorizationProvider: authorizer, ScopeRuntimeID: scopeRuntimeID, ScopeProvider: scopeProvider, ID: uuid.NewString(), AgentID: a.AgentID, AppID: app, Status: "pending", ExpiresAt: time.Now().Add(5 * time.Minute), ActorID: a.UserID, Target: a, AccountID: accountID, Label: label, BindingRevision: b.Revision}
	state := &operationState{op: *op, pending: true}
	s.mu.Lock()
	if recovered, found, recoverErr := s.recoverOperationLocked(a, app); found || recoverErr != nil {
		s.mu.Unlock()
		return recovered, recoverErr
	}
	if !s.reserveOperationLocked() {
		s.mu.Unlock()
		return Operation{}, problem(429, "too_many_operations")
	}
	op.AutomaticCallback = s.CallbackBaseURL != ""
	state.op.AutomaticCallback = op.AutomaticCallback
	state.public = publicOperation(state.op)
	s.operations[op.ID] = state
	initial := state.public
	s.mu.Unlock()
	execute := func(ctx context.Context) (Operation, error) {
		state.mu.Lock()
		defer state.mu.Unlock()
		defer s.finish(state)
		result, err := func() (Operation, error) {
			op = &state.op
			if a.ConnectorSelectionSupported && (len(accountIDs) == 0 || accountIDs[0] == "") && definition.AuthorizationProviders[a.Provider] == "" && len(definition.AuthorizationFallbacks) > 0 {
				probe := command(a, "select_authorizer", app, "", "")
				probe.AuthorizationCandidates = append([]string{authorizer}, definition.AuthorizationFallbacks...)
				result, err := s.Host.Command(ctx, a, probe)
				if err != nil {
					return Operation{}, err
				}
				if result.ErrorCode == "authorizer_install_required" {
					return Operation{}, problem(409, result.ErrorCode)
				}
				if result.Status != "available" || !contains(probe.AuthorizationCandidates, result.AuthorizationProvider) {
					return Operation{}, problem(503, "runtime_unavailable")
				}
				authorizer = result.AuthorizationProvider
				s.mu.Lock()
				op.AuthorizationProvider = authorizer
				s.mu.Unlock()
				state.fallbackProviders = providersAfter(probe.AuthorizationCandidates, authorizer)
			}

			cmd := operationCommand(op, "connect_start")
			if op.AutomaticCallback {
				cmd.OAuthRedirectURI = strings.TrimRight(s.CallbackBaseURL, "/") + "/callback"
			}
			result, err := s.Host.Command(ctx, a, cmd)
			if err != nil {
				op.Status = "failed"
				op.ErrorCode = "runtime_unavailable"
				return *op, nil
			}
			if s.cancelled(state) {
				cancelOperation(op)
				s.cleanupAsync(op)
				return *op, nil
			}
			result = s.retryAuthorizationStartup(ctx, state, result)
			s.apply(op, result)
			s.indexCallback(state)
			if op.Status == "connected" {
				op.Status = "pending"
			}
			return *op, nil
		}()
		if err != nil {
			_, state.op.ErrorCode = errorStatus(err)
			state.op.Status = "failed"
		}
		return result, err
	}
	if async {
		background, cancel := context.WithDeadline(context.WithoutCancel(ctx), op.ExpiresAt)
		go func() { defer cancel(); _, _ = execute(background) }()
		return initial, nil
	}
	return execute(ctx)
}
func providersAfter(providers []string, selected string) []string {
	for i, provider := range providers {
		if provider == selected {
			return append([]string(nil), providers[i+1:]...)
		}
	}
	return nil
}

func startupFailure(result protocol.AgentAppResult) bool {
	if result.Status != "failed" {
		return false
	}
	switch result.ErrorCode {
	case "authorizer_unavailable", "native_start_failed", "native_process_exited", "native_oauth_unsupported", "authorization_unavailable", "oauth_client_registration_denied", "native_request_failed", "native_request_expired":
		return true
	default:
		return false
	}
}

// Only a fresh account can change native clients, and only before a consent URL
// is exposed. Each native attempt has its own ID while the browser keeps polling
// one stable operation. Cleanup must finish before starting the next client.
func (s *Service) retryAuthorizationStartup(ctx context.Context, state *operationState, result protocol.AgentAppResult) protocol.AgentAppResult {
	op := &state.op
	if op.AuthorizationURL != "" || result.AuthorizationURL != "" || state.callbackUsed {
		state.fallbackProviders = nil
		return result
	}
	for len(state.fallbackProviders) > 0 && startupFailure(result) && ctx.Err() == nil {
		if time.Now().After(op.ExpiresAt) {
			return protocol.AgentAppResult{Status: "expired", ErrorCode: "authorization_expired"}
		}
		cleanup, err := s.Host.Command(ctx, op.Target, operationCommand(op, "disconnect"))
		if err != nil || cleanup.Status != "disconnected" {
			return protocol.AgentAppResult{Status: "failed", ErrorCode: "native_process_cleanup_failed"}
		}
		probe := command(op.Target, "select_authorizer", op.AppID, "", "")
		probe.AuthorizationCandidates = state.fallbackProviders
		selection, err := s.Host.Command(ctx, op.Target, probe)
		if err != nil || selection.Status != "available" || !contains(probe.AuthorizationCandidates, selection.AuthorizationProvider) {
			state.fallbackProviders = nil
			return result
		}
		if s.cancelled(state) || s.Host.ValidateTarget(ctx, op.Target) != nil {
			return protocol.AgentAppResult{Status: "cancelled", ErrorCode: "runtime_changed"}
		}
		state.fallbackProviders = providersAfter(state.fallbackProviders, selection.AuthorizationProvider)
		s.mu.Lock()
		op.AuthorizationProvider = selection.AuthorizationProvider
		op.NativeOperationID = uuid.NewString()
		s.mu.Unlock()
		start := operationCommand(op, "connect_start")
		if op.AutomaticCallback {
			start.OAuthRedirectURI = strings.TrimRight(s.CallbackBaseURL, "/") + "/callback"
		}
		result, err = s.Host.Command(ctx, op.Target, start)
		if err != nil {
			return protocol.AgentAppResult{Status: "failed", ErrorCode: "runtime_unavailable"}
		}
		if s.cancelled(state) {
			s.cleanupAsync(op)
			return protocol.AgentAppResult{Status: "cancelled", ErrorCode: "runtime_changed"}
		}
		if result.AuthorizationURL != "" {
			state.fallbackProviders = nil
			return result
		}
	}
	return result
}

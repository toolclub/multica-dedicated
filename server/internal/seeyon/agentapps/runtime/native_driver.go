package appsruntime

import (
	"context"
	"encoding/json"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Native clients retain their own registration identity and token refresh.
// The opaque credential document is private runtime state, never wire data.
type nativeAccountDriver interface {
	Open(ctx context.Context, executable, dir string, app adapter, credentials json.RawMessage) (nativeAccountClient, error)
}

type nativeLogin struct {
	AuthorizationURL string
}

type nativeAccountClient interface {
	Login(ctx context.Context, redirect string) (nativeLogin, error)
	CompleteLogin(ctx context.Context, callbackURL string) error
	Catalog(ctx context.Context) (protocol.AgentAppResult, error)
	CallTool(ctx context.Context, name string, arguments json.RawMessage) (json.RawMessage, error)
	// Credentials must remain readable after Close has stopped all native
	// writers, so the final refreshed grant can be durably saved.
	Credentials() (json.RawMessage, error)
	Close()
}

func commandAuthorizationProvider(command protocol.AgentAppCommand) string {
	if command.AuthorizationProvider != "" {
		return command.AuthorizationProvider
	}
	return command.Provider
}

func commandAuthorizationRuntime(command protocol.AgentAppCommand) string {
	if command.AuthorizationRuntimeID != "" {
		return command.AuthorizationRuntimeID
	}
	return command.RuntimeID
}

func bindingAuthorizationProvider(binding protocol.AgentAppTaskBinding) string {
	if binding.AuthorizationProvider != "" {
		return binding.AuthorizationProvider
	}
	return binding.Provider
}

func accountDrivers() map[string]nativeAccountDriver {
	return map[string]nativeAccountDriver{
		"claude":                      claudeAccountDriver{},
		"opencode":                    opencodeAccountDriver{},
		protocol.AgentAppManagedCodex: codexAccountDriver{},
	}
}

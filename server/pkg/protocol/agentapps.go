package protocol

import "encoding/json"

const DaemonCapabilityAgentAppsV2 = "seeyon-agent-apps-v2"
const DaemonCapabilityAgentAppConnectorsV1 = "seeyon-agent-app-connectors-v1"
const DaemonCapabilityAgentAppConnectorSelectionV1 = "seeyon-agent-app-connector-selection-v1"
const AgentAppManagedCodex = "codex-managed"

func AgentAppCapability(provider string) string {
	switch provider {
	case "codex":
		return DaemonCapabilityAgentAppsV2
	case AgentAppManagedCodex:
		return DaemonCapabilityAgentAppConnectorSelectionV1
	case "":
		return ""
	default:
		return DaemonCapabilityAgentAppConnectorsV1
	}
}

// AgentAppCommand contains identifiers and public configuration only. A callback
// URL is transient sensitive input and must never be logged or persisted.
type AgentAppCommand struct {
	AuthorizationCandidates []string `json:"authorization_candidates,omitempty"`
	AuthorizationRuntimeID  string   `json:"authorization_runtime_id,omitempty"`
	AuthorizationProvider   string   `json:"authorization_provider,omitempty"`
	Action                  string   `json:"action"`
	PluginID                string   `json:"plugin_id"`
	AgentID                 string   `json:"agent_id"`
	RuntimeID               string   `json:"runtime_id"`
	Provider                string   `json:"provider"`
	AccountID               string   `json:"account_id"`
	OperationID             string   `json:"operation_id,omitempty"`
	CallbackURL             string   `json:"callback_url,omitempty"`
	OAuthRedirectURI        string   `json:"oauth_redirect_uri,omitempty"`
	EnabledTools            []string `json:"enabled_tools,omitempty"`
}

type AgentAppTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	Enabled     bool            `json:"enabled"`
}

type AgentAppResult struct {
	AuthorizationProvider string         `json:"authorization_provider,omitempty"`
	GrantID               string         `json:"grant_id,omitempty"`
	Status                string         `json:"status"`
	ErrorCode             string         `json:"error_code,omitempty"`
	AuthorizationURL      string         `json:"authorization_url,omitempty"`
	RedirectURI           string         `json:"redirect_uri,omitempty"`
	ExpiresAt             string         `json:"expires_at,omitempty"`
	AccountName           string         `json:"account_name,omitempty"`
	Tools                 []AgentAppTool `json:"tools,omitempty"`
	ResourceCount         int            `json:"resource_count,omitempty"`
}

// AgentAppTaskBinding is resolved against the current agent/runtime by the
// server at claim time. It never carries provider credentials.
type AgentAppTaskBinding struct {
	AuthorizationProvider  string   `json:"authorization_provider,omitempty"`
	AuthorizationRuntimeID string   `json:"authorization_runtime_id,omitempty"`
	GrantID                string   `json:"grant_id"`
	PluginID               string   `json:"plugin_id"`
	AgentID                string   `json:"agent_id"`
	RuntimeID              string   `json:"runtime_id"`
	Provider               string   `json:"provider"`
	AccountID              string   `json:"account_id"`
	EnabledTools           []string `json:"enabled_tools"`
	Revision               int64    `json:"revision"`
}

type AgentAppSnapshot struct {
	AuthorizationProvider string         `json:"authorization_provider,omitempty"`
	GrantID               string         `json:"grant_id"`
	PluginID              string         `json:"plugin_id"`
	AccountID             string         `json:"account_id"`
	RuntimeID             string         `json:"runtime_id"`
	Provider              string         `json:"provider"`
	AccountName           string         `json:"account_name"`
	Tools                 []AgentAppTool `json:"tools"`
	ResourceCount         int            `json:"resource_count"`
}

type AgentAppCommandEnvelope struct {
	ID      string          `json:"id"`
	Command AgentAppCommand `json:"command"`
}

type AgentAppCommandReport struct {
	Result AgentAppResult `json:"result"`
}

// AgentAppWarning reports an omitted integration without containing account data.
type AgentAppWarning struct {
	PluginID string `json:"plugin_id"`
	Code     string `json:"code"`
}

const DaemonCapabilityAgentAppContextV1 = "seeyon-agent-app-context-v1"

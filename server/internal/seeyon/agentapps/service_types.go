package agentapps

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type AgentContext struct {
	ApplicationSupport          map[string]bool
	OwnerID                     string
	Foreign                     bool
	AgentID                     string
	WorkspaceID                 string
	UserID                      string
	RuntimeID                   string
	DaemonID                    string
	Provider                    string
	UnsupportedReason           string
	RuntimeGeneration           string
	RuntimeOnline               bool
	RuntimeSupported            bool
	NativeConnectorSupported    bool
	ConnectorSelectionSupported bool
	Archived                    bool
	CanEdit                     bool
}

type Host interface {
	ValidateTarget(context.Context, AgentContext) error
	Agent(context.Context, *http.Request, string, bool) (AgentContext, error)
	Command(context.Context, AgentContext, protocol.AgentAppCommand) (protocol.AgentAppResult, error)
}

type Account struct {
	EnabledTools          []string  `json:"enabled_tools"`
	Managed               bool      `json:"managed"`
	AuthorizationProvider string    `json:"authorization_provider,omitempty"`
	GrantID               string    `json:"grant_id"`
	ErrorCode             string    `json:"error_code,omitempty"`
	OwnerID               string    `json:"owner_id"`
	ID                    string    `json:"id"`
	Label                 string    `json:"label"`
	RuntimeID             string    `json:"runtime_id"`
	DaemonID              string    `json:"daemon_id"`
	Provider              string    `json:"provider"`
	Status                string    `json:"status"`
	ConnectedAt           time.Time `json:"connected_at"`
	Tools                 []Tool    `json:"tools,omitempty"`
	ResourceCount         int       `json:"resource_count,omitempty"`
}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	Enabled     bool            `json:"enabled"`
}

type Binding struct {
	WorkspaceID       string    `json:"-"`
	AgentID           string    `json:"-"`
	AppID             string    `json:"-"`
	Revision          int64     `json:"-"`
	Enabled           bool      `json:"enabled"`
	SelectedAccountID string    `json:"selected_account_id"`
	Accounts          []Account `json:"accounts"`
	// A nil list follows the catalog approved at connection, never later tools.
	EnabledTools []string `json:"enabled_tools"`
}

type AppView struct {
	DaemonID          string                `json:"daemon_id"`
	ToolCount         int                   `json:"tool_count"`
	Definition        appcatalog.Definition `json:"definition"`
	Installed         bool                  `json:"installed"`
	Enabled           bool                  `json:"enabled"`
	Status            string                `json:"status"`
	Reason            string                `json:"reason,omitempty"`
	RuntimeID         string                `json:"runtime_id"`
	Provider          string                `json:"provider"`
	CanEdit           bool                  `json:"can_edit"`
	SelectedAccountID string                `json:"selected_account_id"`
	Accounts          []Account             `json:"accounts"`
	Tools             []Tool                `json:"tools"`
	SkillCount        int                   `json:"skill_count"`
}

type Operation struct {
	NativeOperationID     string       `json:"-"`
	AuthorizationProvider string       `json:"authorization_provider,omitempty"`
	ScopeRuntimeID        string       `json:"-"`
	ScopeProvider         string       `json:"-"`
	AutomaticCallback     bool         `json:"automatic_callback"`
	ID                    string       `json:"id"`
	AgentID               string       `json:"agent_id"`
	AppID                 string       `json:"app_id"`
	Status                string       `json:"status"`
	AuthorizationURL      string       `json:"authorization_url,omitempty"`
	ErrorCode             string       `json:"error_code,omitempty"`
	ExpiresAt             time.Time    `json:"expires_at"`
	ActorID               string       `json:"-"`
	Target                AgentContext `json:"-"`
	AccountID             string       `json:"-"`
	Label                 string       `json:"-"`
	BindingRevision       int64        `json:"-"`
}

type Repository interface {
	List(context.Context, string, string) ([]Binding, error)
	Save(context.Context, Binding, int64) error
	Delete(context.Context, Binding) error
}

type TaskBinding struct {
	AuthorizationProvider  string   `json:"authorization_provider,omitempty"`
	AuthorizationRuntimeID string   `json:"authorization_runtime_id,omitempty"`
	GrantID                string   `json:"grant_id"`
	Revision               int64    `json:"revision"`
	AppID                  string   `json:"app_id"`
	AgentID                string   `json:"agent_id"`
	AccountID              string   `json:"account_id"`
	RuntimeID              string   `json:"runtime_id"`
	DaemonID               string   `json:"daemon_id"`
	Provider               string   `json:"provider"`
	EnabledTools           []string `json:"enabled_tools"`
}

package agentsecret

import (
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// This is the single boundary for raw agent and workspace MCP columns. Only
// decrypted values leave these readers, even on a mixed-version deployment.
func (c *Codec) AgentEnv(a db.Agent) ([]byte, error) {
	return c.Read(FieldAgentCustomEnv, a.WorkspaceID, a.CustomEnv, a.CustomEnvSealed)
}
func (c *Codec) AgentArgs(a db.Agent) ([]byte, error) {
	return c.Read(FieldAgentCustomArgs, a.WorkspaceID, a.CustomArgs, a.CustomArgsSealed)
}
func (c *Codec) AgentMCP(a db.Agent) ([]byte, error) {
	return c.Read(FieldAgentMcpConfig, a.WorkspaceID, a.McpConfig, a.McpConfigSealed)
}
func (c *Codec) WorkspaceMCP(a db.WorkspaceMcpServer) ([]byte, error) {
	return c.Read(FieldWorkspaceMcpServerConfig, a.WorkspaceID, a.Config, a.ConfigSealed)
}
func (c *Codec) AgentMCPServer(a db.ListAgentMcpServersRow) ([]byte, error) {
	return c.Read(FieldWorkspaceMcpServerConfig, a.WorkspaceID, a.Config, a.ConfigSealed)
}
func (c *Codec) EnabledServer(a db.ListEnabledAgentMcpServersRow) ([]byte, error) {
	return c.Read(FieldWorkspaceMcpServerConfig, a.WorkspaceID, a.Config, a.ConfigSealed)
}
func (c *Codec) BoundServer(a db.ListEnabledAgentMcpServerConfigsByAgentIDsRow) ([]byte, error) {
	return c.Read(FieldWorkspaceMcpServerConfig, a.WorkspaceID, a.Config, a.ConfigSealed)
}

// Settings is a transient snapshot for variable discovery and sharing
// comparisons. Never serialize the decrypted fields to a user or a log.
type Settings struct {
	ID, WorkspaceID, RuntimeID       pgtype.UUID
	Name, Instructions               string
	Model                            pgtype.Text
	CustomEnv, CustomArgs, McpConfig []byte `json:"-"`
}

func (c *Codec) Settings(a db.Agent) (Settings, error) {
	env, err := c.AgentEnv(a)
	if err != nil {
		return Settings{}, err
	}
	args, err := c.AgentArgs(a)
	if err != nil {
		return Settings{}, err
	}
	mcp, err := c.AgentMCP(a)
	if err != nil {
		return Settings{}, err
	}
	return Settings{ID: a.ID, WorkspaceID: a.WorkspaceID, RuntimeID: a.RuntimeID, Name: a.Name, Instructions: a.Instructions, Model: a.Model, CustomEnv: env, CustomArgs: args, McpConfig: mcp}, nil
}
func (c *Codec) SharedSettings(a db.ListGovernanceSharesForWorkspaceRow) (Settings, error) {
	return c.Settings(db.Agent{ID: a.AgentID, WorkspaceID: a.AgentWorkspaceID, RuntimeID: a.RuntimeID, Name: a.AgentName, Instructions: a.Instructions, CustomEnv: a.CustomEnv, CustomEnvSealed: a.CustomEnvSealed, CustomArgs: a.CustomArgs, CustomArgsSealed: a.CustomArgsSealed, McpConfig: a.McpConfig, McpConfigSealed: a.McpConfigSealed})
}

// Installed agents start with empty settings. Keep all pairs consistent with
// the same write mode as an agent created through the native HTTP endpoint.
func (c *Codec) InitInstalledAgent(p *db.CreateAgentParams) error {
	var err error
	p.CustomEnv, p.CustomEnvSealed, err = c.Write(FieldAgentCustomEnv, p.WorkspaceID, []byte("{}"), []byte("{}"))
	if err != nil {
		return err
	}
	p.CustomArgs, p.CustomArgsSealed, err = c.Write(FieldAgentCustomArgs, p.WorkspaceID, []byte("[]"), []byte("[]"))
	if err != nil {
		return err
	}
	p.McpConfig, p.McpConfigSealed, err = c.Write(FieldAgentMcpConfig, p.WorkspaceID, []byte("{}"), nil)
	return err
}

func (c *Codec) InstalledMCP(a db.Agent, config []byte) (db.SeeyonPlazaPlatformMCPParams, error) {
	plain, sealed, err := c.Write(FieldAgentMcpConfig, a.WorkspaceID, config, nil)
	if err != nil {
		return db.SeeyonPlazaPlatformMCPParams{}, err
	}
	return db.SeeyonPlazaPlatformMCPParams{ID: a.ID, WorkspaceID: a.WorkspaceID, OwnerID: a.OwnerID, McpConfig: plain, McpConfigSealed: sealed}, nil
}

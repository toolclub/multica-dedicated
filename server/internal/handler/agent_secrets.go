package handler

import (
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var (
	agentEnvPlaceholder  = []byte("{}")
	agentArgsPlaceholder = []byte("[]")
)

func logAgentSecretReadFailure(field agentsecret.Field, rowID pgtype.UUID, err error) {
	// err is one of the agentsecret sentinels and never carries row bytes.
	slog.Error("agent secret: cannot open sealed value", "field", string(field), "row_id", uuidToString(rowID), "error", err)
}

// agentCustomEnv returns the agent's custom_env map, never nil. A malformed
// document decodes to an empty map (logged), matching the pre-encryption
// behaviour; a sealed value that cannot be opened is an error.
func (h *Handler) agentCustomEnv(a db.Agent) (map[string]string, error) {
	raw, err := h.AgentSecrets.AgentEnv(a)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldAgentCustomEnv, a.ID, err)
		return nil, err
	}
	out := map[string]string{}
	if len(raw) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		slog.Warn("failed to unmarshal agent custom_env", "agent_id", uuidToString(a.ID), "error", err)
		return map[string]string{}, nil
	}
	if out == nil {
		return map[string]string{}, nil
	}
	return out, nil
}

// agentCustomArgs returns the agent's custom_args list, never nil.
func (h *Handler) agentCustomArgs(a db.Agent) ([]string, error) {
	raw, err := h.AgentSecrets.AgentArgs(a)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldAgentCustomArgs, a.ID, err)
		return nil, err
	}
	var out []string
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			slog.Warn("failed to unmarshal agent custom_args", "agent_id", uuidToString(a.ID), "error", err)
		}
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// agentMcpConfig returns the agent's mcp_config document, nil when unset.
func (h *Handler) agentMcpConfig(a db.Agent) (json.RawMessage, error) {
	raw, err := h.AgentSecrets.AgentMCP(a)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldAgentMcpConfig, a.ID, err)
		return nil, err
	}
	if raw == nil {
		return nil, nil
	}
	return json.RawMessage(raw), nil
}

func mcpServerTransport(id pgtype.UUID, config []byte, err error) string {
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldWorkspaceMcpServerConfig, id, err)
		return "unknown"
	}
	return mcpTransportOf(config)
}

func (h *Handler) workspaceMcpServerTransport(server db.WorkspaceMcpServer) string {
	config, err := h.AgentSecrets.WorkspaceMCP(server)
	return mcpServerTransport(server.ID, config, err)
}
func (h *Handler) agentMcpServerTransport(row db.ListAgentMcpServersRow) string {
	config, err := h.AgentSecrets.AgentMCPServer(row)
	return mcpServerTransport(row.ID, config, err)
}

// boundMcpServerConfig returns the entry of a workspace MCP server bound to
// agentID, as read for a claim.
func (h *Handler) boundMcpServerConfig(agentID pgtype.UUID, server db.ListEnabledAgentMcpServersRow) (json.RawMessage, error) {
	raw, err := h.AgentSecrets.EnabledServer(server)
	if err != nil {
		slog.Error("agent secret: cannot open sealed value",
			"field", agentsecret.FieldWorkspaceMcpServerConfig, "agent_id", uuidToString(agentID), "server", server.Name, "error", err)
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// sealAgentCustomEnv returns the (custom_env, custom_env_sealed) pair to store.
func (h *Handler) sealAgentCustomEnv(workspaceID pgtype.UUID, raw []byte) ([]byte, []byte, error) {
	return h.AgentSecrets.Write(agentsecret.FieldAgentCustomEnv, workspaceID, raw, agentEnvPlaceholder)
}

// sealAgentCustomArgs returns the (custom_args, custom_args_sealed) pair.
func (h *Handler) sealAgentCustomArgs(workspaceID pgtype.UUID, raw []byte) ([]byte, []byte, error) {
	return h.AgentSecrets.Write(agentsecret.FieldAgentCustomArgs, workspaceID, raw, agentArgsPlaceholder)
}

// sealAgentMcpConfig returns the (mcp_config, mcp_config_sealed) pair. A nil
// document stores NULL in both.
func (h *Handler) sealAgentMcpConfig(workspaceID pgtype.UUID, raw []byte) ([]byte, []byte, error) {
	return h.AgentSecrets.Write(agentsecret.FieldAgentMcpConfig, workspaceID, raw, nil)
}

// sealWorkspaceMcpServerConfig returns the (config, config_sealed) pair.
func (h *Handler) sealWorkspaceMcpServerConfig(workspaceID pgtype.UUID, raw []byte) ([]byte, []byte, error) {
	return h.AgentSecrets.Write(agentsecret.FieldWorkspaceMcpServerConfig, workspaceID, raw, nil)
}

// taskRuntimeMcpOverlay opens a task's per-run MCP overlay.
func (h *Handler) taskRuntimeMcpOverlay(task db.AgentTaskQueue, workspaceID pgtype.UUID) (json.RawMessage, error) {
	raw, err := h.AgentSecrets.OpenJSON(agentsecret.FieldTaskRuntimeMcpOverlay, workspaceID, task.RuntimeMcpOverlay)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldTaskRuntimeMcpOverlay, task.ID, err)
		return nil, err
	}
	return json.RawMessage(raw), nil
}

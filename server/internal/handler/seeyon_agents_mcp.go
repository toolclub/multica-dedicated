package handler

import (
	"context"
	"encoding/json"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) seeyonPlazaMCP(ctx context.Context, agent db.Agent) (json.RawMessage, error) {
	rows, err := h.Queries.ListEnabledAgentMcpServers(ctx, agent.ID)
	if err != nil {
		return nil, err
	}
	bindings := make([]WorkspaceMcpBinding, 0, len(rows))
	for _, row := range rows {
		config, err := h.boundMcpServerConfig(agent.ID, row)
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, WorkspaceMcpBinding{Name: row.Name, Config: config})
	}
	raw, err := h.agentMcpConfig(agent)
	if err != nil {
		return nil, err
	}
	return ResolveAgentMcpConfig(bindings, raw)
}

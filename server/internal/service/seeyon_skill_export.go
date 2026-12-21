package service

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
)

// LoadExportableAgentSkills keeps member-only skills available at execution
// time without publishing their bodies or files in a portable agent package.
func (s *TaskService) LoadExportableAgentSkills(ctx context.Context, agentID, workspaceID pgtype.UUID) ([]AgentSkillData, error) {
	rows, err := s.Queries.ListAgentSkills(ctx, agentID)
	if err != nil {
		return nil, err
	}
	visible := rows[:0]
	for _, row := range rows {
		if row.WorkspaceID == workspaceID && row.Visibility == "workspace" {
			visible = append(visible, row)
		}
	}
	if len(visible) == 0 {
		return nil, nil
	}
	return s.skillsWithFiles(ctx, visible)
}

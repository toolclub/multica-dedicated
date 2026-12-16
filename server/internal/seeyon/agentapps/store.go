package agentapps

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type Store struct{ Pool *pgxpool.Pool }

func (s *Store) List(ctx context.Context, workspace, agent string) ([]Binding, error) {
	rows, err := db.New(s.Pool).SeeyonListAgentAppBindings(ctx, db.SeeyonListAgentAppBindingsParams{WorkspaceID: workspace, AgentID: agent})
	if err != nil {
		return nil, err
	}
	out := make([]Binding, 0, len(rows))
	for _, row := range rows {
		var b Binding
		if err = json.Unmarshal(row.Data, &b); err != nil {
			return nil, err
		}
		b.WorkspaceID = workspace
		b.AgentID = agent
		b.AppID = row.AppID
		b.Revision = row.Revision
		out = append(out, b)
	}
	return out, nil
}
func (s *Store) Save(ctx context.Context, b Binding, revision int64) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	workspace, err := util.ParseUUID(b.WorkspaceID)
	if err != nil {
		return problem(400, "invalid_workspace")
	}
	if _, err = q.LockWorkspaceForChatSessionCreate(ctx, workspace); err != nil {
		return problem(404, "workspace_not_found")
	}
	if _, err = q.SeeyonLockAgentForAppBinding(ctx, db.SeeyonLockAgentForAppBindingParams{WorkspaceID: b.WorkspaceID, AgentID: b.AgentID}); err != nil {
		return problem(404, "agent_not_found")
	}
	var n int64
	if revision == 0 {
		n, err = q.SeeyonSaveAgentAppBinding(ctx, db.SeeyonSaveAgentAppBindingParams{WorkspaceID: b.WorkspaceID, AgentID: b.AgentID, AppID: b.AppID, Data: raw, ExpectedRevision: 0})
	} else {
		n, err = q.SeeyonUpdateAgentAppBinding(ctx, db.SeeyonUpdateAgentAppBindingParams{WorkspaceID: b.WorkspaceID, AgentID: b.AgentID, AppID: b.AppID, Data: raw, ExpectedRevision: revision})
	}
	if err != nil {
		return err
	}
	if n != 1 {
		return problem(409, "binding_changed")
	}
	return tx.Commit(ctx)
}
func (s *Store) Delete(ctx context.Context, b Binding) error {
	n, err := db.New(s.Pool).SeeyonDeleteAgentAppBinding(ctx, db.SeeyonDeleteAgentAppBindingParams{WorkspaceID: b.WorkspaceID, AgentID: b.AgentID, AppID: b.AppID, ExpectedRevision: b.Revision})
	if err != nil {
		return err
	}
	if n != 1 {
		return problem(409, "binding_changed")
	}
	return nil
}

func (s *Store) CleanupAgent(ctx context.Context, id string) error {
	return db.New(s.Pool).SeeyonDeleteAgentAppBindingsForAgent(ctx, id)
}
func (s *Store) CleanupWorkspace(ctx context.Context, id string) error {
	return db.New(s.Pool).SeeyonDeleteAgentAppBindingsForWorkspace(ctx, id)
}

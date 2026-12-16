package agents

import (
	"context"
	"net/http"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func maintenanceAccess(ctx context.Context, q *db.Queries, actor Actor, agentID string, write bool) (db.SeeyonAgentMaintenanceAccessRow, error) {
	if !validID(agentID) {
		return db.SeeyonAgentMaintenanceAccessRow{}, problem(400, "invalid_id")
	}
	if write {
		if _, err := q.SeeyonLockAgentForMaintenance(ctx, db.SeeyonLockAgentForMaintenanceParams{AgentID: agentID, WorkspaceID: actor.WorkspaceID}); err != nil {
			return db.SeeyonAgentMaintenanceAccessRow{}, translateStoreError(err)
		}
	}
	access, err := q.SeeyonAgentMaintenanceAccess(ctx, db.SeeyonAgentMaintenanceAccessParams{WorkspaceID: actor.WorkspaceID, AgentID: agentID, ViewerID: actor.UserID})
	if err != nil {
		return access, translateStoreError(err)
	}
	if write && !access.CanManage.Bool {
		return access, problem(403, "agent_maintenance_read_only")
	}
	return access, nil
}

func (s *Service) maintenanceActor(w http.ResponseWriter, r *http.Request) (Actor, bool) {
	if p, ok := s.Host.(*PlatformHost); ok {
		a, err := p.resolveActor(r, true)
		if err == nil && !a.Human {
			err = problem(403, "human_action_required")
		}
		if err != nil {
			failHTTP(w, err)
			return Actor{}, false
		}
		return a, true
	}
	return s.actor(w, r, true)
}

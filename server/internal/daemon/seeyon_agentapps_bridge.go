package daemon

import (
	"github.com/multica-ai/multica/server/internal/seeyon/agentapps/taskbridge"
)

func prepareSeeyonAgentAppBridge(root string, task Task, endpoints map[string]string) (func(), error) {
	if len(endpoints) == 0 {
		return func() {}, nil
	}
	return taskbridge.Write(root, taskbridge.Identity{TaskID: task.ID, AgentID: task.AgentID, WorkspaceID: task.WorkspaceID}, endpoints)
}

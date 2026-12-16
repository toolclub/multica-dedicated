package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func applySeeyonBoundWorkdir(a db.Agent, rt db.AgentRuntime, resp *AgentTaskResponse) error {
	if len(a.BoundWorkdir) == 0 || resp.IsLeaderTask {
		return nil
	}
	for _, resource := range resp.ProjectResources {
		if resource.ResourceType != "local_directory" {
			continue
		}
		var ref localDirectoryRef
		if json.Unmarshal(resource.ResourceRef, &ref) != nil || strings.TrimSpace(ref.DaemonID) == "" {
			return &plaza.APIError{Status: http.StatusConflict, Code: "invalid_project_directory"}
		}
		if strings.TrimSpace(ref.DaemonID) == rt.DaemonID.String {
			return nil
		}
	}
	root, err := plaza.ResolveBoundWorkdir(a, rt)
	if err != nil {
		return err
	}
	ref, _ := json.Marshal(localDirectoryRef{DaemonID: rt.DaemonID.String, LocalPath: root, ExecutionMode: "in_place"})
	resp.ProjectResources = append(resp.ProjectResources, ProjectResourceData{ID: uuidToString(a.ID), ResourceType: "local_directory", ResourceRef: ref})
	return nil
}

func seeyonWorkspaceClaimFailureMessage(err error) string {
	if e, ok := err.(*plaza.APIError); ok {
		switch e.Code {
		case "bound_workdir_changed":
			return "绑定工作目录与当前运行时不匹配。请让智能体所有者检查运行时并重新绑定目录。"
		case "bound_workdir_confined":
			return "绑定工作目录不能与限定目录同时使用。请让智能体所有者清除限定目录后重试。"
		}
	}
	return "Agent Workspace binding is unavailable or changed. Check the installation and runtime before retrying."
}

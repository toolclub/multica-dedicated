package handler

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestBoundWorkdirDispatch(t *testing.T) {
	rt := db.AgentRuntime{
		ID:          parseUUID(plaza.NewID()),
		WorkspaceID: parseUUID(plaza.NewID()),
		OwnerID:     parseUUID(plaza.NewID()),
		DaemonID:    pgtype.Text{String: "daemon-a", Valid: true},
		RuntimeMode: "local",
	}
	bound, err := json.Marshal(map[string]string{
		"path": "/fixture/agent", "runtime_id": uuidToString(rt.ID),
		"daemon_id": rt.DaemonID.String, "owner_id": uuidToString(rt.OwnerID),
	})
	if err != nil {
		t.Fatal(err)
	}
	project := func(daemon string) ProjectResourceData {
		body, err := json.Marshal(localDirectoryRef{DaemonID: daemon, LocalPath: "/fixture/project", ExecutionMode: "worktree"})
		if err != nil {
			t.Fatal(err)
		}
		return ProjectResourceData{ResourceType: "local_directory", ResourceRef: body}
	}
	for _, tc := range []struct {
		name         string
		unconfigured bool
		staleRuntime bool
		restricted   bool
		leader       bool
		resources    []ProjectResourceData
		add          bool
		code         string
	}{
		{name: "bound without local resources", add: true},
		{name: "other daemon's project directory", resources: []ProjectResourceData{project("daemon-b")}, add: true},
		{name: "project worktree takes precedence even if binding is stale", resources: []ProjectResourceData{project("daemon-a")}, staleRuntime: true},
		{name: "bad project ref is not no project", resources: []ProjectResourceData{{ResourceType: "local_directory", ResourceRef: json.RawMessage(`{}`)}}, code: "invalid_project_directory"},
		{name: "different runtime fails closed", staleRuntime: true, code: "bound_workdir_changed"},
		{name: "legacy confinement fail closed", restricted: true, code: "bound_workdir_confined"},
		{name: "unconfigured", unconfigured: true},
		{name: "coordinator unchanged", leader: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := db.Agent{ID: parseUUID(plaza.NewID()), OwnerID: rt.OwnerID, WorkspaceID: rt.WorkspaceID, RuntimeID: rt.ID, BoundWorkdir: bound}
			if tc.unconfigured {
				a.BoundWorkdir = nil
			}
			if tc.staleRuntime {
				a.RuntimeID = parseUUID(plaza.NewID())
			}
			if tc.restricted {
				a.ConfinedWorkdir = pgtype.Text{String: "/fixture/old", Valid: true}
			}
			resp := AgentTaskResponse{ProjectResources: tc.resources, IsLeaderTask: tc.leader}
			err := applySeeyonBoundWorkdir(a, rt, &resp)
			var appErr *plaza.APIError
			if tc.code != "" {
				if !errors.As(err, &appErr) || appErr.Code != tc.code || len(resp.ProjectResources) != len(tc.resources) {
					t.Fatalf("got resources=%v err=%v, want %s and unchanged resources", resp.ProjectResources, err, tc.code)
				}
				return
			}
			if err != nil || len(resp.ProjectResources) != len(tc.resources)+map[bool]int{true: 1}[tc.add] {
				t.Fatalf("unexpected resources %v or error %v", resp.ProjectResources, err)
			}
			if !tc.add {
				return
			}
			var ref localDirectoryRef
			last := resp.ProjectResources[len(resp.ProjectResources)-1]
			if err := json.Unmarshal(last.ResourceRef, &ref); err != nil || last.ResourceType != "local_directory" || ref.LocalPath != "/fixture/agent" || ref.DaemonID != rt.DaemonID.String || ref.ExecutionMode != "in_place" {
				t.Fatalf("unexpected binding %+v err %v", ref, err)
			}
		})
	}
}

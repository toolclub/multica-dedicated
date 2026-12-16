package agents

import (
	"context"
	"fmt"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestAgentMaintenanceRoles(t *testing.T) {
	s, fx, owner, _, rt := workspaceFileFixture(t)
	id := fx.Agent(t, "Maintenance", rt, nil)
	member := func(role string) Actor {
		u := fx.User(t, role, NewID()+"@example.test")
		if role != "outside" {
			fx.Member(t, owner.WorkspaceID, u, role)
		}
		return Actor{WorkspaceID: owner.WorkspaceID, UserID: u, Human: true}
	}
	admin, peer, tenant := member("admin"), member("member"), member("outside")
	outsider := member("outside")
	fx.Exec(t, "UPDATE \"user\" SET is_super_admin=true WHERE id=$1", tenant.UserID)
	url := "/bound-workdir?agent_id=" + id
	mem := "/memory?agent_id=" + id
	for _, a := range []Actor{owner, admin, tenant} {
		var opt boundWorkdirOptions
		fileCall(t, s, a, "GET", url, nil, 200, &opt)
		if !opt.CanManage {
			t.Fatal("missing management grant")
		}
	}
	for _, a := range []Actor{peer, outsider} {
		fileCall(t, s, a, "GET", url, nil, 404, nil)
		fileCall(t, s, a, "GET", mem, nil, 404, nil)
	}
	var binding boundWorkdirOptions
	put := map[string]string{"agent_id": id, "runtime_id": rt, "expected_revision": "", "path": "/workspace/approved"}
	fileCall(t, s, admin, "PUT", "/bound-workdir", put, 200, &binding)
	a, err := s.Host.(*PlatformHost).Queries.GetAgent(context.Background(), memoryUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := s.Host.(*PlatformHost).Queries.GetAgentRuntime(context.Background(), memoryUUID(rt))
	if err != nil {
		t.Fatal(err)
	}
	if path, err := ResolveBoundWorkdir(a, runtime); err != nil || path != put["path"] {
		t.Fatal(path, err)
	}
	fx.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", id)
	fx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": id, "target_type": "member", "target_id": peer.UserID})
	fileCall(t, s, peer, "GET", url, nil, 200, &binding)
	if binding.CanManage {
		t.Fatal("individual grant elevated")
	}
	put["expected_revision"] = binding.Revision
	fileCall(t, s, peer, "PUT", "/bound-workdir", put, 403, nil)
	fx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": id, "target_type": "workspace", "target_id": owner.WorkspaceID})
	fileCall(t, s, peer, "GET", url, nil, 200, &binding)
	if !binding.CanManage {
		t.Fatal("public member cannot bind")
	}
	fx.Exec(t, "UPDATE agent_runtime SET visibility='private' WHERE id=$1", rt)
	put["path"] = "/workspace/team"
	fileCall(t, s, peer, "PUT", "/bound-workdir", put, 403, nil)
	fx.Insert(t, "project_resource", testutil.Cols{"project_id": fx.Project(t, "Team code"), "workspace_id": owner.WorkspaceID, "created_by": owner.UserID, "resource_type": "local_directory", "resource_ref": fmt.Sprintf(`{"daemon_id":%q,"local_path":"/workspace/team","execution_mode":"in_place"}`, runtime.DaemonID.String)})
	fileCall(t, s, peer, "PUT", "/bound-workdir", put, 200, &binding)
	put["expected_revision"] = binding.Revision
	fx.Exec(t, "UPDATE agent_runtime SET visibility='public' WHERE id=$1", rt)
	put["path"] = "/workspace/another-team-directory"
	fileCall(t, s, peer, "PUT", "/bound-workdir", put, 200, &binding)
	put["expected_revision"] = binding.Revision
	put["path"] = ""
	fileCall(t, s, peer, "PUT", "/bound-workdir", put, 200, &binding)
	fileCall(t, s, outsider, "GET", url, nil, 404, nil)
	var m Memory
	fileCall(t, s, owner, "POST", "/memory", memoryInput{AgentID: id, Kind: "experience", Title: "Original", Content: "Run the checkout tests"}, 201, &m)
	var list memoryList
	fileCall(t, s, peer, "GET", mem, nil, 200, &list)
	if !list.CanManage || len(list.Items) != 1 || !list.Items[0].CanEdit {
		t.Fatal("historical experience unavailable")
	}
	fileCall(t, s, peer, "PATCH", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum, "title": "Revised"}, 200, &m)
	fileCall(t, s, owner, "GET", mem, nil, 200, &list)
	if len(list.Items) != 1 || list.Items[0].Title != "Revised" {
		t.Fatal("shared change lost")
	}
	var log struct{ Items []memoryEvent }
	fileCall(t, s, peer, "GET", "/memory/events?agent_id="+id, nil, 200, &log)
	if len(log.Items) != 2 || log.Items[0].ActorID != peer.UserID {
		t.Fatal("incorrect event attribution", log)
	}
	fileCall(t, s, peer, "DELETE", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum}, 200, nil)
}

func TestSharedAgentUploadUsesExistingRuntimeOwner(t *testing.T) {
	f, s := newMemoryUploadDBFixture(t)
	peer := Actor{UserID: f.fx.User(t, "Member", NewID()+"@example.test"), WorkspaceID: f.a.WorkspaceID, Human: true}
	f.fx.Member(t, f.a.WorkspaceID, peer.UserID, "member")
	f.fx.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", f.agent)
	f.fx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": f.agent, "target_type": "workspace", "target_id": peer.WorkspaceID})
	job := submitUpload(t, s, peer, f.agent, NewID(), firstFinding, 202)[0]
	var list struct{ Items []db.SeeyonMemoryUploadInfo }
	fileCall(t, s, f.a, "GET", "/memory/uploads?agent_id="+f.agent, nil, 200, &list)
	if len(list.Items) != 1 || list.Items[0].ID != job.ID {
		t.Fatal("wrong library")
	}
	if _, err := f.h.Store.ClaimUploadExtraction(context.Background(), peer.WorkspaceID, peer.UserID, f.rt, f.daemon, job.ID, false); err == nil {
		t.Fatal("member claimed runtime credentials")
	}
	cmd, err := f.h.Store.ClaimUploadExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, false)
	if err != nil || cmd == nil {
		t.Fatal("runtime could not claim shared upload", err)
	}
	report := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{uploadCandidate(firstFinding)}}
	if err := f.h.Store.ReportUploadExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, report, false); err != nil {
		t.Fatal(err)
	}
	var entries memoryList
	fileCall(t, s, peer, "GET", "/memory?agent_id="+f.agent, nil, 200, &entries)
	if len(entries.Items) != 1 || !entries.Items[0].CanEdit {
		t.Fatal("uploader cannot maintain extracted experience")
	}

}

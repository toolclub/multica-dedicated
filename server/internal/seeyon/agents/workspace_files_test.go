package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func workspaceFileFixture(t *testing.T) (*Service, *testutil.Fixture, Actor, string, string) {
	t.Helper()
	host, fx, a, rt, daemon := hostFixture(t)
	fx.Exec(t, `UPDATE agent_runtime SET metadata=$2,status='online',last_seen_at=now() WHERE id=$1`, rt, `{"capabilities":["seeyon-workspace-files-v1"]}`)
	agent := fx.Agent(t, "File owner", rt, testutil.Cols{"kind": "user"})
	fx.InsertNoID(t, "seeyon_agent_installation", testutil.Cols{"agent_id": agent, "operation_id": NewID(), "owner_id": a.UserID, "workspace_id": a.WorkspaceID, "runtime_id": rt, "daemon_id": daemon, "local_root": "/work/private", "release_id": NewID(), "package_sha256": strings.Repeat("a", 64)}, "agent_id=$1", agent)
	fx.Cleanup(t, `DELETE FROM seeyon_workspace_file_operation WHERE workspace_id=$1`, a.WorkspaceID)
	return &Service{Store: host.Store, Host: host}, fx, a, agent, rt
}
func fileCall(t *testing.T, s *Service, a Actor, method, path string, body any, status int, out any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("X-User-ID", a.UserID)
	r.Header.Set("X-Workspace-ID", a.WorkspaceID)
	result := testutil.Call(t, s.Router().ServeHTTP, r).Want(status)
	if out != nil {
		result.JSON(out)
	}
}

func TestWorkspaceFileOperationLifecycleAndReplay(t *testing.T) {
	s, fx, a, agent, rt := workspaceFileFixture(t)
	ctx := context.Background()
	input := workspaceFileInput{AgentID: agent, RequestID: NewID(), Path: "AGENTS.md", Action: "read"}
	var op WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/workspace-files", input, 202, &op)
	if op.Status != "pending" || op.ID != input.RequestID {
		t.Fatalf("not queued: %+v", op)
	}
	fileCall(t, s, a, "POST", "/workspace-files", input, 202, &op)
	ids := s.WorkspaceFilePending(ctx, rt)
	if len(ids) != 1 {
		t.Fatalf("duplicate command: %v", ids)
	}
	command, err := s.ClaimWorkspaceFile(ctx, op.ID)
	if err != nil || command.Root != "/work/private" || command.RuntimeID != rt {
		t.Fatalf("claim: %+v %v", command, err)
	}
	if _, err = s.ClaimWorkspaceFile(ctx, op.ID); err == nil {
		t.Fatal("claimed twice")
	}
	if err = s.PermitWorkspaceFile(ctx, op.ID, command.ClaimToken); err != nil {
		t.Fatal(err)
	}
	if err = s.PermitWorkspaceFile(ctx, op.ID, "forged"); err == nil {
		t.Fatal("forged permit")
	}
	content := "# Work rules\n"
	report := protocol.WorkspaceFileReport{ClaimToken: command.ClaimToken, Result: &protocol.WorkspaceFileResult{Path: "AGENTS.md", Content: content, Checksum: Digest([]byte(content)), Scope: "workspace", Writable: true, Source: "workspace", ReadAt: time.Now().UTC().Format(time.RFC3339)}}
	fx.Exec(t, `UPDATE seeyon_workspace_file_operation SET expires_at=now()-interval '1 second' WHERE id=$1`, op.ID)
	fileCall(t, s, a, "GET", "/workspace-files/"+op.ID, nil, 200, &op)
	if op.Status != "expired" || op.ErrorCode != "workspace_file_result_unconfirmed" {
		t.Fatalf("uncertain state: %+v", op)
	}
	if err = s.PermitWorkspaceFile(ctx, op.ID, command.ClaimToken); err == nil {
		t.Fatal("expired permit allowed")
	}
	if err = s.ReportWorkspaceFile(ctx, op.ID, report); err != nil {
		t.Fatal(err)
	}
	if err = s.ReportWorkspaceFile(ctx, op.ID, report); err != nil {
		t.Fatal("exact report retry not idempotent", err)
	}
	fileCall(t, s, a, "GET", "/workspace-files/"+op.ID, nil, 200, &op)
	if op.Status != "completed" || op.Result.Content != content {
		t.Fatalf("receipt: %+v", op)
	}
	input.Action = "write"
	input.ExpectedChecksum = report.Result.Checksum
	input.Content = "replacement"
	fileCall(t, s, a, "POST", "/workspace-files", input, 409, nil)
}

func TestWorkspaceFileAuthorizationAndBindingRechecked(t *testing.T) {
	s, fx, a, agent, rt := workspaceFileFixture(t)
	ctx := context.Background()
	epoch := "initial"
	s.AuthorizeWorkspaceFiles = func(context.Context, string) (string, error) { return epoch, nil }
	other := fx.User(t, "Other", "file-other-"+NewID()+"@example.test")
	fx.Member(t, a.WorkspaceID, other, "admin")
	input := workspaceFileInput{AgentID: agent, RequestID: NewID(), Path: "AGENTS.md", Action: "write", ExpectedChecksum: strings.Repeat("a", 64), Content: "new"}
	fileCall(t, s, Actor{UserID: other, WorkspaceID: a.WorkspaceID}, "POST", "/workspace-files", input, 404, nil)
	var op WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/workspace-files", input, 202, &op)
	fileCall(t, s, Actor{UserID: other, WorkspaceID: a.WorkspaceID}, "GET", "/workspace-files/"+op.ID, nil, 404, nil)
	epoch = "revoked-and-reactivated"
	if _, err := s.ClaimWorkspaceFile(ctx, op.ID); err == nil {
		t.Fatal("revoked epoch revived")
	}
	epoch = "initial"
	cmd, err := s.ClaimWorkspaceFile(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, `UPDATE seeyon_agent_installation SET local_root='/work/changed' WHERE agent_id=$1`, agent)
	if err = s.PermitWorkspaceFile(ctx, op.ID, cmd.ClaimToken); err == nil {
		t.Fatal("root change ignored")
	}
	fileCall(t, s, a, "GET", "/workspace-files/"+op.ID, nil, 409, nil)
	fx.Exec(t, `UPDATE seeyon_agent_installation SET local_root='/work/private' WHERE agent_id=$1`, agent)
	fx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, rt)
	var options struct {
		Supported bool   `json:"supported"`
		Reason    string `json:"reason"`
	}
	fileCall(t, s, a, "GET", "/workspace-files/options?agent_id="+agent, nil, 200, &options)
	if options.Supported || options.Reason != "runtime_offline" {
		t.Fatalf("offline options: %+v", options)
	}
	fx.Exec(t, `UPDATE agent_runtime SET status='online',metadata='{}' WHERE id=$1`, rt)
	fileCall(t, s, a, "GET", "/workspace-files/options?agent_id="+agent, nil, 200, &options)
	if options.Supported || options.Reason != "runtime_upgrade_required" {
		t.Fatalf("old client options: %+v", options)
	}
}

func TestWorkspaceFileReportRejectsFalseSuccessAndLargeEscapedBodies(t *testing.T) {
	s, _, a, agent, _ := workspaceFileFixture(t)
	ctx := context.Background()
	input := workspaceFileInput{AgentID: agent, RequestID: NewID(), Path: "AGENTS.md", Action: "write", ExpectedChecksum: strings.Repeat("a", 64), Content: strings.Repeat("\t", MaxWorkspaceFileBytes-1) + "a"}
	var op WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/workspace-files", input, 202, &op)
	c, err := s.ClaimWorkspaceFile(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	report := protocol.WorkspaceFileReport{ClaimToken: c.ClaimToken, Result: &protocol.WorkspaceFileResult{Path: "AGENTS.md", Content: "different", Checksum: Digest([]byte("different")), Scope: "workspace"}}
	if err = s.ReportWorkspaceFile(ctx, op.ID, report); err == nil {
		t.Fatal("write with wrong bytes reported as success")
	}
	report.Result.Content = input.Content
	report.Result.Checksum = Digest([]byte(input.Content))
	if err = s.ReportWorkspaceFile(ctx, op.ID, report); err != nil {
		t.Fatal(err)
	}
}

package agents

import (
	"context"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type workspaceOptionsTest struct {
	CanBind    bool                          `json:"can_bind"`
	Root       string                        `json:"local_root"`
	Suggested  string                        `json:"suggested_root"`
	Source     string                        `json:"binding_source"`
	BindingKey string                        `json:"binding_key"`
	Snapshot   *protocol.WorkspaceFileResult `json:"snapshot"`
}

func TestPersonalWorkspaceBindingLifecycle(t *testing.T) {
	s, fx, a, installed, rt := workspaceFileFixture(t)
	agent := fx.Agent(t, "Plain agent", rt, testutil.Cols{"runtime_config": `{"workdir":"/work/proposed"}`})
	fx.Cleanup(t, "DELETE FROM seeyon_agent_workspace_link WHERE workspace_id=$1", a.WorkspaceID)
	options := func(agent string) workspaceOptionsTest {
		t.Helper()
		var o workspaceOptionsTest
		fileCall(t, s, a, "GET", "/workspace-files/options?agent_id="+agent, nil, 200, &o)
		return o
	}
	in := map[string]string{"agent_id": agent, "runtime_id": rt, "expected_root": "", "local_root": "/work/one"}
	if o := options(agent); !o.CanBind || o.Source != "none" || o.Suggested != "/work/proposed" {
		t.Fatalf("unbound %+v", o)
	}
	other := fx.User(t, "Other owner", "other-"+NewID()+"@example.test")
	fx.Member(t, a.WorkspaceID, other, "admin")
	fileCall(t, s, Actor{UserID: other, WorkspaceID: a.WorkspaceID}, "PUT", "/workspace-files/binding", in, 404, nil)
	in["runtime_id"] = NewID()
	fileCall(t, s, a, "PUT", "/workspace-files/binding", in, 409, nil)
	in["runtime_id"] = rt
	in["agent_id"] = installed
	fileCall(t, s, a, "PUT", "/workspace-files/binding", in, 409, nil)
	in["agent_id"] = agent
	fileCall(t, s, a, "PUT", "/workspace-files/binding", in, 200, nil)
	bound := options(agent)
	if bound.Source != "manual" || bound.Root != "/work/one" || bound.BindingKey == "" {
		t.Fatalf("bound %+v", bound)
	}
	fileCall(t, s, a, "PUT", "/workspace-files/binding", in, 200, nil)
	if options(agent).BindingKey != bound.BindingKey {
		t.Fatal("repeat bind changed generation")
	}
	ctx := context.Background()
	read := workspaceFileInput{AgentID: agent, RequestID: NewID(), Path: "AGENTS.md", Action: "read", ExpectedBindingKey: bound.BindingKey}
	fileCall(t, s, a, "POST", "/workspace-files", read, 202, nil)
	c, err := s.ClaimWorkspaceFile(ctx, read.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	content := "Use the shared conventions."
	report := protocol.WorkspaceFileReport{ClaimToken: c.ClaimToken, Result: &protocol.WorkspaceFileResult{Path: "AGENTS.md", Scope: "workspace", Content: content, Checksum: Digest([]byte(content))}}
	if err = s.ReportWorkspaceFile(ctx, read.RequestID, report); err != nil {
		t.Fatal(err)
	}
	if o := options(agent); o.Snapshot == nil || o.Snapshot.Content != content {
		t.Fatalf("missing saved snapshot %+v", o)
	}
	store := s.Host.(*PlatformHost).Store
	newTurn := func(owner string) string {
		return fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "originator_user_id": owner, "accountable_user_id": owner})
	}
	fx.Cleanup(t, "DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1", a.WorkspaceID)
	taskID := newTurn(a.UserID)
	fx.Exec(t, "UPDATE agent_task_queue SET session_id='rules-owner-session',work_dir='/work/prior-owner' WHERE id=$1", taskID)
	if required, e := store.MemoryRuntimeRequired(ctx, a.WorkspaceID, agent, LegacyMemoryClaim{IncludePrivate: true}); e != nil || !required {
		t.Fatal("old runtime was allowed to skip confirmed guidance", required, e)
	}

	bundle, err := store.MemoryDelivery(ctx, a.WorkspaceID, agent, a.UserID, a.UserID, taskID, "", "chat", "", "", false)
	if err != nil || bundle == nil || len(bundle.Entries) != 1 || !bundle.Entries[0].RequiredRead || bundle.Entries[0].Content != content || bundle.Root != "" {
		t.Fatalf("private workspace rules: %+v %v", bundle, err)
	}
	guest, err := store.MemoryDelivery(ctx, a.WorkspaceID, agent, a.UserID, other, newTurn(other), "", "chat", "", "", false)
	if err != nil || guest != nil && len(guest.Entries) != 0 {
		t.Fatal("guest received workspace rules", err)
	}
	read.RequestID = NewID()
	fileCall(t, s, a, "POST", "/workspace-files", read, 202, nil)
	in["local_root"] = ""
	in["expected_root"] = "/work/one"
	in["expected_binding_key"] = bound.BindingKey
	fileCall(t, s, a, "PUT", "/workspace-files/binding", in, 200, nil)
	if o := options(agent); o.Snapshot != nil || o.Root != "" {
		t.Fatal("unlink preserved private snapshot", o)
	}
	revoked, err := store.MemoryDelivery(ctx, a.WorkspaceID, agent, a.UserID, a.UserID, newTurn(a.UserID), "", "chat", "", "", false)
	if private, e := store.UnsafeMemoryContinuation(ctx, a.WorkspaceID, a.WorkspaceID, agent, a.UserID, "rules-owner-session", "", "", false); e != nil || !private {
		t.Fatal("session privacy lost after unlink", private, e)
	}
	if err != nil || revoked == nil || len(revoked.Entries) != 0 {
		t.Fatal("future task did not revoke", err)
	}
	for _, tc := range []struct {
		name     string
		c        LegacyMemoryClaim
		required bool
	}{
		{"fresh owner", LegacyMemoryClaim{IncludePrivate: true}, false},
		{"frozen private retry", LegacyMemoryClaim{IncludePrivate: true, TaskID: taskID}, true},
		{"frozen private on unauthorized destination", LegacyMemoryClaim{TaskID: taskID}, false},
		{"previous native session", LegacyMemoryClaim{IncludePrivate: true, PriorSession: "rules-owner-session"}, true},
		{"previous work directory", LegacyMemoryClaim{IncludePrivate: true, PriorWorkdir: "/work/prior-owner"}, true},
		{"unknown continuation after managed delivery", LegacyMemoryClaim{IncludePrivate: true, PriorSession: "unknown"}, true},
	} {
		got, e := store.MemoryRuntimeRequired(ctx, a.WorkspaceID, agent, tc.c)
		if e != nil || got != tc.required {
			t.Errorf("%s: required=%v error=%v", tc.name, got, e)
		}
	}
	in["local_root"] = "/work/one"
	in["expected_root"] = ""
	// The page that initially saw an empty directory is stale after unlink.
	in["expected_binding_key"] = ""
	fileCall(t, s, a, "PUT", "/workspace-files/binding", in, 409, nil)
	in["expected_binding_key"] = options(agent).BindingKey
	fileCall(t, s, a, "PUT", "/workspace-files/binding", in, 200, nil)
	staleUnlink := map[string]string{"agent_id": agent, "runtime_id": rt, "local_root": "", "expected_root": "/work/one", "expected_binding_key": bound.BindingKey}
	fileCall(t, s, a, "PUT", "/workspace-files/binding", staleUnlink, 409, nil)
	if got := options(agent); got.Root != "/work/one" || got.BindingKey == bound.BindingKey {
		t.Fatal("stale unlink replaced the new binding")
	}
	if _, err = s.ClaimWorkspaceFile(ctx, read.RequestID); err == nil {
		t.Fatal("previous generation claim accepted")
	}
	read.RequestID = NewID()
	fileCall(t, s, a, "POST", "/workspace-files", read, 409, nil)
	fx.Exec(t, "UPDATE agent SET confined_workdir='/work/confined' WHERE id=$1", agent)
	if o := options(agent); o.Source != "none" || o.Suggested != "/work/confined" {
		t.Fatalf("invalid confinement %+v", o)
	}
	fileCall(t, s, a, "PUT", "/workspace-files/binding", in, 409, nil)
}
func TestWorkspaceLinkPath(t *testing.T) {
	for _, p := range []string{"relative", "/", "C:/", "/safe/../other", "/line\nfeed", "/hidden\u202e", "C:\\one\\..\\other"} {
		if validWorkspaceLinkRoot(p) {
			t.Errorf("accepted %q", p)
		}
	}
	for _, p := range []string{"", "/work/project one", "/项目/工作区", "C:\\Work\\agent"} {
		if !validWorkspaceLinkRoot(p) {
			t.Errorf("rejected %q", p)
		}
	}
}

func TestPersonalWorkspaceWithoutRuntimeAndArchive(t *testing.T) {
	s, fx, a, _, rt := workspaceFileFixture(t)
	id := fx.Agent(t, "Optional workspace", rt, nil)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_workspace_link WHERE workspace_id=$1", a.WorkspaceID)
	fx.Exec(t, "UPDATE agent SET runtime_id=NULL WHERE id=$1", id)
	var opts workspaceOptionsTest
	fileCall(t, s, a, "GET", "/workspace-files/options?agent_id="+id, nil, 200, &opts)
	if opts.CanBind || opts.Source != "none" || opts.Snapshot != nil {
		t.Fatalf("agent without runtime: %+v", opts)
	}
	fileCall(t, s, a, "GET", "/memory?agent_id="+id, nil, 200, nil)
	fx.Exec(t, "UPDATE agent SET runtime_id=$2 WHERE id=$1", id, rt)
	fileCall(t, s, a, "PUT", "/workspace-files/binding", map[string]string{"agent_id": id, "runtime_id": rt, "expected_root": "", "local_root": "/work/one"}, 200, nil)
	fx.Exec(t, "UPDATE agent SET archived_at=now() WHERE id=$1", id)
	fileCall(t, s, a, "GET", "/workspace-files/options?agent_id="+id, nil, 404, nil)
	q := s.Host.(*PlatformHost).Queries
	if _, err := q.SeeyonPruneOrphanWorkspaceLinks(context.Background()); err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, "UPDATE agent SET archived_at=NULL WHERE id=$1", id)
	fileCall(t, s, a, "GET", "/workspace-files/options?agent_id="+id, nil, 200, &opts)
	if opts.Source != "manual" {
		t.Fatal("lost workspace after unarchive")
	}
	fx.Exec(t, "DELETE FROM agent WHERE id=$1", id)
	n, err := q.SeeyonPruneOrphanWorkspaceLinks(context.Background())
	if err != nil || n != 1 {
		t.Fatal("did not prune orphan", n, err)
	}
}

func TestRefreshedWorkspaceRulesReplayAndRevoke(t *testing.T) {
	s, fx, a, _, rt := workspaceFileFixture(t)
	agent := fx.Agent(t, "Rules snapshots", rt, nil)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_workspace_link WHERE workspace_id=$1", a.WorkspaceID)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1", a.WorkspaceID)
	fileCall(t, s, a, "PUT", "/workspace-files/binding", map[string]string{"agent_id": agent, "runtime_id": rt, "local_root": "/workspace/rules", "expected_root": ""}, 200, nil)
	ctx := context.Background()
	store := s.Host.(*PlatformHost).Store
	if b, e := store.MemoryRuntimeRequired(ctx, a.WorkspaceID, agent, LegacyMemoryClaim{IncludePrivate: true}); e != nil || b {
		t.Fatal("binding alone changed CLI requirement", b, e)
	}
	report := func(result *protocol.WorkspaceFileResult, code string) {
		t.Helper()
		var op WorkspaceFileOperation
		var opts workspaceOptionsTest
		fileCall(t, s, a, "GET", "/workspace-files/options?agent_id="+agent, nil, 200, &opts)
		fileCall(t, s, a, "POST", "/workspace-files", workspaceFileInput{AgentID: agent, RequestID: NewID(), Action: "read", Path: "AGENTS.md", ExpectedBindingKey: opts.BindingKey}, 202, &op)
		c, e := s.ClaimWorkspaceFile(ctx, op.ID)
		if e != nil {
			t.Fatal(e)
		}
		if e = s.ReportWorkspaceFile(ctx, op.ID, protocol.WorkspaceFileReport{ClaimToken: c.ClaimToken, Result: result, ErrorCode: code}); e != nil {
			t.Fatal(e)
		}
	}
	refresh := func(content string) {
		t.Helper()
		report(&protocol.WorkspaceFileResult{Scope: "workspace", Path: "AGENTS.md", Content: content, Checksum: Digest([]byte(content))}, "")
	}
	newTask := func() string {
		return fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "originator_user_id": a.UserID, "accountable_user_id": a.UserID})
	}
	turn := func(id string) *agentmemory.Bundle {
		t.Helper()
		b, e := store.MemoryDelivery(ctx, a.WorkspaceID, agent, a.UserID, a.UserID, id, "", "chat", "", "", false)
		if e != nil || b == nil {
			t.Fatal("capture", e)
		}
		return b
	}
	refresh("<!-- workspace-compose:platform:start -->managed<!-- workspace-compose:platform:end -->\nKeep this rule.")
	firstID := newTask()
	fx.Exec(t, `UPDATE agent_runtime SET metadata='{"capabilities":["seeyon-workspace-files-v1","seeyon-agent-memory-v2"]}'::jsonb WHERE id=$1`, rt)
	var trace struct {
		Status string `json:"status"`
	}
	fileCall(t, s, a, "GET", "/memory/runs/"+firstID, nil, 200, &trace)
	if trace.Status != "pending" {
		t.Fatalf("first rule-only task status: %q", trace.Status)
	}
	first := turn(firstID)
	if len(first.Entries) != 1 || first.Entries[0].Content != "Keep this rule." || !first.Entries[0].RequiredRead {
		t.Fatal("generated text was delivered")
	}
	text := strings.Repeat("新", 16384)
	refresh(text)
	if turn(firstID).ContentChecksum != first.ContentChecksum {
		t.Fatal("retry lost frozen guidance")
	}
	next := turn(newTask())
	if len(next.Entries) != 2 || next.Entries[0].ID != first.Entries[0].ID {
		t.Fatal("unbounded or unstable rule chunks")
	}
	var reconstructed strings.Builder
	for _, e := range next.Entries {
		if len(e.Content) > agentmemory.MaxContentBytes || !e.RequiredRead {
			t.Fatal("inline workspace rules")
		}
		reconstructed.WriteString(e.Content)
	}
	if reconstructed.String() != text {
		t.Fatal("rule chunks lost content")
	}
	for _, code := range []string{"workspace_file_root_invalid", "workspace_file_root_unavailable"} {
		refresh("Confirmed rules")
		report(nil, "workspace_file_unreadable")
		if b := turn(newTask()); len(b.Entries) != 1 || b.Entries[0].Content != "Confirmed rules" {
			t.Fatal("temporary read failure lost confirmed rules")
		}
		report(nil, code)
		if len(turn(newTask()).Entries) != 0 {
			t.Fatalf("new task retained old rules after %s", code)
		}
	}
	refresh("password=very-secret-cleartext")
	if len(turn(newTask()).Entries) != 0 {
		t.Fatal("previous guidance survived sensitive replacement")
	}
	var o workspaceOptionsTest
	fileCall(t, s, a, "GET", "/workspace-files/options?agent_id="+agent, nil, 200, &o)
	if o.Snapshot != nil {
		t.Fatal("credential bytes retained")
	}
}

func TestWorkspaceSnapshotFollowsClaimOrderAcrossTabs(t *testing.T) {
	s, _, a, agent, _ := workspaceFileFixture(t)
	queue := func() string {
		in := workspaceFileInput{AgentID: agent, RequestID: NewID(), Action: "read", Path: "AGENTS.md"}
		fileCall(t, s, a, "POST", "/workspace-files", in, 202, nil)
		return in.RequestID
	}
	ctx := context.Background()
	first, second := queue(), queue()
	read, err := s.ClaimWorkspaceFile(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClaimWorkspaceFile(ctx, first); err == nil {
		t.Fatal("two reads concurrently held the guidance lease")
	}
	report := func(cmd protocol.WorkspaceFileCommand, content string) {
		t.Helper()
		e := s.ReportWorkspaceFile(ctx, cmd.ID, protocol.WorkspaceFileReport{ClaimToken: cmd.ClaimToken, Result: &protocol.WorkspaceFileResult{Path: "AGENTS.md", Scope: "workspace", Content: content, Checksum: Digest([]byte(content))}})
		if e != nil {
			t.Fatal(e)
		}
	}
	report(read, "Original guidance")
	later, err := s.ClaimWorkspaceFile(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	report(later, "Updated guidance")
	var options workspaceOptionsTest
	fileCall(t, s, a, "GET", "/workspace-files/options?agent_id="+agent, nil, 200, &options)
	if options.Snapshot == nil || options.Snapshot.Content != "Updated guidance" {
		t.Fatalf("outdated snapshot: %+v", options.Snapshot)
	}
}

func TestLegacyDesktopRequestsUseOnlyInstallationBinding(t *testing.T) {
	s, fx, a, installed, rt := memorySyncFixture(t)
	manual := fx.Agent(t, "Manual link", rt, nil)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_workspace_link WHERE workspace_id=$1", a.WorkspaceID)
	var link workspaceOptionsTest
	fileCall(t, s, a, "PUT", "/workspace-files/binding", map[string]string{"agent_id": manual, "runtime_id": rt, "expected_root": "", "local_root": "/work/A"}, 200, &link)
	oldKey := link.BindingKey
	fileCall(t, s, a, "PUT", "/workspace-files/binding", map[string]string{"agent_id": manual, "runtime_id": rt, "expected_root": "/work/A", "expected_binding_key": oldKey, "local_root": "/work/B"}, 200, &link)
	for _, tc := range []struct {
		id, key string
		status  int
	}{
		{manual, "", 409},
		{manual, oldKey, 409},
		{manual, link.BindingKey, 202},
		{installed, "", 202},
	} {
		input := workspaceFileInput{AgentID: tc.id, RequestID: NewID(), Path: "AGENTS.md", Action: "read", ExpectedBindingKey: tc.key}
		fileCall(t, s, a, "POST", "/workspace-files", input, tc.status, nil)
		input.Action = "write"
		input.Content = "new instructions"
		input.ExpectedChecksum = Digest([]byte("same template"))
		input.RequestID = NewID()
		fileCall(t, s, a, "POST", "/workspace-files", input, tc.status, nil)
		fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: tc.id, RequestID: NewID(), ExpectedBindingKey: tc.key}, tc.status, nil)
	}
}

func TestWorkspaceLinkCanonicalizesUUIDsForOptimisticLockingAndIdentity(t *testing.T) {
	s, fx, a, _, rt := memorySyncFixture(t)
	manual := fx.Agent(t, "Manual uppercase link", rt, nil)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_workspace_link WHERE workspace_id=$1", a.WorkspaceID)
	var link workspaceOptionsTest
	fileCall(t, s, a, "PUT", "/workspace-files/binding", map[string]string{
		"agent_id": manual, "runtime_id": rt, "expected_root": "", "local_root": "/work/A",
	}, 200, &link)

	upperAgent := strings.ToUpper(manual)
	upperRT := strings.ToUpper(rt)
	// Stale optimistic lock with uppercase UUIDs must return 409, not insert a duplicate row.
	fileCall(t, s, a, "PUT", "/workspace-files/binding", map[string]string{
		"agent_id": upperAgent, "runtime_id": upperRT, "expected_root": "", "local_root": "/work/B",
	}, 409, nil)

	var updated workspaceOptionsTest
	fileCall(t, s, a, "PUT", "/workspace-files/binding", map[string]string{
		"agent_id": upperAgent, "runtime_id": upperRT, "expected_root": "/work/A", "expected_binding_key": link.BindingKey, "local_root": "/work/B",
	}, 200, &updated)
	if updated.Root != "/work/B" {
		t.Fatalf("expected updated root /work/B, got %+v", updated)
	}
	p, err := s.fileHost()
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := p.Store.Pool.QueryRow(context.Background(), `SELECT count(*) FROM seeyon_agent_workspace_link WHERE workspace_id=$1 AND agent_id=$2`, a.WorkspaceID, manual).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 canonical workspace link row, got %d", count)
	}
}

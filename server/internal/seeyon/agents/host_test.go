package agents

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func hostFixture(t *testing.T) (*PlatformHost, *testutil.Fixture, Actor, string, string) {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL required for host integration")
	}
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal("database configuration unavailable")
	}
	t.Cleanup(pool.Close)
	if err = pool.Ping(context.Background()); err != nil {
		t.Fatal("configured test database unavailable")
	}
	fx := testutil.New(pool, "", "")
	u := fx.User(t, "Plaza host test", "plaza-"+NewID()+"@example.test")
	w := fx.Workspace(t, "Plaza test", "plaza-"+NewID())
	fx = testutil.New(pool, w, u)
	fx.Member(t, w, u, "owner")
	daemon := NewID()
	rt := fx.Runtime(t, "Plaza runtime", testutil.Cols{"runtime_mode": "local", "provider": "codex", "daemon_id": daemon})
	store := &Store{Pool: pool}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM seeyon_agent_installation WHERE workspace_id=$1`, w)
		_, _ = pool.Exec(context.Background(), `DELETE FROM seeyon_agent_operation WHERE workspace_id=$1`, w)
	})
	return &PlatformHost{Store: store, Queries: db.New(pool), CanInvoke: func(context.Context, db.Agent, string, string) bool { return true }}, fx, Actor{UserID: u, WorkspaceID: w, Human: true}, rt, daemon
}

func TestHostActorRejectsMachineAsHuman(t *testing.T) {
	h, _, a, _, _ := hostFixture(t)
	for _, source := range []string{"", "task_token", "cloud_pat"} {
		r := httptest.NewRequest("POST", "/", nil)
		r.Header.Set("X-User-ID", a.UserID)
		r.Header.Set("X-Workspace-ID", a.WorkspaceID)
		r.Header.Set("X-Actor-Source", source)
		r.Header.Set("X-Agent-ID", NewID())
		r.Header.Set("X-Task-ID", NewID())
		a, err := h.Actor(r)
		if source == "cloud_pat" {
			if err == nil {
				t.Fatal("machine credential accepted")
			}
			continue
		}
		if err != nil || a.Human != (source == "") {
			t.Fatalf("wrong actor classification: %s", source)
		}
	}
}

func TestAssemblyPermissionsAreTaskLocal(t *testing.T) {
	before := []string{"-c", `sandbox_mode="read-only"`}
	saved := append([]string(nil), before...)
	args, err := AssemblyArgs("codex", before)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, saved) || !strings.Contains(strings.Join(args, " "), `approval_policy="never"`) || args[len(args)-1] != `sandbox_mode="danger-full-access"` {
		t.Fatal("full access override missing or mutated input")
	}
	for _, provider := range []string{"claude", "cursor", "opencode", "pi", "omp", "dsh"} {
		if _, err = AssemblyArgs(provider, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = AssemblyArgs("unknown", nil); err == nil {
		t.Fatal("unknown provider must not claim full access")
	}
}

func TestPlazaExecutionAgentModel(t *testing.T) {
	h, fx, a, rt, _ := hostFixture(t)
	r := httptest.NewRequest("POST", "/", nil)
	source := fx.Agent(t, "source", rt, testutil.Cols{"model": "team/source"})
	target := fx.Agent(t, "installed", rt, testutil.Cols{"model": "team/installed"})
	helper := fx.Agent(t, "helper", rt, testutil.Cols{"model": "team/helper"})
	for _, tc := range []struct{ name, kind, source, target, helper, override, want string }{
		{"export", "export", source, "", "", "", "team/source"},
		{"installed target", "install", "", target, "", "", "team/installed"},
		{"explicit model", "export", source, "", "", "team/override", "team/override"},
		{"explicit helper", "export", source, "", helper, "", "team/helper"},
		{"fresh install", "install", "", "", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := Operation{ID: NewID(), Attempt: 1, Kind: tc.kind, WorkspaceID: a.WorkspaceID,
				Selection: Selection{WorkspaceID: a.WorkspaceID, RuntimeID: rt, SourceID: tc.source, TargetAgentID: tc.target, HelperID: tc.helper, Model: tc.override}}
			ref, err := h.PrepareOperation(r, a, op)
			if err != nil {
				t.Fatal(err)
			}
			if tc.helper == "" {
				fx.Cleanup(t, "DELETE FROM agent WHERE id=$1", ref.AgentID)
			}
			fx.Cleanup(t, "DELETE FROM chat_session WHERE id=$1", ref.SessionID)
			var model string
			fx.QueryRow(t, "SELECT coalesce(model,'') FROM agent WHERE id=$1", ref.AgentID).Scan(&model)
			if model != tc.want {
				t.Fatalf("executor model %q, want %q", model, tc.want)
			}
		})
	}
}

func TestHostExportOwnershipAndProjectBoundary(t *testing.T) {
	h, fx, a, rt, _ := hostFixture(t)
	r := httptest.NewRequest("POST", "/", nil)
	id := fx.Agent(t, "source", rt, testutil.Cols{"runtime_mode": "local", "instructions": "Use the workspace."})
	s := Selection{WorkspaceID: a.WorkspaceID, RuntimeID: rt, SourceID: id}
	if c, err := h.AuthorizeSelection(r, a, s, "export"); err != nil || c.Blueprint.Instructions != "Use the workspace." {
		t.Fatalf("own export: %v", err)
	}
	stranger := fx.User(t, "Other", "other-"+NewID()+"@example.test")
	fx.Exec(t, `UPDATE agent SET owner_id=$2 WHERE id=$1`, id, stranger)
	if _, err := h.AuthorizeSelection(r, a, s, "export"); err == nil {
		t.Fatal("another employee's agent exported")
	}
	s.ProjectID = NewID()
	if _, err := h.AuthorizeSelection(r, a, s, "install"); err == nil {
		t.Fatal("unavailable project accepted")
	}
	fx.Exec(t, `UPDATE agent_runtime SET owner_id=$2 WHERE id=$1`, rt, stranger)
	if _, err := h.AuthorizeSelection(r, a, Selection{WorkspaceID: a.WorkspaceID, RuntimeID: rt}, "install"); err == nil {
		t.Fatal("shared runtime granted filesystem authority")
	}
}

func TestHostRegisterIsIdempotentAndBindingSurvives(t *testing.T) {
	h, fx, a, rt, daemon := hostFixture(t)
	ctx := context.Background()
	op := Operation{ID: NewID(), OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, Kind: "install", State: "installed", Selection: Selection{WorkspaceID: a.WorkspaceID, RuntimeID: rt, Name: "Installed expert", RequestKey: NewID()}, Context: Context{DaemonID: daemon, Provider: "codex"}, ReleaseID: NewID()}
	if _, _, err := h.Store.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	p := Package{Agent: Blueprint{Description: "Example", Instructions: "Read workspace rules."}}
	receipt := Receipt{ResolvedRoot: "/workspace/employee-a", PackageSHA256: strings.Repeat("a", 64)}
	id, err := h.Register(ctx, a, op, p, receipt)
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM agent WHERE id=$1`, id)
	again, err := h.Register(ctx, a, op, p, receipt)
	if err != nil || again != id {
		t.Fatalf("idempotency: %v", err)
	}
	b, err := h.Store.ResolveDispatch(ctx, NewID(), "", id, rt, daemon, a.UserID, a.UserID)
	if err != nil || b.LocalRoot != receipt.ResolvedRoot {
		t.Fatalf("binding: %v", err)
	}
	if _, err = h.Store.ResolveDispatch(ctx, NewID(), "", id, NewID(), daemon, a.UserID, a.UserID); err == nil {
		t.Fatal("changed runtime retained prior machine path")
	}
	if _, err = h.Store.ResolveDispatch(ctx, NewID(), "", id, rt, daemon, NewID(), a.UserID); err == nil {
		t.Fatal("changed owner retained prior machine path")
	}
	var count int
	fx.QueryRow(t, `SELECT count(*) FROM agent WHERE id=$1`, id).Scan(&count)
	if count != 1 {
		t.Fatal("duplicate registration")
	}
}

func TestHostWorkerBindsOwnerTaskSessionAndRuntime(t *testing.T) {
	h, fx, a, rt, daemon := hostFixture(t)
	ctx := context.Background()
	id := fx.Agent(t, "helper", rt, testutil.Cols{"runtime_mode": "local"})
	session := fx.ChatSession(t, id)
	task := fx.Task(t, id, testutil.Cols{"runtime_id": rt, "chat_session_id": session, "status": "running", "originator_user_id": a.UserID, "accountable_user_id": a.UserID})
	op := Operation{ID: NewID(), OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, Kind: "install", State: "pending", SessionID: session, TaskID: task, Selection: Selection{WorkspaceID: a.WorkspaceID, RuntimeID: rt, RequestKey: NewID(), FullAccess: true}, Context: Context{DaemonID: daemon, ExecutorID: id}}
	if _, _, err := h.Store.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	worker := Actor{UserID: a.UserID, WorkspaceID: a.WorkspaceID, AgentID: id, TaskID: task}
	if err := h.AuthorizeWorker(ctx, worker, op); err != nil {
		t.Fatal(err)
	}
	other := worker
	other.UserID = NewID()
	if err := h.AuthorizeWorker(ctx, other, op); err == nil {
		t.Fatal("other owner accepted")
	}
	other = worker
	other.TaskID = NewID()
	if err := h.AuthorizeWorker(ctx, other, op); err == nil {
		t.Fatal("other task accepted")
	}
	d, err := h.Store.ResolveDispatch(ctx, task, session, id, rt, daemon, a.UserID, a.UserID)
	if err != nil || !d.FullAccess || d.LocalRoot != "" {
		t.Fatalf("assembly dispatch: %v", err)
	}
	op.State = "cancelled"
	raw, _ := json.Marshal(op)
	fx.Exec(t, `UPDATE seeyon_agent_operation SET state='cancelled',data=$2 WHERE id=$1`, op.ID, raw)
	if _, err = h.Store.ResolveDispatch(ctx, task, session, id, rt, daemon, a.UserID, a.UserID); err == nil {
		t.Fatal("cancelled operation dispatched")
	}
}

func TestHostOptionsExposeOnlyOwnLocalMachines(t *testing.T) {
	h, fx, a, rt, _ := hostFixture(t)
	ctx := context.Background()
	fx.Agent(t, "My source", rt, testutil.Cols{"runtime_mode": "local"})
	other := fx.User(t, "Other", "options-"+NewID()+"@example.test")
	fx.Runtime(t, "Shared machine", testutil.Cols{"runtime_mode": "local", "daemon_id": NewID(), "owner_id": other, "visibility": "public"})
	fx.Runtime(t, "Cloud machine")
	fx.Exec(t, `UPDATE agent_runtime SET custom_name='My machine',metadata='{"version":"0.4.44"}'::jsonb WHERE id=$1`, rt)
	value, err := h.Options(ctx, a, a.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	data := value.(map[string]any)
	if len(data["runtimes"].([]map[string]any)) != 1 || len(data["agents"].([]map[string]any)) != 1 {
		t.Fatal("foreign/cloud runtime exposed for local file access")
	}
	if _, err = h.Options(ctx, Actor{UserID: other, Human: true}, a.WorkspaceID); err == nil {
		t.Fatal("nonmember enumerated private workspace")
	}
}

func TestHostCancelledLDAPRunWaitsForStopReceipt(t *testing.T) {
	h, fx, a, rt, _ := hostFixture(t)
	ctx := context.Background()
	h.RequireStopReceipt = true
	agent := fx.Agent(t, "Stopped helper", rt)
	task := fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "status": "cancelled", "dispatched_at": testutil.Raw("now()")})
	op := Operation{TaskID: task, OwnerID: a.UserID}
	status, err := h.TaskStatus(ctx, op)
	if err != nil || status != "stopping" {
		t.Fatalf("missing stop receipt admitted retry: %s %v", status, err)
	}
	fx.Exec(t, `UPDATE agent_task_queue SET ldap_stop_ack_at=now() WHERE id=$1`, task)
	status, err = h.TaskStatus(ctx, op)
	if err != nil || status != "cancelled" {
		t.Fatalf("verified stop still blocked: %s %v", status, err)
	}
}

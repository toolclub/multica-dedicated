package workflows

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type apiFixture struct {
	*testutil.Fixture
	q                         *db.Queries
	router                    http.Handler
	user, ws, member, project string
}

func setupAPI(t *testing.T) *apiFixture { return setupAPIWithPublisher(t, nil) }

func setupAPIWithPublisher(t *testing.T, publish ReferenceChangePublisher) *apiFixture {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL required for isolated workflow integration tests")
	}
	pool, e := pgxpool.New(context.Background(), url)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(pool.Close)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())
	u := fx.User(t, "Workflow user", "workflow"+suffix+"@test.invalid")
	ws := fx.Workspace(t, "Workflow", "workflow"+suffix)
	m := fx.Member(t, ws, u, "owner")
	fx.UserID = u
	fx.WorkspaceID = ws
	project := fx.Project(t, "Default workflow project")
	q := db.New(pool)
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("X-User-ID") == "" {
				req.Header.Set("X-User-ID", u)
			}
			target := req.Header.Get("X-Test-Workspace")
			if target == "" {
				target = ws
			}
			member, err := q.GetMemberByUserAndWorkspace(req.Context(), db.GetMemberByUserAndWorkspaceParams{WorkspaceID: uid(target), UserID: uid(req.Header.Get("X-User-ID"))})
			if err != nil {
				WriteError(w, Fail(404, "workspace_not_found"))
				return
			}
			next.ServeHTTP(w, req.WithContext(middleware.SetMemberContext(req.Context(), target, member)))
		})
	})
	Register(r, q, pool, publish)
	fx.Cleanup(t, "DELETE FROM seeyon_workflow_revision WHERE document_id IN (SELECT id FROM seeyon_workflow_document WHERE workspace_id=$1)", ws)
	fx.Cleanup(t, "DELETE FROM seeyon_workflow_task_snapshot WHERE workspace_id=$1 OR document_id IN (SELECT id FROM seeyon_workflow_document WHERE workspace_id=$1)", ws)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM seeyon_workflow_task_snapshot WHERE workspace_id=$1 OR document_id IN (SELECT id FROM seeyon_workflow_document WHERE workspace_id=$1)", ws)
		_, _ = pool.Exec(context.Background(), "DELETE FROM seeyon_workflow_revision WHERE document_id IN (SELECT id FROM seeyon_workflow_document WHERE workspace_id=$1)", ws)
		_, _ = pool.Exec(context.Background(), "DELETE FROM seeyon_workflow_document WHERE workspace_id=$1", ws)
		_, _ = pool.Exec(context.Background(), "DELETE FROM seeyon_workflow_config WHERE workspace_id=$1", ws)
	})
	return &apiFixture{fx, q, r, u, ws, m, project}
}
func (f *apiFixture) request(t *testing.T, method, path string, body any, status int, headers ...string) map[string]any {
	t.Helper()
	if method == "POST" && path == "/references" {
		if data, ok := body.(map[string]any); ok {
			if _, supplied := data["project_id"]; !supplied {
				copy := make(map[string]any, len(data)+1)
				for key, value := range data {
					copy[key] = value
				}
				copy["project_id"] = f.project
				body = copy
			}
		}
	}
	req := testutil.JSONRequest(method, "/api/seeyon/workflows"+path, body)
	req = testutil.WithHeaders(req, headers...)
	res := testutil.Call(t, f.router.ServeHTTP, req).Want(status)
	var out map[string]any
	res.JSON(&out)
	return out
}

// Ordinary fixtures begin in one project; explicit project_id overrides it.
func (f *apiFixture) Issue(t *testing.T, title string, over ...testutil.Cols) string {
	cols := testutil.Cols{"project_id": f.project}
	for _, extra := range over {
		for key, value := range extra {
			cols[key] = value
		}
	}
	if ws, ok := cols["workspace_id"].(string); ok && ws != f.ws {
		delete(cols, "project_id")
	}
	return f.Fixture.Issue(t, title, cols)
}
func (f *apiFixture) graph() Graph {
	g := validGraph()
	for i := range g.Nodes {
		g.Nodes[i].Assignee.ID = f.user
	}
	return g
}
func version(d map[string]any) float64 { return d["version"].(float64) }
func TestPublishUnassignedTemplateKeepsReferenceApplicationStrict(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	g := f.graph()
	for i := range g.Nodes {
		g.Nodes[i].Assignee = nil
	}
	d := f.request(t, "POST", "/templates", map[string]any{"name": "Role template", "graph": g}, 201)
	id := d["id"].(string)
	d = f.request(t, "POST", "/templates/"+id+"/publish", map[string]any{"version": version(d)}, 200)
	if d["published"] != true {
		t.Fatal("template was not published")
	}
	ref := f.request(t, "POST", "/references", map[string]any{"template_id": id}, 201)
	rid := ref["id"].(string)
	f.request(t, "POST", "/references/"+rid+"/apply", map[string]any{"version": version(ref)}, 422)
	ref = f.request(t, "PATCH", "/references/"+rid, map[string]any{"version": version(ref), "graph": f.graph()}, 200)
	f.request(t, "POST", "/references/"+rid+"/apply", map[string]any{"version": version(ref)}, 200)
}

func TestTemplateCopiesRequireNewAssigneeConfirmation(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	d := f.request(t, "POST", "/templates", map[string]any{"name": "Template", "graph": f.graph()}, 201)
	id := d["id"].(string)
	f.request(t, "POST", "/templates/"+id+"/publish", map[string]any{"version": version(d)}, 200)
	ref := f.request(t, "POST", "/references", map[string]any{"template_id": id}, 201)
	nodes := ref["graph"].(map[string]any)["nodes"].([]any)
	for _, raw := range nodes {
		node := raw.(map[string]any)
		if node["assignee"] != nil || strings.TrimSpace(node["title"].(string)) == "" || strings.TrimSpace(node["description"].(string)) == "" {
			t.Fatalf("template copy must keep content and clear assignees: %+v", node)
		}
	}
	rid := ref["id"].(string)
	f.request(t, "POST", "/references/"+rid+"/apply", map[string]any{"version": version(ref)}, 422)
	ref = f.request(t, "PATCH", "/references/"+rid, map[string]any{"version": version(ref), "graph": f.graph()}, 200)
	f.request(t, "POST", "/references/"+rid+"/apply", map[string]any{"version": version(ref)}, 200)
	confirmed := f.request(t, "POST", "/references", map[string]any{"template_id": id, "graph": f.graph()}, 201)
	for _, raw := range confirmed["graph"].(map[string]any)["nodes"].([]any) {
		if raw.(map[string]any)["assignee"].(map[string]any)["id"] != f.user {
			t.Fatal("explicitly selected assignee was lost on saving")
		}
	}
}
func TestWorkflowLifecycleIsolationAndRevisionState(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "POST", "/templates", map[string]any{"name": "登录", "graph": f.graph()}, 403)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	d := f.request(t, "POST", "/templates", map[string]any{"name": "登录", "graph": EmptyGraph()}, 201)
	id := d["id"].(string)
	f.request(t, "POST", "/templates/"+id+"/publish", map[string]any{"version": version(d)}, 422)
	d = f.request(t, "PATCH", "/templates/"+id, map[string]any{"version": version(d), "graph": f.graph()}, 200)
	f.request(t, "PATCH", "/templates/"+id, map[string]any{"version": 1, "name": "stale"}, 409)
	d = f.request(t, "POST", "/templates/"+id+"/publish", map[string]any{"version": version(d), "summary": "initial"}, 200)
	published := d["active_revision"]
	d = f.request(t, "PATCH", "/templates/"+id, map[string]any{"version": version(d), "name": "未发布修改", "graph": EmptyGraph()}, 200)
	if d["active_revision"] != published || d["active_name"] != "登录" {
		t.Fatalf("draft changed live revision: %+v", d)
	}
	g := f.graph()
	g.Nodes[0].Title = "个人修改"
	oldIssue := f.Issue(t, "旧流程的任务")
	g.Nodes[0].IssueID = oldIssue
	ref := f.request(t, "POST", "/references", map[string]any{"template_id": id, "graph": g}, 201)
	rid := ref["id"].(string)
	if ref["graph"].(map[string]any)["nodes"].([]any)[0].(map[string]any)["title"] != "个人修改" {
		t.Fatal("clone dropped edited graph")
	}
	if _, stale := ref["graph"].(map[string]any)["nodes"].([]any)[0].(map[string]any)["issue_id"]; stale {
		t.Fatal("template copy retained a task link from another workflow")
	}
	ref = f.request(t, "POST", "/references/"+rid+"/apply", map[string]any{"version": version(ref)}, 200)
	active := ref["active_revision"]
	ref = f.request(t, "PATCH", "/references/"+rid, map[string]any{"version": version(ref), "graph": EmptyGraph()}, 200)
	if ref["active_revision"] != active {
		t.Fatal("draft replaced active")
	}
	other := f.User(t, "Other", "other"+fmt.Sprint(time.Now().UnixNano())+"@test.invalid")
	f.Member(t, f.ws, other, "member")
	f.request(t, "GET", "/references/"+rid, nil, 404, "X-User-ID", other)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 403, "X-User-ID", other)
	ws2 := f.Workspace(t, "Other workspace", "other"+fmt.Sprint(time.Now().UnixNano()))
	f.Member(t, ws2, f.user, "owner")
	f.request(t, "GET", "/templates/"+id, nil, 404, "X-Test-Workspace", ws2)
	d = f.request(t, "DELETE", fmt.Sprintf("/templates/%s?version=%.0f", id, version(d)), nil, 200)
	f.request(t, "POST", "/references", map[string]any{"template_id": id}, 404)
	d = f.request(t, "POST", "/templates/"+id+"/restore", map[string]any{"version": version(d)}, 200)
	if d["published"] != false || d["deleted_at"] != nil {
		t.Fatal("restore republished unexpectedly")
	}
	f.request(t, "GET", "/templates/"+id, nil, 404, "X-Actor-Source", "task_token", "X-Task-ID", "00000000-0000-0000-0000-000000000001")
}
func TestTaskScopedUpdatesSnapshotsAndAtomicCapture(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	ref := f.request(t, "POST", "/references", map[string]any{"name": "实时参考", "graph": f.graph()}, 201)
	rid := ref["id"].(string)
	ref = f.request(t, "POST", "/references/"+rid+"/apply", map[string]any{"version": version(ref)}, 200)
	runtimeID := f.Runtime(t, "Workflow runtime")
	agent := f.Agent(t, "Mika", runtimeID)
	taskID := f.Task(t, agent, testutil.Cols{"runtime_id": runtimeID, "accountable_user_id": f.user, "originator_user_id": f.user, "initiator_user_id": f.user, "status": "running"})
	tx, e := f.Pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	selected := WithSelection(ctx, rid, int32(ref["active_revision"].(float64)), f.user)
	if e = Capture(selected, f.q.WithTx(tx), uid(f.ws), uid(f.user), uid(""), uid(""), uid(taskID)); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	task, e := f.q.GetAgentTask(ctx, uid(taskID))
	if e != nil {
		t.Fatal(e)
	}
	text, e := TaskContext(ctx, f.q, task)
	if e != nil {
		t.Fatal(e)
	}
	headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", taskID, "X-Agent-ID", agent}
	f.request(t, "GET", "/references/"+rid, nil, 200, headers...)
	other := f.request(t, "POST", "/references", map[string]any{"name": "其他私聊", "graph": f.graph()}, 201)
	f.request(t, "GET", "/references/"+other["id"].(string), nil, 404, headers...)
	bypass := WithTaskSelection(WithSelection(ctx, other["id"].(string), 1, f.user), taskID)
	if e := Capture(bypass, f.q, uid(f.ws), uid(f.user), uid(""), uid(""), uid("")); e == nil {
		t.Fatal("task attached unrelated reference via issue-create hook")
	}
	unrelated := f.Issue(t, "Unrelated parent", testutil.Cols{"creator_type": "agent", "creator_id": agent})
	f.request(t, "POST", "/references/"+rid+"/bind", map[string]any{"version": version(ref), "issue_id": unrelated}, 403, headers...)
	parent := f.Issue(t, "Parent", testutil.Cols{"creator_type": "agent", "creator_id": agent, "assignee_type": "agent", "assignee_id": agent, "origin_type": "agent_create", "origin_id": taskID})
	ref = f.request(t, "POST", "/references/"+rid+"/bind", map[string]any{"version": version(ref), "issue_id": parent}, 200, headers...)
	graph := f.graph()
	graph.Nodes[0].Description = "中途新增合入 dev 的要求"
	ref = f.request(t, "PATCH", "/references/"+rid, map[string]any{"version": version(ref), "graph": graph}, 200, headers...)
	ref = f.request(t, "POST", "/references/"+rid+"/apply", map[string]any{"version": version(ref), "summary": "新增要求"}, 200, headers...)
	old, e := TaskContext(ctx, f.q, task)
	if e != nil || old != text {
		t.Fatal("in-flight snapshot changed", e)
	}
	nextID := f.Task(t, agent, testutil.Cols{"runtime_id": runtimeID, "issue_id": parent, "accountable_user_id": f.user, "originator_user_id": f.user})
	next, e := f.q.GetAgentTask(ctx, uid(nextID))
	if e != nil {
		t.Fatal(e)
	}
	latest, e := TaskContext(ctx, f.q, next)
	if e != nil || !strings.Contains(latest, "中途新增合入 dev") {
		t.Fatal("new task did not receive revised plan", e)
	}
	ref = f.request(t, "PATCH", "/references/"+rid, map[string]any{"version": version(ref), "graph": EmptyGraph()}, 200)
	badID := f.Task(t, agent, testutil.Cols{"runtime_id": runtimeID})
	tx, e = f.Pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	e = Capture(WithSelection(ctx, rid, int32(ref["active_revision"].(float64)), f.user), f.q.WithTx(tx), uid(f.ws), uid(f.user), uid(""), uid(parent), uid(badID))
	_ = tx.Rollback(ctx)
	var failure *Failure
	if !errors.As(e, &failure) || failure.Status != 422 {
		t.Fatalf("incomplete draft send: %v", e)
	}
	if _, e = f.q.SeeyonGetWorkflowTaskSnapshot(ctx, uid(badID)); !errors.Is(e, pgx.ErrNoRows) {
		t.Fatal("failed send persisted snapshot", e)
	}
}
func TestAssigneeGateMatchesInvocationAndSharedBuiltinRules(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	other := f.User(t, "Other", "acl"+fmt.Sprint(time.Now().UnixNano())+"@test.invalid")
	f.Member(t, f.ws, other, "member")
	agent := f.Agent(t, "Private", "")
	squad := f.Squad(t, "Private leader squad", agent)
	check := func(kind, id, user string, want bool) {
		t.Helper()
		got, e := f.q.SeeyonWorkflowAssigneeVisible(ctx, db.SeeyonWorkflowAssigneeVisibleParams{Kind: kind, AssigneeID: uid(id), UserID: uid(user), WorkspaceID: uid(f.ws)})
		if e != nil || got != want {
			t.Fatalf("%s %s allowed=%v want=%v err=%v", kind, id, got, want, e)
		}
	}
	check("agent", agent, f.user, true)
	check("agent", agent, other, false)
	check("squad", squad, other, false)
	f.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", agent)
	f.InsertNoID(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "workspace", "target_id": f.ws}, "agent_id=$1", agent)
	check("agent", agent, other, true)
	check("squad", squad, other, true)
	foreign := f.Workspace(t, "Foreign", "foreign"+fmt.Sprint(time.Now().UnixNano()))
	shared := f.Agent(t, "Shared Mika", "", testutil.Cols{"workspace_id": foreign, "system_key": "mika", "permission_mode": "public_to"})
	f.InsertNoID(t, "agent_workspace_share", testutil.Cols{"agent_id": shared, "workspace_id": f.ws, "created_by": other}, "agent_id=$1 AND workspace_id=$2", shared, f.ws)
	f.InsertNoID(t, "agent_invocation_target", testutil.Cols{"agent_id": shared, "target_type": "workspace", "target_id": f.ws}, "agent_id=$1", shared)
	check("agent", shared, other, true)
	check("agent", shared, f.user, false)
}
func TestAbsentReferenceIsFrozenForTheStartedTurn(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtimeID := f.Runtime(t, "Reference absence runtime")
	agent := f.Agent(t, "Mika", runtimeID)
	parent := f.Issue(t, "Initially no reference")
	taskID := f.Task(t, agent, testutil.Cols{"runtime_id": runtimeID, "issue_id": parent})
	task, e := f.q.GetAgentTask(ctx, uid(taskID))
	if e != nil {
		t.Fatal(e)
	}
	text, e := TaskContext(ctx, f.q, task)
	if e != nil || text != "" {
		t.Fatalf("initial empty reference text=%q err=%v", text, e)
	}
	snapshot, e := f.q.SeeyonGetWorkflowTaskSnapshot(ctx, task.ID)
	if e != nil || snapshot.DocumentID.Valid || snapshot.WorkspaceID != uid(f.ws) {
		t.Fatalf("absence not captured: %+v err=%v", snapshot, e)
	}
	metadata, e := SnapshotRefs(ctx, f.q, []pgtype.UUID{task.ID})
	if e != nil || len(metadata) != 0 {
		t.Fatalf("absence leaked as attachment: %+v err=%v", metadata, e)
	}
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Later plan", "issue_id": parent, "graph": f.graph()}, 201)
	rid := ref["id"].(string)
	f.request(t, "POST", "/references/"+rid+"/apply", map[string]any{"version": version(ref)}, 200)
	text, e = TaskContext(ctx, f.q, task)
	if e != nil || text != "" {
		t.Fatalf("redelivery unexpectedly adopted new plan: %q %v", text, e)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", taskID)
	nextID := f.Task(t, agent, testutil.Cols{"runtime_id": runtimeID, "issue_id": parent})
	next, e := f.q.GetAgentTask(ctx, uid(nextID))
	if e != nil {
		t.Fatal(e)
	}
	text, e = TaskContext(ctx, f.q, next)
	if e != nil || !strings.Contains(text, "Later plan") {
		t.Fatalf("next turn did not receive new plan: %q %v", text, e)
	}
	if e = DeleteWorkspace(ctx, f.q, uid(f.ws)); e != nil {
		t.Fatal(e)
	}
	if _, e = f.q.SeeyonGetWorkflowTaskSnapshot(ctx, task.ID); !errors.Is(e, pgx.ErrNoRows) {
		t.Fatal("workspace cleanup leaked absence snapshot", e)
	}
}

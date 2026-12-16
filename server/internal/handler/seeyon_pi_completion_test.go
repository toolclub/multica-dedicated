package handler

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestPiCompletionCallbackOnlyPublishesVisibleOutput(t *testing.T) {
	for _, tc := range []struct{ name, provider, body, status, visible string }{
		{"old daemon without an answer", "pi", "<think>synthetic internal marker", "failed", ""},
		{"BOM-prefixed envelope", "pi", "\uFEFF\u00A0<think>synthetic internal marker", "failed", ""},
		{"old daemon with an answer", "pi", "<think>synthetic internal marker</think>Verified the fixture.", "completed", "Verified the fixture."},
		{"example in prose", "pi", "Example: `<think>` is a markup tag.", "completed", "Example: `<think>` is a markup tag."},
		{"other runtime", "claude", "<think>literal test</think>", "completed", "<think>literal test</think>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			rt := dbfx.Runtime(t, "completion fixture", testutil.Cols{"provider": tc.provider})
			a := dbfx.Agent(t, "completion fixture", rt)
			i := dbfx.Issue(t, "local completion test", testutil.Cols{"status": "in_progress"})
			id := dbfx.Task(t, a, testutil.Cols{"runtime_id": rt, "issue_id": i, "status": "running", "started_at": time.Now().UTC()})
			w := httptest.NewRecorder()
			req := newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+id+"/complete", map[string]any{"output": tc.body})
			rc := chi.NewRouteContext()
			rc.URLParams.Add("taskId", id)
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
			testHandler.CompleteTask(w, req)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			var status, out, reason string
			if e := testPool.QueryRow(ctx, `select status,coalesce(result->>'output',''),coalesce(failure_reason,'') from agent_task_queue where id=$1`, id).Scan(&status, &out, &reason); e != nil {
				t.Fatal(e)
			}
			if status != tc.status || out != tc.visible || status == "failed" && reason != string(taskfailure.ReasonAgentEmptyOrUnparseableOutput) {
				t.Fatalf("status=%s reason=%s visible=%q", status, reason, out)
			}
			if tc.provider == "pi" {
				var leaked int
				if e := testPool.QueryRow(ctx, `select count(*) from comment where issue_id=$1 and content like '%synthetic internal marker%'`, i).Scan(&leaked); e != nil || leaked != 0 {
					t.Fatal("issue leaked internal content", e, leaked)
				}
			}
		})
	}
}

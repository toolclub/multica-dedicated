package workflows

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestOrchestrationWorkspaceDeleteUsesDocumentExecutionChildLockOrder(t *testing.T) {
	for _, scenario := range []string{"first_confirmation", "existing_confirmation", "reconcile"} {
		t.Run(scenario, func(t *testing.T) {
			f, o, id, _, _ := setupOrchestration(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			ws, doc, user := uid(f.ws), uid(id), uid(f.user)
			status, e := o.Status(ctx, ws, doc)
			status = mustStatus(t, status, e)
			if scenario != "first_confirmation" {
				status, e = o.Confirm(ctx, ws, doc, user, status.PlanHash, false)
				status = mustStatus(t, status, e)
			}
			actor, e := f.Pool.Begin(ctx)
			if e != nil {
				t.Fatal(e)
			}
			defer actor.Rollback(context.Background())
			actorQ := f.q.WithTx(actor)
			var actorPID int32
			if e = actor.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&actorPID); e != nil {
				t.Fatal(e)
			}
			if scenario == "reconcile" {
				if _, e = actorQ.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: ws, DocumentID: doc}); e != nil {
					t.Fatal(e)
				}
			} else {
				if _, e = actorQ.SeeyonWorkflowLockWorkspace(ctx, ws); e != nil {
					t.Fatal(e)
				}
				if _, e = actorQ.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{WorkspaceID: ws, ID: doc}); e != nil {
					t.Fatal(e)
				}
			}
			deletion, e := f.Pool.Begin(ctx)
			if e != nil {
				t.Fatal(e)
			}
			defer deletion.Rollback(context.Background())
			deleteQ := f.q.WithTx(deletion)
			var deletePID int32
			if e = deletion.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&deletePID); e != nil {
				t.Fatal(e)
			}
			deleted := make(chan error, 1)
			go func() {
				if _, err := deleteQ.LockWorkspaceForDelete(ctx, ws); err != nil {
					deleted <- err
					return
				}
				deleted <- DeleteWorkspace(ctx, deleteQ, ws)
			}()
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			for {
				var waiting bool
				if e = f.Pool.QueryRow(ctx, "SELECT $1::integer=ANY(pg_blocking_pids($2::integer))", actorPID, deletePID).Scan(&waiting); e != nil {
					t.Fatal(e)
				}
				if waiting {
					break
				}
				select {
				case err := <-deleted:
					t.Fatalf("teardown did not wait for the in-flight operation: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-ticker.C:
				}
			}
			// With the old order, deletion owned execution/child rows at this point.
			// Taking the next normal actor lock formed a cycle and PostgreSQL aborted
			// one transaction. Both continuations must now finish successfully.
			if scenario == "reconcile" {
				if _, e = actorQ.SeeyonLockWorkflowExecutionNodes(ctx, db.SeeyonLockWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: doc}); e != nil {
					t.Fatalf("reconcile/deletion lock cycle: %v", e)
				}
			} else if e = ConfirmInTransaction(ctx, actorQ, ws, doc, user, status.PlanHash, false); e != nil {
				t.Fatalf("confirmation/deletion lock cycle: %v", e)
			}
			if e = actor.Commit(ctx); e != nil {
				t.Fatal(e)
			}
			select {
			case e = <-deleted:
				if e != nil {
					t.Fatal(e)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if e = deletion.Commit(ctx); e != nil {
				t.Fatal(e)
			}
			for _, table := range []string{"seeyon_workflow_document", "seeyon_workflow_execution", "seeyon_workflow_node", "seeyon_workflow_operation", "seeyon_workflow_run"} {
				var count int
				if e = f.Pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE workspace_id=$1", ws).Scan(&count); e != nil {
					t.Fatal(e)
				}
				if count != 0 {
					t.Fatalf("%s retained %d orphaned rows", table, count)
				}
			}
		})
	}
}

func TestOrchestrationCreationAndConfirmationWaitForWorkspaceDeletion(t *testing.T) {
	for _, scenario := range []string{"create_document", "confirm"} {
		t.Run(scenario, func(t *testing.T) {
			f, o, id, _, _ := setupOrchestration(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			ws, doc := uid(f.ws), uid(id)
			status, e := o.Status(ctx, ws, doc)
			status = mustStatus(t, status, e)
			deletion, e := f.Pool.Begin(ctx)
			if e != nil {
				t.Fatal(e)
			}
			defer deletion.Rollback(context.Background())
			q := f.q.WithTx(deletion)
			if _, e = q.LockWorkspaceForDelete(ctx, ws); e != nil {
				t.Fatal(e)
			}
			var pid int32
			if e = deletion.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); e != nil {
				t.Fatal(e)
			}
			result := make(chan error, 1)
			response := httptest.NewRecorder()
			req := testutil.JSONRequest(http.MethodPost, "/api/seeyon/workflows/references", map[string]any{"name": "Must not outlive workspace", "graph": f.graph(), "project_id": f.project}).WithContext(ctx)
			go func() {
				if scenario == "confirm" {
					_, err := o.Confirm(ctx, ws, doc, uid(f.user), status.PlanHash, false)
					result <- err
					return
				}
				f.router.ServeHTTP(response, req)
				result <- nil
			}()
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			for {
				var waiting bool
				if e = f.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity a WHERE $1::integer=ANY(pg_blocking_pids(a.pid)))", pid).Scan(&waiting); e != nil {
					t.Fatal(e)
				}
				if waiting {
					break
				}
				select {
				case err := <-result:
					t.Fatalf("writer bypassed workspace deletion fence: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-ticker.C:
				}
			}
			if e = DeleteWorkspace(ctx, q, ws); e != nil {
				t.Fatal(e)
			}
			if e = q.DeleteWorkspace(ctx, ws); e != nil {
				t.Fatal(e)
			}
			if e = deletion.Commit(ctx); e != nil {
				t.Fatal(e)
			}
			select {
			case e = <-result:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if scenario == "confirm" && e == nil {
				t.Fatal("confirmation committed after workspace deletion")
			}
			if scenario == "create_document" && response.Code != http.StatusNotFound {
				t.Fatalf("creation status=%d body=%s", response.Code, response.Body.String())
			}
			for _, table := range []string{"seeyon_workflow_document", "seeyon_workflow_execution", "seeyon_workflow_node"} {
				var count int
				if e = f.Pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE workspace_id=$1", ws).Scan(&count); e != nil {
					t.Fatal(e)
				}
				if count != 0 {
					t.Fatalf("%s retained %d orphan rows", table, count)
				}
			}
		})
	}
}

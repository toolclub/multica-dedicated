package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func awaitReferenceDeletionLock(t *testing.T, ctx context.Context, f *apiFixture, blocker uint32) {
	t.Helper()
	for {
		var blocked bool
		if err := f.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1::integer=ANY(pg_blocking_pids(pid)))", int32(blocker)).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestLegacyLinkWriterAndOrdinaryDeleteSerializeAtIssueBeforeDocument(t *testing.T) {
	for _, writerFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "delete_first", true: "writer_first"}[writerFirst], func(t *testing.T) {
			f := setupAPI(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
			parent := f.Issue(t, "Legacy lock parent", testutil.Cols{"project_id": f.project})
			child := f.Issue(t, "New legacy link", testutil.Cols{"project_id": f.project, "parent_issue_id": parent})
			graph := f.graph()
			response := f.request(t, "POST", "/references", map[string]any{"name": "Legacy lock reference", "graph": graph, "issue_id": parent}, 201)
			id := uid(response["id"].(string))
			f.Exec(t, "UPDATE seeyon_workflow_document SET orchestration_required=false WHERE id=$1", str(id))
			graph.Nodes[0].IssueID = child
			issue, err := f.q.GetIssue(ctx, uid(child))
			if err != nil {
				t.Fatal(err)
			}
			deletion, err := f.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer deletion.Rollback(context.Background())
			dq := f.q.WithTx(deletion)
			if !writerFirst {
				if _, err := dq.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{WorkspaceID: uid(f.ws), ID: issue.ID}); err != nil {
					t.Fatal(err)
				}
				scoped, err := LockIssueDeletionWorkflows(ctx, dq, []db.Issue{issue})
				if err != nil {
					t.Fatal(err)
				}
				if len(scoped.Value(issueDeletionLocksKey{}).(map[pgtype.UUID]bool)) != 0 {
					t.Fatal("ordinary delete did not take the empty relevance path")
				}
				finished := make(chan int, 1)
				go func() {
					raw, _ := json.Marshal(map[string]any{"version": version(response), "graph": graph})
					req := httptest.NewRequest("PATCH", "/api/seeyon/workflows/references/"+str(id), strings.NewReader(string(raw))).WithContext(ctx)
					out := httptest.NewRecorder()
					f.router.ServeHTTP(out, req)
					finished <- out.Code
				}()
				select {
				case status := <-finished:
					if status != 409 {
						t.Fatalf("writer did not reject changing Issue: HTTP %d", status)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if err := IssueDeleted(scoped, dq, issue); err != nil {
					t.Fatal(err)
				}
				if err := dq.DeleteIssue(ctx, db.DeleteIssueParams{WorkspaceID: uid(f.ws), ID: issue.ID}); err != nil {
					t.Fatal(err)
				}
				if err := deletion.Commit(ctx); err != nil {
					t.Fatal(err)
				}

			} else {
				writer, err := f.Pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer writer.Rollback(context.Background())
				wq := f.q.WithTx(writer)
				if err := lockReferenceIssueRows(ctx, wq, uid(f.ws), graph, uid(parent), pgtype.UUID{}); err != nil {
					t.Fatal(err)
				}
				doc, err := wq.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{WorkspaceID: uid(f.ws), ID: id})
				if err != nil {
					t.Fatal(err)
				}
				doc.Graph, _ = json.Marshal(graph)
				if _, err := save(ctx, wq, doc); err != nil {
					t.Fatal(err)
				}
				finished := make(chan error, 1)
				go func() {
					if _, err := dq.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{WorkspaceID: uid(f.ws), ID: issue.ID}); err != nil {
						finished <- err
						return
					}
					scoped, err := LockIssueDeletionWorkflows(ctx, dq, []db.Issue{issue})
					if err == nil {
						err = IssueDeleted(scoped, dq, issue)
					}
					if err == nil {
						err = dq.DeleteIssue(ctx, db.DeleteIssueParams{WorkspaceID: uid(f.ws), ID: issue.ID})
					}
					if err == nil {
						err = deletion.Commit(ctx)
					}
					finished <- err
				}()
				awaitReferenceDeletionLock(t, ctx, f, writer.Conn().PgConn().PID())
				if err := writer.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-finished:
					if err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			doc, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: id})
			if err != nil {
				t.Fatal(err)
			}
			cleaned, err := DecodeGraph(doc.Graph)
			if err != nil {
				t.Fatal(err)
			}
			if cleaned.Nodes[0].IssueID != "" {
				t.Fatal("concurrent delete retained a dangling graph link")
			}
		})
	}
}

func TestExistingReferenceLinksDoNotLockBusyIssuesForUnrelatedDraftEdits(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	parent := f.Issue(t, "Existing link parent", testutil.Cols{"project_id": f.project})
	child := f.Issue(t, "Existing busy link", testutil.Cols{"parent_issue_id": parent, "project_id": f.project})
	graph := f.graph()
	graph.Nodes[0].IssueID = child
	doc := f.request(t, "POST", "/references", map[string]any{"name": "Existing links", "graph": graph, "issue_id": parent}, 201)
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := f.q.WithTx(tx).LockIssueForDelete(ctx, db.LockIssueForDeleteParams{WorkspaceID: uid(f.ws), ID: uid(child)}); err != nil {
		t.Fatal(err)
	}
	graph.Nodes[1].Description = "Keep this unrelated draft edit"
	saved := f.request(t, "PATCH", "/references/"+doc["id"].(string), map[string]any{"version": version(doc), "graph": graph}, 200)
	if version(saved) <= version(doc) {
		t.Fatal("unchanged links blocked unrelated save")
	}
}

func TestReferenceCreationWithLegacyReverseUUIDsRejectsParentLockBusy(t *testing.T) {
	f := setupAPI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	suffix := uint64(time.Now().UnixNano()) & 0xffffffffffff
	parent := f.Issue(t, "Reverse UUID parent", testutil.Cols{"id": fmt.Sprintf("ffffffff-ffff-4fff-8fff-%012x", suffix), "project_id": f.project})
	child := f.Issue(t, "Reverse UUID child", testutil.Cols{"id": fmt.Sprintf("00000000-0000-4000-8000-%012x", suffix), "parent_issue_id": parent, "project_id": f.project})
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	q := f.q.WithTx(tx)
	if _, err := q.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{WorkspaceID: uid(f.ws), ID: uid(parent)}); err != nil {
		t.Fatal(err)
	}
	graph := f.graph()
	graph.Nodes[0].IssueID = child
	refused := f.request(t, "POST", "/references", map[string]any{"name": "Concurrent legacy creation", "graph": graph, "issue_id": parent}, 409)
	if refused["code"] != "workflow_resource_busy" {
		t.Fatalf("lock contention looked like a version change: %v", refused)
	}
	// The failed writer must release its earlier child lock so the native
	// parent cleanup can continue without waiting for a deadlock detector.
	if _, err := q.DetachDirectChildIssues(ctx, db.DetachDirectChildIssuesParams{WorkspaceID: uid(f.ws), ParentIssueID: uid(parent)}); err != nil {
		t.Fatalf("parent cleanup blocked behind reference writer: %v", err)
	}
	if err := q.DeleteIssue(ctx, db.DeleteIssueParams{WorkspaceID: uid(f.ws), ID: uid(parent)}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.Count(t, "SELECT count(*) FROM seeyon_workflow_document WHERE workspace_id=$1", f.ws); n != 0 {
		t.Fatal("busy reference creation committed")
	}
}

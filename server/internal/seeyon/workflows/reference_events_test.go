package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type rollbackCommitBeginner struct{ Beginner }

func (b rollbackCommitBeginner) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := b.Beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &rollbackCommitTx{Tx: tx}, nil
}

type rollbackCommitTx struct{ pgx.Tx }

func (t *rollbackCommitTx) Commit(ctx context.Context) error {
	if err := t.Tx.Rollback(ctx); err != nil {
		return err
	}
	return errors.New("injected transaction commit failure")
}

func TestReferenceParentEventsArePublishedOnlyAfterCommittedChanges(t *testing.T) {
	var f *apiFixture
	var reference string
	var expectedParent pgtype.UUID
	var broadcastParent pgtype.UUID
	expectApplied := false
	calls := 0
	publisher := func(ctx context.Context, ws pgtype.UUID, ids []pgtype.UUID) {
		calls++
		if ws != uid(f.ws) || len(ids) != 1 || ids[0] != broadcastParent {
			t.Fatalf("invalid event scope: %v/%v", ws, ids)
		}
		// A separate connection must observe the committed state, not old binding.
		doc, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: uid(reference)})
		if err != nil {
			t.Fatal(err)
		}
		if doc.IssueID != expectedParent || expectApplied && !doc.ActiveRevision.Valid {
			t.Fatal("event preceded its commit")
		}
	}
	f = setupAPIWithPublisher(t, publisher)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	parent := f.Issue(t, "Event parent", testutil.Cols{"project_id": f.project})
	doc := f.request(t, "POST", "/references", map[string]any{"name": "Private graph must not enter the event", "graph": f.graph()}, 201)
	reference = doc["id"].(string)
	path := "/references/" + reference
	if calls != 0 {
		t.Fatal("unbound reference broadcast to workspace")
	}
	expectedParent = uid(parent)
	broadcastParent = uid(parent)
	doc = f.request(t, "POST", path+"/bind", map[string]any{"version": version(doc), "issue_id": parent}, 200)
	if calls != 1 {
		t.Fatalf("bind events=%d", calls)
	}
	f.request(t, "POST", path+"/apply", map[string]any{"version": 0}, 409)
	if calls != 1 {
		t.Fatal("refused operation emitted event")
	}
	expectApplied = true
	doc = f.request(t, "POST", path+"/apply", map[string]any{"version": version(doc)}, 200)
	if calls != 2 {
		t.Fatalf("apply events=%d", calls)
	}
	expectedParent = pgtype.UUID{}
	doc = f.request(t, "POST", path+"/detach", map[string]any{"version": version(doc), "issue_id": parent}, 200)
	if calls != 3 {
		t.Fatalf("detach events=%d", calls)
	}

	api := &API{Q: f.q, TX: rollbackCommitBeginner{Beginner: f.Pool}, Publish: publisher}
	member, err := f.q.GetMember(context.Background(), uid(f.member))
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(middleware.SetMemberContext(r.Context(), f.ws, member)))
		})
	})
	router.Post("/api/seeyon/workflows/references/{workflowID}/bind", api.Document)
	raw, _ := json.Marshal(map[string]any{"version": version(doc), "issue_id": parent})
	req := httptest.NewRequest("POST", "/api/seeyon/workflows"+path+"/bind", strings.NewReader(string(raw)))
	req.Header.Set("X-User-ID", f.user)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	if recorder.Code != 500 {
		t.Fatalf("rollback response=%d/%s", recorder.Code, recorder.Body.String())
	}
	if calls != 3 {
		t.Fatal("rolled-back operation emitted event")
	}
	saved, err := f.q.SeeyonGetWorkflow(context.Background(), db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(reference)})
	if err != nil {
		t.Fatal(err)
	}
	if saved.IssueID.Valid {
		t.Fatal("injected rollback retained binding")
	}
}

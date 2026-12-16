package agents

import (
	"context"
	"net/http/httptest"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestFinalReviewLegacyBootstrapPinSurvivesDefaultChangeAndRestart(t *testing.T) {
	r, fx, a := registryFixture(t)
	ctx := context.Background()
	r.Embedded = nextBootstrap(t, lastLegacyEmbeddedVersion)
	if _, err := r.ensure(ctx, a.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	store := &Store{Pool: r.Pool}
	op := storeOperation(t, store, fx, "failed")
	s := &Service{Store: store, Registry: r, Bootstrap: r.Embedded}
	if err := r.CaptureLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := s.bootstrapForOperation(ctx, op)
	if err != nil {
		t.Fatal(err)
	}
	// Use a synthetic future version, distinct from the moving embedded baseline.
	upgraded := nextBootstrap(t, "2099.01.01.1")
	v, err := r.Publish(ctx, a, upgraded, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Activate(ctx, a, v.ID); err != nil {
		t.Fatal(err)
	}
	// A later process can embed another baseline without changing old tasks.
	restarted := &BootstrapRegistry{Pool: r.Pool, Embedded: upgraded}
	if err = restarted.CaptureLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	s.Registry = restarted
	s.Bootstrap = upgraded
	after, err := s.bootstrapForOperation(ctx, op)
	if err != nil || Digest(after.Content) != Digest(before.Content) {
		t.Fatalf("legacy operation changed baseline after restart: %v", err)
	}
	newOp := Operation{ID: NewID(), WorkspaceID: a.WorkspaceID}
	if err = s.pinBootstrap(ctx, a, &newOp); err != nil || newOp.BootstrapVersionID != v.ID {
		t.Fatalf("new operation did not use selected default: %v", err)
	}
}

func TestFinalReviewUnknownLegacyBootstrapIsNeverInferredFromNewDefault(t *testing.T) {
	r, fx, a := registryFixture(t)
	ctx := context.Background()
	store := &Store{Pool: r.Pool}
	op := storeOperation(t, store, fx, "failed")
	s := &Service{Store: store, Registry: r, Bootstrap: r.Embedded}
	for i := 0; i < 2; i++ {
		if err := r.CaptureLegacy(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.bootstrapForOperation(ctx, op); err == nil {
			t.Fatal("operation with unknown history was pinned to the new baseline")
		}
		if _, err := r.ensure(ctx, a.WorkspaceID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFinalReviewBootstrapHTTPSeparatesHumanManagementAndWorkerDownloads(t *testing.T) {
	r, _, a := registryFixture(t)
	ctx := context.Background()
	_, version, _, err := r.List(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	h := &PlatformHost{Queries: db.New(r.Pool), Store: &Store{Pool: r.Pool}}
	s := &Service{Registry: r, Store: h.Store, Host: h}
	for _, tc := range []struct {
		name, method, path string
		task               bool
		status             int
	}{
		{"human cannot impersonate worker", "GET", "/bootstrap/versions/" + version + "/content", false, 403},
		{"task cannot list administrative versions", "GET", "/bootstrap-versions", true, 403},
		{"task cannot activate a version", "POST", "/bootstrap-versions/" + version + "/activate", true, 403},
		{"task cannot upload a version", "POST", "/bootstrap-versions", true, 403},
		{"unrelated task cannot download pinned content", "GET", "/bootstrap/versions/" + version + "/content", true, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("X-User-ID", a.UserID)
			req.Header.Set("X-Workspace-ID", a.WorkspaceID)
			if tc.task {
				req.Header.Set("X-Actor-Source", "task_token")
				req.Header.Set("X-Agent-ID", NewID())
				req.Header.Set("X-Task-ID", NewID())
			}
			w := httptest.NewRecorder()
			s.Router().ServeHTTP(w, req)
			requireCode(t, w, tc.status)
		})
	}
}

func TestFinalReviewConversationHistorySurvivesRuntimeUnbinding(t *testing.T) {
	h, fx, a, op := conversationFixture(t)
	// Multica intentionally retains agents and conversations after unbinding
	// their runtime. The plaza must retain read access to the same history.
	fx.Exec(t, `UPDATE agent SET runtime_id=NULL WHERE id=$1`, op.Context.ExecutorID)
	items, err := h.Conversations(context.Background(), a, op)
	if err != nil {
		t.Fatalf("unbound runtime hid operation history: %v", err)
	}
	if len(items) != 1 || items[0].SessionID != op.SessionID || items[0].CanSend || items[0].BlockedReason != "conversation_binding_changed" {
		t.Fatalf("unbound history must remain readable and not sendable: %+v", items)
	}
}

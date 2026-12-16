package agents

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestPlazaRoleTagEditAndFilterAreWorkspaceScoped(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, store, fx, "awaiting_review")
	op.Selection.Role = "tag:代码审查"
	release, err := store.Publish(ctx, op, packageFixture())
	if err != nil {
		t.Fatal(err)
	}
	published, err := store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := published.Selection.ListingID
	s, _, host := testService(t)
	s.Store = store
	router := s.Router()
	owner := Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}
	host.actor = owner
	assertTags := func(want ...string) {
		t.Helper()
		out := struct{ Roles []string }{}
		testutil.Call(t, router.ServeHTTP, httptest.NewRequest(http.MethodGet, "/roles", nil)).
			Want(200).JSON(&out)
		if !slices.Equal(out.Roles, want) {
			t.Fatalf("available tags = %v, want %v", out.Roles, want)
		}
	}
	assertTags("tag:代码审查")
	path := "/" + id + "/role"
	host.actor.WorkspaceID = NewID()
	assertTags()
	requireCode(t, callAPI(t, s, "PATCH", path, map[string]string{"role": "product"}), 404)
	host.actor = Actor{UserID: NewID(), WorkspaceID: owner.WorkspaceID, Human: true, WorkspaceAdmin: true}
	requireCode(t, callAPI(t, s, "PATCH", path, map[string]string{"role": "product"}), 404)
	host.actor = owner
	requireCode(t, callAPI(t, s, "PATCH", path, map[string]string{"role": "tag:"}), 400)
	requireCode(t, callAPI(t, s, "PATCH", path, map[string]string{"role": "tag:  Frontend  "}), 200)
	assertTags("tag:Frontend")

	query := url.Values{"role": {"tag:frontend"}, "q": {op.Selection.Name}}
	var result struct{ Items []Listing }
	testutil.Call(t, router.ServeHTTP, httptest.NewRequest(http.MethodGet, "/?"+query.Encode(), nil)).
		Want(200).JSON(&result)
	if len(result.Items) != 1 || result.Items[0].Role != "tag:Frontend" || result.Items[0].ReleaseID != release {
		t.Fatalf("tag edit must change the filter result without replacing the release: %+v", result.Items)
	}
	items, err := store.List(ctx, owner, CatalogFilter{Role: "development"})
	if err != nil || len(items) != 0 {
		t.Fatalf("custom tag collided with the built-in development role: %+v, %v", items, err)
	}

	next := storeOperation(t, store, fx, "awaiting_review")
	next.Selection.ListingID = id
	next.Selection.Role = ""
	if _, err = store.Publish(ctx, next, packageFixture()); err != nil {
		t.Fatal(err)
	}
	assertTags("tag:Frontend")
}

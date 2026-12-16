package agents

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWorkspacePolicyScopesListingsReleaseAndGovernance(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, s, fx, "awaiting_review")
	release, err := s.Publish(ctx, op, packageFixture())
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := s.Operation(ctx, op.ID)
	listing := saved.Selection.ListingID
	member := Actor{UserID: NewID(), WorkspaceID: fx.WorkspaceID}
	items, err := s.List(ctx, member, CatalogFilter{})
	if err != nil || len(items) != 1 || items[0].CanPublish || items[0].CanWithdraw {
		t.Fatalf("member scope %+v %v", items, err)
	}
	admin := member
	admin.WorkspaceAdmin = true
	items, err = s.List(ctx, admin, CatalogFilter{})
	if err != nil || !items[0].CanWithdraw || items[0].CanPublish {
		t.Fatal("admin gained publisher authority")
	}
	foreignOwner := Actor{UserID: fx.UserID, WorkspaceID: NewID(), WorkspaceAdmin: true}
	items, err = s.List(ctx, foreignOwner, CatalogFilter{})
	if err != nil || len(items) != 0 {
		t.Fatal("owner crossed workspace listing")
	}
	if _, _, _, err = s.Release(ctx, foreignOwner.WorkspaceID, listing, release); err == nil {
		t.Fatal("pinned release bypassed workspace")
	}
	if err = s.Withdraw(ctx, listing, foreignOwner); err == nil {
		t.Fatal("owner/admin withdrew across workspace")
	}
	if err = s.Withdraw(ctx, listing, member); err == nil {
		t.Fatal("ordinary member withdrew another publisher")
	}
	if err = s.Withdraw(ctx, listing, admin); err != nil {
		t.Fatal("workspace admin cannot govern listing", err)
	}
}
func TestPrivateOperationScopeRejectsSameOwnerInOtherWorkspace(t *testing.T) {
	s, _, h := testService(t)
	_, op := startInstallation(t, s, nil)
	h.actor.WorkspaceID = NewID()
	h.actor.WorkspaceAdmin = true
	requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID, nil), 404)
	requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID+"/conversations", nil), 404)
	h.actor.WorkspaceID = testWorkspace
	h.actor.UserID = NewID()
	requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID, nil), 404)
	h.actor.UserID = testUser
	body := selectionFixture()
	body.WorkspaceID = NewID()
	requireCode(t, callAPI(t, s, "POST", "/"+NewID()+"/install", body), 404)
}
func TestHostActorRequiresCurrentMembershipAndPinsTaskWorkspace(t *testing.T) {
	h, fx, a, _, _ := hostFixture(t)
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-User-ID", a.UserID)
	r.Header.Set("X-Workspace-ID", a.WorkspaceID)
	actor, err := h.Actor(r)
	if err != nil || !actor.WorkspaceAdmin {
		t.Fatalf("owner access %v", err)
	}
	other := fx.Workspace(t, "Other workspace", "other-"+NewID())
	r.Header.Set("X-Workspace-ID", other)
	if _, err = h.Actor(r); err == nil {
		t.Fatal("nonmember entered workspace")
	}
	h.ResolveWorkspace = func(*http.Request) (string, error) { return a.WorkspaceID, nil }
	r.Header.Set("X-Actor-Source", "task_token")
	r.Header.Set("X-Agent-ID", NewID())
	r.Header.Set("X-Task-ID", NewID())
	if _, err = h.Actor(r); err == nil {
		t.Fatal("task token fell back to human workspace resolver")
	}
}
func TestLegacyRolesNormalizeToThreePrimaryRoles(t *testing.T) {
	for _, value := range []string{"general", "architecture", "frontend", "backend", "development", ""} {
		if normalizeRole(value) != "development" {
			t.Fatal(value)
		}
	}
	for _, value := range []string{"product", "testing"} {
		if normalizeRole(value) != value {
			t.Fatal(value)
		}
	}
}

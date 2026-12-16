package agents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func snapshotFixture() *WorkspaceSnapshot {
	return &WorkspaceSnapshot{SchemaVersion: 1, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano), Skills: []SnapshotSkill{{Name: "coding", SHA256: strings.Repeat("a", 64), Origin: "baseline"}}, Repositories: []SnapshotRepository{{Path: "repos/dependency", Role: "code", Status: "remote-index", Branch: "master", Commit: strings.Repeat("a", 40), Index: "present-not-executed", Generation: "generation-1", Service: "https://ai-coding.example.invalid", SHA256: strings.Repeat("b", 64), Reason: "git-permission-denied"}}, Clients: []string{"claude"}, Checks: []SnapshotCheck{{Name: "configuration", Status: "pass"}}}
}
func TestWorkspaceSnapshotAcceptsIndexOnlyEvidenceAndRejectsFalseSourceClaims(t *testing.T) {
	if err := validateWorkspaceSnapshot(snapshotFixture()); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*WorkspaceSnapshot){
		"source claim":       func(s *WorkspaceSnapshot) { s.Repositories[0].SourceAvailable = true },
		"base repository":    func(s *WorkspaceSnapshot) { s.Repositories[0].Role = "meta" },
		"missing hash":       func(s *WorkspaceSnapshot) { s.Repositories[0].SHA256 = "" },
		"missing commit":     func(s *WorkspaceSnapshot) { s.Repositories[0].Commit = "" },
		"path traversal":     func(s *WorkspaceSnapshot) { s.Repositories[0].Path = "../private" },
		"server credentials": func(s *WorkspaceSnapshot) { s.Repositories[0].Service = "https://user:secret@index.test" },
		"failed check":       func(s *WorkspaceSnapshot) { s.Checks[0].Status = "failed" },
		"unknown version":    func(s *WorkspaceSnapshot) { s.SchemaVersion = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			s := snapshotFixture()
			mutate(s)
			if validateWorkspaceSnapshot(s) == nil {
				t.Fatal("invalid snapshot accepted")
			}
		})
	}
}
func TestWorkspaceSnapshotPermitsSkippedBusinessSourceOnly(t *testing.T) {
	s := snapshotFixture()
	s.Repositories = []SnapshotRepository{{Path: "repos/unavailable", Role: "code", Status: "source-unavailable", Index: "not-applicable"}}
	if err := validateWorkspaceSnapshot(s); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []SnapshotRepository{
		{Path: "platform-meta", Role: "meta", Status: "source-unavailable", Index: "not-applicable"},
		{Path: "repos/unavailable", Role: "code", Status: "source-unavailable", Index: "not-applicable", SourceAvailable: true},
		{Path: "repos/unavailable", Role: "code", Status: "source-unavailable", Index: "present-not-executed"},
	} {
		s.Repositories[0] = repo
		if validateWorkspaceSnapshot(s) == nil {
			t.Fatalf("accepted invalid source evidence: %+v", repo)
		}
	}
}
func TestInstallDerivesProductFromPublishedRelease(t *testing.T) {
	s, _, _ := testService(t)
	request := startRequest{Selection: selectionFixture()}
	request.ProductLine = ""
	request.InstallMode = "existing"
	w := callAPI(t, s, "POST", "/"+NewID()+"/install", request)
	requireCode(t, w, 201)
	var op Operation
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil {
		t.Fatal(err)
	}
	if op.Selection.ProductLine != "v8" {
		t.Fatalf("product not derived from release: %q", op.Selection.ProductLine)
	}
}
func TestCapabilitiesExcludeUnpublishedAndPrivateInstallationData(t *testing.T) {
	s, _, h := testService(t)
	w := callAPI(t, s, "GET", "/"+NewID()+"/capabilities", nil)
	requireCode(t, w, 200)
	body := w.Body.String()
	for _, private := range []string{"local_root", "receipt", "credentials", "workspace_id", "content\""} {
		if strings.Contains(body, private) {
			t.Fatalf("private field exposed: %s", private)
		}
	}
	h.actor.Human = false
	requireCode(t, callAPI(t, s, "GET", "/"+NewID()+"/capabilities", nil), 403)
}

func TestCatalogFiltersPublishersAndPaginatesWithoutDroppingOlderEntries(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	for i := 0; i < 55; i++ {
		op := storeOperation(t, s, fx, "awaiting_review")
		op.Context.OwnerName = "Catalog maintainer"
		op.Selection.Role = "frontend"
		if _, err := s.Publish(ctx, op, packageFixture()); err != nil {
			t.Fatal(err)
		}
	}
	actor := Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID}
	first, err := s.List(ctx, actor, CatalogFilter{Search: "Catalog maintainer", Author: fx.UserID, Role: "development"})
	if err != nil || len(first) != 51 {
		t.Fatalf("first page: %d, %v", len(first), err)
	}
	boundary := first[49]
	second, err := s.List(ctx, actor, CatalogFilter{Author: fx.UserID, Role: "development", BeforeTime: boundary.UpdatedAt.Format(time.RFC3339Nano), BeforeID: boundary.ID})
	if err != nil || len(second) != 5 {
		t.Fatalf("second page: %d, %v", len(second), err)
	}
	ids := map[string]bool{}
	for _, item := range first[:50] {
		ids[item.ID] = true
	}
	for _, item := range second {
		if ids[item.ID] {
			t.Fatal("cursor repeated an entry")
		}
		ids[item.ID] = true
	}
	other, err := s.List(ctx, actor, CatalogFilter{Author: NewID()})
	if err != nil || len(other) != 0 {
		t.Fatal("publisher filter leaked another publisher")
	}
}

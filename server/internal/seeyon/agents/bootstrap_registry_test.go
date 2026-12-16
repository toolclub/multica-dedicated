package agents

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func bootstrapFixtureFiles(t *testing.T) map[string]string {
	t.Helper()
	b, err := EmbeddedBootstrap()
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Files []File `json:"files"`
	}
	if err = json.Unmarshal(b.Content, &data); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range data.Files {
		files[f.Path] = f.Content
	}
	return files
}
func zipBootstrap(t *testing.T, files map[string]string, extraPath string, mode fs.FileMode) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, directory := range []string{"workspace-compose/", "workspace-compose/scripts/", "workspace-compose/assets/"} {
		h := &zip.FileHeader{Name: directory}
		h.SetMode(fs.ModeDir | 0o755)
		if _, err := z.CreateHeader(h); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range files {
		h := &zip.FileHeader{Name: "workspace-compose/" + name, Method: zip.Deflate}
		h.SetMode(0o644)
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if extraPath != "" {
		h := &zip.FileHeader{Name: extraPath, Method: zip.Deflate}
		h.SetMode(mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte("fixture"))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
func nextBootstrap(t *testing.T, version string) *Bootstrap {
	t.Helper()
	files := bootstrapFixtureFiles(t)
	files["assets/package-version.json"] = `{"schemaVersion":1,"name":"workspace-compose","version":"` + version + `"}`
	b, err := DecodeBootstrapArchive(zipBootstrap(t, files, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func TestBootstrapArchiveIsCleanCompleteAndDeterministic(t *testing.T) {
	files := bootstrapFixtureFiles(t)
	files["assets/workspace.yaml"] = "git:\n  token: NEVER_PUBLISH_THIS_READER_VALUE\n"
	b, err := DecodeBootstrapArchive(zipBootstrap(t, files, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b.Content, []byte("NEVER_PUBLISH_THIS_READER_VALUE")) {
		t.Fatal("reader preset retained")
	}
	embedded, _ := EmbeddedBootstrap()
	if !sameBootstrapFiles(embedded.Content, b.Content) {
		t.Fatal("canonical source archive changed embedded file content")
	}
	second, err := DecodeBootstrapArchive(zipBootstrap(t, files, "", 0))
	if err != nil || Digest(second.Content) != Digest(b.Content) {
		t.Fatal("archive order affects canonical release")
	}
}
func TestBootstrapArchiveRejectsUnsafeOrIncompletePackages(t *testing.T) {
	for name, modify := range map[string]func(map[string]string){
		"missing entry":      func(f map[string]string) { delete(f, "SKILL.md") },
		"missing dependency": func(f map[string]string) { delete(f, "vendor/js-yaml.mjs") },
		"wrong version": func(f map[string]string) {
			f["assets/package-version.json"] = `{"name":"workspace-compose","version":"2026.9.28.1"}`
		},
		"wrong skill":          func(f map[string]string) { f["SKILL.md"] = "---\nname: other\n---\n" },
		"unsupported identity": func(f map[string]string) { f["scripts/workspace-compose.mjs"] = "export {};" },
		"traversal":            func(f map[string]string) { f["scripts/../../escape.mjs"] = "x" },
		"credential template": func(f map[string]string) {
			f["assets/workspace.yaml.template"] += "\npassword: ordinary-literal-value\n"
		},
		"numeric credential":   func(f map[string]string) { f["assets/workspace.yaml.template"] += "\npassword: 123456789\n" },
		"yaml duplicate key":   func(f map[string]string) { f["assets/workspace.yaml.template"] = "token: value\ntoken: another\n" },
		"mixed yaml key":       func(f map[string]string) { f["assets/workspace.yaml.template"] = "token: literal\n1: x\n" },
		"credential filename":  func(f map[string]string) { f["assets/credentials.json"] = "{}" },
		"nul":                  func(f map[string]string) { f["scripts/extra.mjs"] = "\x00" },
		"normalized collision": func(f map[string]string) { f["scripts/ｗorkspace-actions.mjs"] = "x" },
		"device name":          func(f map[string]string) { f["assets/COM¹.md"] = "x" },
		"side-effect import":   func(f map[string]string) { f["scripts/extra.mjs"] = "import './missing.mjs';" },
		"bare import":          func(f map[string]string) { f["scripts/extra.mjs"] = "import something from 'not-bundled';" },
		"file ancestor":        func(f map[string]string) { f["assets/file"] = "x"; f["assets/file/child"] = "y" },
		"known secret":         func(f map[string]string) { f["references/secret.md"] = "Bearer abcdefghijklmnopqrstuvwxyz123456" },
	} {
		t.Run(name, func(t *testing.T) {
			files := bootstrapFixtureFiles(t)
			modify(files)
			if _, err := DecodeBootstrapArchive(zipBootstrap(t, files, "", 0)); err == nil {
				t.Fatal("unsafe package accepted")
			}
		})
	}
	if _, err := DecodeBootstrapArchive(zipBootstrap(t, bootstrapFixtureFiles(t), "workspace-compose/scripts/link", fs.ModeSymlink|0o777)); err == nil {
		t.Fatal("symbolic link accepted")
	}
	if _, err := DecodeBootstrapArchive([]byte("not zip")); err == nil {
		t.Fatal("nonzip accepted")
	}
}

func registryFixture(t *testing.T) (*BootstrapRegistry, *testutil.Fixture, Actor) {
	t.Helper()
	host, fx, a, _, _ := hostFixture(t)
	b, err := EmbeddedBootstrap()
	if err != nil {
		t.Fatal(err)
	}
	r := &BootstrapRegistry{Pool: host.Store.Pool, Embedded: b}
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_agent_bootstrap_legacy_pin", "seeyon_agent_bootstrap_event", "seeyon_agent_bootstrap_default", "seeyon_agent_bootstrap_version"} {
			_, _ = r.Pool.Exec(context.Background(), "DELETE FROM "+table+" WHERE workspace_id=$1", a.WorkspaceID)
		}
	})
	return r, fx, a
}
func TestBootstrapRegistryOwnerAdminMemberAndWorkspaceIsolation(t *testing.T) {
	r, fx, owner := registryFixture(t)
	ctx := context.Background()
	member := Actor{UserID: fx.User(t, "Member", "m-"+NewID()+"@example.test"), WorkspaceID: owner.WorkspaceID, Human: true, WorkspaceAdmin: true}
	fx.Member(t, owner.WorkspaceID, member.UserID, "member")
	admin := Actor{UserID: fx.User(t, "Admin", "a-"+NewID()+"@example.test"), WorkspaceID: owner.WorkspaceID, Human: true}
	fx.Member(t, owner.WorkspaceID, admin.UserID, "admin")
	items, initial, canManage, err := r.List(ctx, member)
	if err != nil || len(items) != 1 || canManage {
		t.Fatalf("member access: %v", err)
	}
	b := nextBootstrap(t, "2026.10.19.999")
	if _, err = r.Publish(ctx, member, b, ""); err == nil {
		t.Fatal("member forged admin flag")
	}
	if _, err = r.Activate(ctx, member, initial); err == nil {
		t.Fatal("member changed default")
	}
	if _, err = r.Events(ctx, member); err == nil {
		t.Fatal("member read administrative audit")
	}
	v, err := r.Publish(ctx, admin, b, strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Activate(ctx, owner, v.ID); err != nil {
		t.Fatal(err)
	}
	_, selected, manage, err := r.List(ctx, admin)
	if err != nil || selected != v.ID || !manage {
		t.Fatalf("admin default: %v", err)
	}
	if _, err = r.Activate(ctx, owner, initial); err != nil {
		t.Fatal(err)
	}
	events, err := r.Events(ctx, owner)
	if err != nil || len(events) != 3 {
		t.Fatalf("audit %d %v", len(events), err)
	}
	other := fx.Workspace(t, "Other", "other-"+NewID())
	fx.Member(t, other, owner.UserID, "owner")
	foreign := owner
	foreign.WorkspaceID = other
	if _, err = r.Activate(ctx, foreign, v.ID); err == nil {
		t.Fatal("owner crossed workspace with version ID")
	}
	if _, err = r.get(ctx, other, v.ID); err == nil {
		t.Fatal("foreign version content leaked")
	}
	fx.Cleanup(t, `DELETE FROM seeyon_agent_bootstrap_default WHERE workspace_id=$1`, other)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_bootstrap_version WHERE workspace_id=$1`, other)
	unjoined := member
	unjoined.WorkspaceID = other
	if _, _, _, err = r.List(ctx, unjoined); err == nil {
		t.Fatal("member listed another workspace")
	}
}
func TestBootstrapVersionsImmutableAndOperationsRemainPinned(t *testing.T) {
	r, _, a := registryFixture(t)
	ctx := context.Background()
	s := &Service{Registry: r, Bootstrap: r.Embedded}
	op := Operation{ID: NewID(), WorkspaceID: a.WorkspaceID}
	if err := s.pinBootstrap(ctx, a, &op); err != nil {
		t.Fatal(err)
	}
	old, err := s.bootstrapForOperation(ctx, op)
	if err != nil {
		t.Fatal(err)
	}
	v, err := r.Publish(ctx, a, nextBootstrap(t, "2026.10.19.999"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Activate(ctx, a, v.ID); err != nil {
		t.Fatal(err)
	}
	still, err := s.bootstrapForOperation(ctx, op)
	if err != nil || Digest(still.Content) != Digest(old.Content) {
		t.Fatal("active operation silently upgraded")
	}
	newOp := Operation{ID: NewID(), WorkspaceID: a.WorkspaceID}
	if err = s.pinBootstrap(ctx, a, &newOp); err != nil || newOp.BootstrapVersionID != v.ID {
		t.Fatal("new operation missed default")
	}
	replay, err := r.Publish(ctx, a, nextBootstrap(t, "2026.10.19.999"), "")
	if err != nil || replay.ID != v.ID {
		t.Fatal("same source not idempotent")
	}
	changed := nextBootstrap(t, "2026.10.19.999")
	changed.Content = append(changed.Content, ' ')
	var doc map[string]any
	_ = json.Unmarshal(changed.Content, &doc)
	doc["different"] = true
	raw, _ := json.Marshal(doc)
	changed.Content = raw
	// Whitespace alone is semantically identical; changing an actual file is not.
	var manifest struct {
		Format  string `json:"format"`
		Version string `json:"compose_version"`
		Files   []File `json:"files"`
	}
	_ = json.Unmarshal(changed.Content, &manifest)
	manifest.Files[0].Content += "changed"
	manifest.Files[0].SHA256 = Digest([]byte(manifest.Files[0].Content))
	changed.Content, _ = json.Marshal(manifest)
	if _, err = r.Publish(ctx, a, changed, ""); err == nil {
		t.Fatal("same version overwritten")
	}
	legacy := Operation{ID: NewID(), WorkspaceID: a.WorkspaceID}
	if _, err = s.bootstrapForOperation(ctx, legacy); err == nil {
		t.Fatal("missing legacy pin guessed current package")
	}
}

func TestBootstrapUpdatesSystemDefaultAndPreservesOperatorRollback(t *testing.T) {
	r, _, a := registryFixture(t)
	ctx := context.Background()
	current := r.Embedded
	r.Embedded = nextBootstrap(t, "2026.11.10.2")
	s := &Service{Registry: r}
	old := Operation{WorkspaceID: a.WorkspaceID}
	if err := s.pinBootstrap(ctx, a, &old); err != nil {
		t.Fatal(err)
	}
	r.Embedded = current
	fresh := Operation{WorkspaceID: a.WorkspaceID}
	if err := s.pinBootstrap(ctx, a, &fresh); err != nil {
		t.Fatal(err)
	}
	if fresh.BootstrapVersionID == old.BootstrapVersionID {
		t.Fatal("new installation retained old system default")
	}
	for _, op := range []struct {
		operation Operation
		version   string
	}{{old, "2026.11.10.2"}, {fresh, current.Version}} {
		pinned, err := s.bootstrapForOperation(ctx, op.operation)
		if err != nil || pinned.Version != op.version {
			t.Fatalf("expected pinned version %s: %v", op.version, err)
		}
	}
	if _, err := r.Activate(ctx, a, old.BootstrapVersionID); err != nil {
		t.Fatal(err)
	}
	if id, err := r.ensure(ctx, a.WorkspaceID); err != nil || id != old.BootstrapVersionID {
		t.Fatalf("operator rollback lost: %v", err)
	}
}

func TestBootstrapVersionCollisionKeepsManagementAvailable(t *testing.T) {
	r, _, a := registryFixture(t)
	ctx := context.Background()
	current := r.Embedded
	r.Embedded = nextBootstrap(t, "2026.11.10.2")
	old, err := r.ensure(ctx, a.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	files := bootstrapFixtureFiles(t)
	files["SKILL.md"] += "\nWorkspace-specific customization.\n"
	custom, err := DecodeBootstrapArchive(zipBootstrap(t, files, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Publish(ctx, a, custom, ""); err != nil {
		t.Fatal(err)
	}
	r.Embedded = current
	versions, id, manage, err := r.List(ctx, a)
	if err != nil || id != old || !manage || len(versions) != 2 {
		t.Fatalf("version collision prevented management or changed the default: %v", err)
	}
}
func TestBootstrapRegistryWaitsForWorkspaceDeletionLock(t *testing.T) {
	r, _, a := registryFixture(t)
	ctx := context.Background()
	if _, _, _, err := r.List(ctx, a); err != nil {
		t.Fatal(err)
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT id FROM workspace WHERE id=$1 FOR UPDATE`, a.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancel()
	if _, err = r.Publish(deadline, a, nextBootstrap(t, "2026.10.19.999"), ""); err == nil {
		t.Fatal("publish bypassed workspace deletion lock")
	}
}
func TestBootstrapArchiveEndpointEnforcesRoleBeforeReadingBody(t *testing.T) {
	r, fx, a := registryFixture(t)
	h := &PlatformHost{Queries: db.New(r.Pool), Store: &Store{Pool: r.Pool}}
	s := &Service{Registry: r, Host: h}
	m := fx.User(t, "Member", "upload-"+NewID()+"@example.test")
	fx.Member(t, a.WorkspaceID, m, "member")
	req := httptest.NewRequest("POST", "/bootstrap-versions", strings.NewReader("not a zip"))
	req.Header.Set("X-User-ID", m)
	req.Header.Set("X-Workspace-ID", a.WorkspaceID)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("member upload: %d %s", w.Code, w.Body.String())
	}
}

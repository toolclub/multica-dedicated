package agents

import (
	"encoding/json"
	"strings"
	"testing"
)

func receiptFixture(op Operation, p Package, sha string) Receipt {
	r := Receipt{Format: "seeyon.agent-installation/v1", OperationID: op.ID, PackageSHA256: sha, RequestedRoot: op.Selection.Root, ResolvedRoot: op.Selection.Root, Platform: "linux", ProductLine: p.Requirements.ProductLine, ComposeVersion: p.Requirements.ComposeVersion, Files: map[string]string{}, MaterializedFiles: map[string]string{}, BootstrapFiles: map[string]string{}, WorkspaceStatus: "ready", ExecutionPermissions: "full_access", Doctor: DoctorReceipt{Status: "passed", Checks: 8}}
	for _, file := range p.Files {
		r.Files[InstallPath(op.ID, file.Path)] = file.SHA256
		r.MaterializedFiles[InstallPath(op.ID, file.Path)] = file.SHA256
	}
	r.MaterializedFiles[".agents/seeyon/agents/"+op.ID+"/AGENTS.md"] = Digest([]byte(InstalledGuidance(op.ID, p)))
	bootstrap, err := EmbeddedBootstrap()
	if err != nil {
		panic(err)
	}
	r.BootstrapSHA256 = Digest(bootstrap.Content)
	r.ComposeVersion = bootstrap.Version
	var manifest struct {
		Files []File `json:"files"`
	}
	if err = json.Unmarshal(bootstrap.Content, &manifest); err != nil {
		panic(err)
	}
	for _, file := range manifest.Files {
		r.BootstrapFiles[".agents/skills/workspace-compose/"+file.Path] = file.SHA256
	}
	return r
}
func TestReceiptRequiresCompleteVerifiedMaterialization(t *testing.T) {
	p := packageFixture()
	_, sha, _ := EncodePackage(p)
	op := Operation{ID: NewID(), Selection: selectionFixture(), Context: Context{Provider: "codex"}}
	r := receiptFixture(op, p, sha)
	if err := ValidateReceipt(op, p, sha, r); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Receipt){"wrong operation": func(r *Receipt) { r.OperationID = NewID() }, "wrong package": func(r *Receipt) { r.PackageSHA256 = "wrong" }, "wrong requested path": func(r *Receipt) { r.RequestedRoot = "/another" }, "relative resolved path": func(r *Receipt) { r.ResolvedRoot = "elsewhere" }, "old version": func(r *Receipt) { r.ComposeVersion = "2026.01.01.1" }, "wrong product": func(r *Receipt) { r.ProductLine = "comi" }, "unsupported OS": func(r *Receipt) { r.Platform = "unknown" }, "not ready": func(r *Receipt) { r.WorkspaceStatus = "partial" }, "doctor blocked": func(r *Receipt) { r.Doctor.Status = "blocked" }, "no checks": func(r *Receipt) { r.Doctor.Checks = 0 }, "permission": func(r *Receipt) { r.ExecutionPermissions = "default" }, "missing file": func(r *Receipt) { r.Files = map[string]string{} }, "wrong file hash": func(r *Receipt) { r.Files[InstallPath(op.ID, p.Files[0].Path)] = "bad" }} {
		t.Run(name, func(t *testing.T) {
			v := receiptFixture(op, p, sha)
			mutate(&v)
			if ValidateReceipt(op, p, sha, v) == nil {
				t.Fatal("invalid receipt accepted")
			}
		})
	}
	op.Context.Provider = "unknown"
	if ValidateReceipt(op, p, sha, r) == nil {
		t.Fatal("incompatible provider accepted")
	}
}
func TestComposeVersionOrdering(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{{"2026.09.20.3", "2026.09.20.3", true}, {"2026.10.01.1", "2026.9.30.9", true}, {"2026.9.20.2", "2026.9.20.3", false}, {"future", "2026.9.20.3", false}} {
		if versionAtLeast(tc.a, tc.b) != tc.want {
			t.Fatalf("%s vs %s", tc.a, tc.b)
		}
	}
}
func TestInstalledInstructionsReferenceOnlyPackageGuidance(t *testing.T) {
	p := packageFixture()
	p.Files = append(p.Files, File{Path: "profile/rules.md"}, File{Path: "knowledge/experience.md"})
	op := Operation{ID: NewID()}
	text := InstalledInstructions(op, p)
	for _, path := range []string{InstallPath(op.ID, "profile/rules.md"), InstallPath(op.ID, "knowledge/experience.md")} {
		if !strings.Contains(text, path) {
			t.Fatalf("missing guidance %s", path)
		}
	}
}

func TestReceiptMaterializedAdaptersStayInDeclaredFiles(t *testing.T) {
	p := packageFixture()
	op := Operation{ID: NewID(), Selection: selectionFixture(), Context: Context{Provider: "codex"}}
	_, sha, _ := EncodePackage(p)
	r := receiptFixture(op, p, sha)
	r.MaterializedFiles = map[string]string{InstallPath(op.ID, p.Files[0].Path): p.Files[0].SHA256, ".claude/" + p.Files[0].Path: p.Files[0].SHA256, ".agents/seeyon/agents/" + op.ID + "/AGENTS.md": Digest([]byte(InstalledGuidance(op.ID, p)))}
	for _, client := range []string{".workbuddy", ".codebuddy"} {
		r.MaterializedFiles[client+"/"+p.Files[0].Path] = p.Files[0].SHA256
		for name, hash := range r.BootstrapFiles {
			if strings.HasPrefix(name, ".agents/") {
				r.BootstrapFiles[client+strings.TrimPrefix(name, ".agents")] = hash
			}
		}
	}
	if err := ValidateReceipt(op, p, sha, r); err != nil {
		t.Fatal(err)
	}
	bootstrap, err := EmbeddedBootstrap()
	if err != nil {
		t.Fatal(err)
	}
	if err = ValidateBootstrapReceipt(bootstrap, r); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../secret", ".seeyon-ai/config.json", "/Users/alice/private", ".claude/skills/undeclared/file.md"} {
		copy := receiptFixture(op, p, sha)
		copy.MaterializedFiles = map[string]string{name: sha}
		if ValidateReceipt(op, p, sha, copy) == nil {
			t.Fatalf("unexpected materialized path accepted %s", name)
		}
	}
	r.MaterializedFiles[".claude/"+p.Files[0].Path] = "not-a-hash"
	if ValidateReceipt(op, p, sha, r) == nil {
		t.Fatal("invalid materialized hash accepted")
	}
}

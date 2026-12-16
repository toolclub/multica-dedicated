package agents

import (
	"errors"
	"strings"
	"testing"
)

func packageFixture() Package {
	content := "---\nname: useful-review\ndescription: Review a bounded change.\n---\nCheck behavior and evidence.\n"
	return Package{Format: PackageFormat, Agent: Blueprint{Description: "A reusable reviewer", Instructions: "Review the requested change with evidence.", RecommendedProvider: "codex"}, Requirements: Requirements{ProductLine: "v8", ComposeVersion: "2026.09.20.3", NodeMajor: 18, Platforms: []string{"darwin", "linux", "win32"}, Providers: []string{"codex"}}, Files: []File{{Path: "skills/useful-review/SKILL.md", Content: content, SHA256: Digest([]byte(content))}}}
}

func TestAgentDescriptionMatchesExistingAgentLimit(t *testing.T) {
	for _, text := range []string{strings.Repeat("a", 255), strings.Repeat("界", 255), strings.Repeat("😀", 255)} {
		p := packageFixture()
		p.Agent.Description = text
		data, _, err := EncodePackage(p)
		if err != nil || !strings.Contains(string(data), text) {
			t.Fatalf("existing valid description was rejected or changed: %v", err)
		}
	}
	p := packageFixture()
	p.Agent.Description = strings.Repeat("界", 256)
	_, err := ValidatePackage(&p)
	var api *APIError
	if !errors.As(err, &api) || api.Status != 400 || api.Code != "agent_description_too_long" {
		t.Fatalf("want actionable description limit error, got %v", err)
	}
}

func TestNormalizeName(t *testing.T) {
	for _, raw := range []string{"  My   Agent ", "Ｍｙ Agent", "my agent"} {
		_, key, err := NormalizeName(raw)
		if err != nil || key != "my agent" {
			t.Fatalf("normalize %q: %q, %v", raw, key, err)
		}
	}
	for _, raw := range []string{" ", strings.Repeat("a", 65), "agent\u200b"} {
		if _, _, err := NormalizeName(raw); err == nil {
			t.Fatalf("accepted invalid name %q", raw)
		}
	}
}

func TestAllowedPath(t *testing.T) {
	for _, name := range []string{"profile/rules.md", "knowledge/experience.md", "skills/check/SKILL.md", "skills/check/references/a.md", "skills/check/scripts/run.py"} {
		if !AllowedPath(name) {
			t.Fatalf("rejected %s", name)
		}
	}
	for _, name := range []string{"../secret", "/etc/passwd", "C:\\Users\\me\\file", "skills/a/../b/SKILL.md", "skills/a//SKILL.md", "skills/a/.env", "skills/a/logininfo.txt", "skills/a/node_modules/a.js", "skills/a/CON.txt", "skills/a/LPT1.md", "skills/a/file.md ", "skills/a/payload.exe", ".memory/entries/raw.md", "workspace.yaml", ".seeyon-ai/config.json"} {
		if AllowedPath(name) {
			t.Fatalf("accepted %s", name)
		}
	}
}

func TestScanText(t *testing.T) {
	for _, text := range []string{"Use $GITLAB_TOKEN", `token: "${GITLAB_TOKEN}"`, "Run node with a project directory.", `api_key: "<your-key>"`} {
		if code := ScanText(text); code != "" {
			t.Fatalf("rejected safe reference: %s", code)
		}
	}
	for _, text := range []string{"-----BEGIN PRIVATE KEY-----", "https://alice:password@example.invalid/repo", "Bearer abcdefghijklmnopqrstuvwxyz", `password: "a-real-password-value"`, "/Users/alice/project", `C:\Users\alice\project`, "a\x00b"} {
		if ScanText(text) == "" {
			t.Fatal("private content was not detected")
		}
	}
}

func TestPackageValidationAndEncoding(t *testing.T) {
	p := packageFixture()
	data, sha, err := EncodePackage(p)
	if err != nil || sha != Digest(data) {
		t.Fatalf("encode: %v", err)
	}
	second, secondSHA, err := EncodePackage(p)
	if err != nil || string(data) != string(second) || sha != secondSHA {
		t.Fatal("package encoding is unstable")
	}
	p.Agent.Instructions = "Use /home/alice/private/config"
	findings, err := ValidatePackage(&p)
	if err != nil || len(findings) != 1 || findings[0].Code != "personal_absolute_path" {
		t.Fatalf("missing private content finding: %+v %v", findings, err)
	}
	if _, _, err := EncodePackage(p); err == nil {
		t.Fatal("published private content")
	}
}

func TestPackageRejectsUnsafeAndIncompleteFiles(t *testing.T) {
	cases := map[string]func(*Package){
		"format":    func(p *Package) { p.Format = "future/v2" },
		"hash":      func(p *Package) { p.Files[0].SHA256 = "wrong" },
		"duplicate": func(p *Package) { p.Files = append(p.Files, p.Files[0]) },
		"case collision": func(p *Package) {
			f := p.Files[0]
			f.Path = "skills/useful-review/skill.md"
			p.Files = append(p.Files, f)
		},
		"missing entry": func(p *Package) { p.Files[0].Path = "skills/useful-review/readme.md" },
		"wrong name": func(p *Package) {
			p.Files[0].Content = strings.Replace(p.Files[0].Content, "name: useful-review", "name: wrong", 1)
			p.Files[0].SHA256 = Digest([]byte(p.Files[0].Content))
		},
		"oversize": func(p *Package) {
			p.Files[0].Content = strings.Repeat("a", MaxFileBytes+1)
			p.Files[0].SHA256 = Digest([]byte(p.Files[0].Content))
		},
		"node":               func(p *Package) { p.Requirements.NodeMajor = 0 },
		"os":                 func(p *Package) { p.Requirements.Platforms = []string{"unknown"} },
		"provider":           func(p *Package) { p.Requirements.Providers = []string{"../shell"} },
		"empty instructions": func(p *Package) { p.Agent.Instructions = " " },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			p := packageFixture()
			change(&p)
			if _, err := ValidatePackage(&p); !errors.Is(err, ErrInvalidPackage) {
				t.Fatalf("expected invalid package: %v", err)
			}
		})
	}
}

func TestPackageScannerCoversMetadataAndFilenames(t *testing.T) {
	for name, change := range map[string]func(*Package){"provider": func(p *Package) { p.Requirements.Providers = []string{"glpat-abcdefghijklmno"} }, "product": func(p *Package) { p.Requirements.ProductLine = "glpat-abcdefghijklmno" }, "file name": func(p *Package) {
		p.Files = append(p.Files, File{Path: "skills/useful-review/glpat-abcdefghijklmno.md", Content: "reference", SHA256: Digest([]byte("reference"))})
	}, "model": func(p *Package) { p.Agent.RecommendedModel = "glpat-abcdefghijklmno" }} {
		t.Run(name, func(t *testing.T) {
			p := packageFixture()
			change(&p)
			findings, err := ValidatePackage(&p)
			if err != nil || len(findings) == 0 {
				t.Fatalf("metadata secret escaped %v %v", findings, err)
			}
		})
	}
}
func TestPackageRejectsCrossPlatformPathAndAncestorCollisions(t *testing.T) {
	for _, name := range []string{"skills/check/a\tb.md", "skills/check/a\u200bb.md", "skills/check/a?.md", "skills/check/a|b.md"} {
		if AllowedPath(name) {
			t.Fatalf("unsafe path accepted %q", name)
		}
	}
	p := packageFixture()
	for _, name := range []string{"skills/useful-review/note.md", "skills/useful-review/note.md/nested.txt"} {
		p.Files = append(p.Files, File{Path: name, Content: "text", SHA256: Digest([]byte("text"))})
	}
	if _, err := ValidatePackage(&p); err == nil {
		t.Fatal("file/ancestor collision accepted")
	}
}
func TestSkillFrontmatterAcceptsCRLFButRequiresClosingDelimiter(t *testing.T) {
	p := packageFixture()
	p.Files[0].Content = strings.ReplaceAll(p.Files[0].Content, "\n", "\r\n")
	p.Files[0].SHA256 = Digest([]byte(p.Files[0].Content))
	if _, err := ValidatePackage(&p); err != nil {
		t.Fatal(err)
	}
	p.Files[0].Content = "---\nname: useful-review\ndescription: test\n"
	p.Files[0].SHA256 = Digest([]byte(p.Files[0].Content))
	if _, err := ValidatePackage(&p); err == nil {
		t.Fatal("unterminated header accepted")
	}
}
func TestEncryptedKeysAndWindowsSuperscriptDevicesAreRejected(t *testing.T) {
	if ScanText("-----BEGIN ENCRYPTED PRIVATE KEY-----") == "" {
		t.Fatal("encrypted key is still private")
	}
	if AllowedPath("skills/check/COM¹.md") {
		t.Fatal("Windows device accepted")
	}
}

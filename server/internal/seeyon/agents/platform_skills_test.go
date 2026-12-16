package agents

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestPlatformSkillExportIncludesFilesWithPortableEntry(t *testing.T) {
	sk := service.AgentSkillData{ID: NewID(), Name: "Review expert", Description: "Review current task", Content: "# Review\nCheck evidence.", Files: []service.AgentSkillFileData{{Path: "references/checks.md", Content: "Check errors."}}}
	files, guidance, err := PortablePlatformSkills([]service.AgentSkillData{sk})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || !strings.Contains(files[0].Path, "multica-review-expert-") || !strings.Contains(guidance, "Review expert") {
		t.Fatal("source binding was not mapped")
	}
	p := packageFixture()
	p.Files = files
	if findings, err := ValidatePackage(&p); err != nil || len(findings) != 0 {
		t.Fatalf("nonportable export: %v %v", findings, err)
	}
	sk.Content = "---\r\nname: old-name\r\ndescription: Existing description\r\ndisable-model-invocation: true\r\n---\r\nBody"
	files, _, err = PortablePlatformSkills([]service.AgentSkillData{sk})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files[0].Content, "disable-model-invocation: true") || strings.Contains(files[0].Content, "name: old-name") {
		t.Fatal("frontmatter lost behavior or retained incorrect invocation name")
	}
}

func TestPlatformSkillSourceReferencesRoundTrip(t *testing.T) {
	sk := service.AgentSkillData{ID: NewID(), Name: "review", Content: `Example: {"password":"<登录密码>"}`,
		Files: []service.AgentSkillFileData{{Path: "scripts/login.js", Content: `const password = String(process.env.LOGIN_PASSWORD || '');`}}}
	files, _, err := PortablePlatformSkills([]service.AgentSkillData{sk})
	if err != nil {
		t.Fatal(err)
	}
	p := packageFixture()
	p.Files = files
	if _, _, err := EncodePackage(p); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{`const password = "fixture-secret";`, `password: str = "fixture-secret"`, `const password = ("fixture-secret");`, `const password = process.env.LOGIN || "fixture-secret";`, `password = os.getenv("LOGIN_PASSWORD", "fixture-secret")`} {
		sk.Files[0].Content = content
		if _, _, err := PortablePlatformSkills([]service.AgentSkillData{sk}); err == nil {
			t.Errorf("accepted embedded credential in %q", content)
		}
	}
}

func TestPlatformSkillsRejectSecretAndEscapingFiles(t *testing.T) {
	sk := service.AgentSkillData{ID: NewID(), Name: "example", Description: "Example", Content: "Use current workspace."}
	for _, file := range []service.AgentSkillFileData{{Path: "../../secret.md", Content: "x"}, {Path: "credentials.json", Content: "x"}, {Path: "notes.md", Content: "token: actual-private-token-123"}, {Path: "SKILL.md", Content: "different entry"}} {
		sk.Files = []service.AgentSkillFileData{file}
		if _, _, err := PortablePlatformSkills([]service.AgentSkillData{sk}); err == nil {
			t.Fatalf("accepted unsafe source %s", file.Path)
		}
	}
	sk.Files = nil
	sk.Content = "---\ninvalid: frontmatter"
	if _, _, err := PortablePlatformSkills([]service.AgentSkillData{sk}); err == nil {
		t.Fatal("accepted malformed entry")
	}
}

func TestPlatformSkillNamesDoNotCollideOnUUIDv7Timestamp(t *testing.T) {
	items := []service.AgentSkillData{
		{ID: "0198abcd-1234-7000-8000-000000000001", Name: "代码审查", Description: "Review", Content: "Review current code."},
		{ID: "0198abcd-1234-7000-8000-000000000002", Name: "接口测试", Description: "Test", Content: "Test current behavior."},
	}
	files, _, err := PortablePlatformSkills(items)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Path == files[1].Path {
		t.Fatal("UUIDv7 timestamp prefix caused filename collision")
	}
	p := packageFixture()
	p.Files = files
	if _, err = ValidatePackage(&p); err != nil {
		t.Fatal(err)
	}
}

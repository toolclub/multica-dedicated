package service

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/variables"
)

// The durable notice names the variables and points at My variables; any other
// error is not turned into a notice (spec C-10/C-11).
func TestVariableRefusalNotice(t *testing.T) {
	missing := &variables.MissingVariableError{Missing: []string{"GITLAB_TOKEN", "OTHER"}}
	content, ok := VariableRefusalNotice("Mika", missing)
	if !ok || !strings.Contains(content, "Mika") ||
		!strings.Contains(content, "GITLAB_TOKEN, OTHER") ||
		!strings.Contains(content, "My variables") {
		t.Fatalf("missing-variable notice = %q ok=%v", content, ok)
	}

	conflict := &variables.VariableConflictError{Conflicts: []string{"PATH"}}
	content, ok = VariableRefusalNotice("Mika", conflict)
	if !ok || !strings.Contains(content, "PATH") || !strings.Contains(content, "clash") {
		t.Fatalf("conflict notice = %q ok=%v", content, ok)
	}

	if _, ok := VariableRefusalNotice("Mika", errOther{}); ok {
		t.Fatal("an unrelated error must not produce a variable notice")
	}
}

type errOther struct{}

func (errOther) Error() string { return "boom" }

func TestVariableRefusalNoticeLocalized(t *testing.T) {
	missing := &variables.MissingVariableError{Missing: []string{"TOKEN"}}
	zh, ok := VariableRefusalNoticeLang("智能体", missing, "zh-CN")
	if !ok || !strings.Contains(zh, "个人变量") || !strings.Contains(zh, "TOKEN") {
		t.Fatalf("zh missing notice = %q ok=%v", zh, ok)
	}

	conflict := &variables.VariableConflictError{Conflicts: []string{"TOKEN"}}
	zhc, ok := VariableRefusalNoticeLang("智能体", conflict, "zh-CN")
	if !ok || !strings.Contains(zhc, "环境变量同名") || !strings.Contains(zhc, "TOKEN") {
		t.Fatalf("zh conflict notice = %q ok=%v", zhc, ok)
	}

	en, ok := VariableRefusalNoticeLang("Agent", conflict, "en-US")
	if !ok || !strings.Contains(en, "clash") {
		t.Fatalf("en conflict notice = %q ok=%v", en, ok)
	}
}

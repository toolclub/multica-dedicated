// Package privatescan identifies credentials and local identity data in portable documents.
package privatescan

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

var secretLiteral = regexp.MustCompile(`(?i)(?:\b(?:glpat-|sk-[a-z0-9]{8}|AKIA[A-Z0-9]{8})[a-z0-9_./+=-]{8,}|-----BEGIN (?:RSA |EC |OPENSSH |ENCRYPTED )?PRIVATE KEY-----|\bBearer\s+[a-z0-9._~+/=-]{16,}|https?://[^\s/@]+:[^\s/@]+@)`)
var privateHome = regexp.MustCompile(`(?i)(?:/Users/[^\s/]+|/home/[^\s/]+|[a-z]:[\\/]Users[\\/][^\s\\/]+)`)
var literalAssignment = regexp.MustCompile(`(?im)(?:[a-z0-9_]*api[_-]?key|[a-z0-9_]*token|[a-z0-9_]*password|[a-z0-9_]*secret)["']?\s*[:=]\s*([^\r\n]+)`)
var placeholder = regexp.MustCompile(`^(?:\$[A-Z_][A-Z0-9_]*|\$\{[A-Z_][A-Z0-9_]*\}|\{\{[A-Z_][A-Z0-9_]*\}\}|<[a-zA-Z][a-zA-Z0-9_-]*>)$`)
var environmentReference = regexp.MustCompile(`^(?:process\.env\.[A-Z_][A-Z0-9_]*|os\.environ\[["'][A-Z_][A-Z0-9_]*["']\]|os\.getenv\(["'][A-Z_][A-Z0-9_]*["']\))$`)

// Examples in skill documentation can embed placeholders inside shell commands or JSON.
const skillKey = `(?i)(?:[a-z0-9_]*api[_-]?key|[a-z0-9_]*token|[a-z0-9_]*password|[a-z0-9_]*secret)["']?[ \t]*[:=][ \t]*`
const skillPlaceholder = `(?:\$\{[a-zA-Z_][a-zA-Z0-9_]*\}|<[\p{L}][\p{L}\p{N}_.-]*>)`

var inlineSkillPlaceholder = regexp.MustCompile(skillKey + `(?:"` + skillPlaceholder + `"|'` + skillPlaceholder + `')`)

// A program can read a credential or pass it to a function. Check literal
// values and literal fallbacks in assignments, not variable or parameter names.
const typeAnnotation = `(?:[\w.]+[ \t]*=[ \t]*)?`
const credentialFallback = `(?:(?:[\w.$( \t]+(?:\|\||\?\?|\bor\b)|[\w.]+\([ \t]*["'][\w.-]+["'][ \t]*,)[ \t]*)?`
const literalValue = `(?:\([ \t]*)*("[^"\r\n]*"|'[^'\r\n]*'|\x60[^\x60\r\n]*\x60|[0-9]+)`

var scriptLiteral = regexp.MustCompile(skillKey + typeAnnotation + credentialFallback + literalValue)

// ScanPackageText applies source-aware checks only to Skill documentation and scripts.
func ScanPackageText(name, value string) string {
	if !strings.HasPrefix(name, "skills/") {
		return ScanText(value)
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs", ".cjs", ".ts", ".py":
		return scanText(value, scriptLiteral, true)
	case ".md":
		return scanText(value, literalAssignment, true)
	default:
		return ScanText(value)
	}
}

func ScanText(value string) string { return scanText(value, literalAssignment, false) }

func scanText(value string, assignments *regexp.Regexp, inlineExamples bool) string {
	if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		return "non_text_content"
	}
	if secretLiteral.MatchString(value) {
		return "credential_literal"
	}
	assignmentText := value
	if inlineExamples {
		assignmentText = inlineSkillPlaceholder.ReplaceAllString(value, "")
	}
	for _, match := range assignments.FindAllStringSubmatch(assignmentText, -1) {
		v := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(match[1]), ","))
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if placeholder.MatchString(v) || environmentReference.MatchString(strings.TrimSuffix(v, ";")) || v == "REDACTED" || v == "" || v == "null" || v == "None" || v == "string" || v == "str" {
			continue
		}
		return "credential_assignment"
	}
	if privateHome.MatchString(value) {
		return "personal_absolute_path"
	}
	return ""
}

func HasSecretLiteral(data []byte) bool { return secretLiteral.Match(data) }
func IsPlaceholder(value string) bool   { return placeholder.MatchString(value) }

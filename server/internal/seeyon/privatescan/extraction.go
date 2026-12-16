package privatescan

import (
	"github.com/multica-ai/multica/server/pkg/redact"
	"regexp"
	"strings"
	"unicode"
)

var unsafeExtractionText = regexp.MustCompile(`(?i)(?:</?(?:think|thinking|analysis|reasoning)\b|<\|(?:assistant|tool)|"(?:thinking|reasoning|tool_call|tool_result|input_json_delta)"\s*[:,}]|\b(?:BEGIN PRIVATE KEY|MULTICA_TOKEN|authorization:\s*bearer)\b|[[:alnum:]._%+-]+@[[:alnum:].-]+\.[[:alpha:]]{2,}|/Users/|/home/|[a-z]:[\\/]Users[\\/])`)

func CleanExtractionText(raw string) string {
	if strings.IndexFunc(raw, func(r rune) bool { return unicode.IsControl(r) && r != '\t' && r != '\r' && r != '\n' }) >= 0 || unsafeExtractionText.MatchString(raw) || ScanText(raw) != "" || redact.Text(raw) != raw {
		return ""
	}
	return strings.TrimSpace(raw)
}

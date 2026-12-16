package agents

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type extractionCheck struct {
	Runner  string `json:"runner"`
	Case    string `json:"case"`
	Outcome string `json:"outcome"`
}

var extractionCaseName = regexp.MustCompile(`^Test[A-Z][A-Za-z0-9]{5,71}$`)
var numericIdentity = regexp.MustCompile(`[0-9]{5,}|[a-f0-9]{16,}`)
var localTestPackage = regexp.MustCompile(`^\./[a-zA-Z0-9_/-]+$`)

func extractionGoTest(command string) bool {
	command = strings.TrimSpace(command)
	// Codex app-server may render the same command as a single shell argument.
	for _, prefix := range []string{"/bin/bash -lc ", "/bin/zsh -lc ", "/bin/sh -c "} {
		if inner, ok := strings.CutPrefix(command, prefix); ok && len(inner) > 2 && inner[0] == '\'' && inner[len(inner)-1] == '\'' {
			command = inner[1 : len(inner)-1]
			break
		}
	}
	if strings.ContainsAny(command, "\n\r\x00") {
		return false
	}
	args := strings.Fields(command)
	if len(args) < 4 || args[0] != "go" || args[1] != "test" {
		return false
	}
	jsonFlag, countFlag := false, false
	for i := 2; i < len(args); i++ {
		switch args[i] {
		case "-json":
			jsonFlag = true
		case "-count=1":
			countFlag = true
		case "-run":
			i++
			if i >= len(args) || !extractionCaseName.MatchString(args[i]) {
				return false
			}
		case ".":
		default:
			if !localTestPackage.MatchString(args[i]) {
				return false
			}
		}
	}
	return jsonFlag && countFlag
}

func decodeTestOutput(output string) string {
	output = strings.TrimSpace(output)
	// Claude's tool result is carried as the serialized SDK content value.
	if strings.HasPrefix(output, "\"") {
		var s string
		if json.Unmarshal([]byte(output), &s) != nil {
			return ""
		}
		return strings.TrimSpace(s)
	}
	if strings.HasPrefix(output, "[") {
		var b []struct{ Type, Text string }
		if json.Unmarshal([]byte(output), &b) != nil || len(b) != 1 || b[0].Type != "text" {
			return ""
		}
		return strings.TrimSpace(b[0].Text)
	}
	return output
}

// A case terminal event is evidence only after the same package and case have
// visibly started and the package has ended. Text "Output" fields are never used.
func caseSignals(output string) map[string]string {
	type event struct{ Action, Package, Test string }
	started := false
	terminal := ""
	pkg := ""
	cases := map[string]string{}
	for _, line := range strings.Split(decodeTestOutput(output), "\n") {
		var e event
		if terminal != "" || json.Unmarshal([]byte(line), &e) != nil || e.Package == "" {
			return nil
		}
		if !started {
			if e.Action != "start" || e.Test != "" {
				return nil
			}
			started = true
			pkg = e.Package
			continue
		}
		if e.Package != pkg {
			return nil
		}
		switch e.Action {
		case "run":
			if e.Test == "" {
				return nil
			}
			if _, seen := cases[e.Test]; seen {
				return nil
			}
			cases[e.Test] = "run"
		case "pass", "fail", "skip":
			if e.Test == "" {
				terminal = e.Action
				continue
			}
			if cases[e.Test] != "run" {
				return nil
			}
			cases[e.Test] = e.Action
		case "output", "pause", "cont", "bench":
		default:
			return nil
		}
	}
	if terminal != "pass" && terminal != "fail" {
		return nil
	}
	for name, state := range cases {
		if terminal == "pass" && state == "fail" {
			return nil
		}
		if !extractionCaseName.MatchString(name) || numericIdentity.MatchString(name) || cleanExtractionText(name) == "" || (state != "pass" && state != "fail") {
			delete(cases, name)
		}
	}
	return cases
}
func extractionChecks(calls []db.SeeyonExtractionTestCallsRow, final string) []extractionCheck {
	outcomes := map[string]string{}
	for _, call := range calls {
		if !extractionGoTest(call.Command) {
			continue
		}
		for name, outcome := range caseSignals(call.Output) {
			if !strings.Contains(final, name) {
				continue
			}
			if prior, exists := outcomes[name]; exists && prior != outcome {
				outcomes[name] = ""
			} else {
				outcomes[name] = outcome
			}
		}
	}
	names := make([]string, 0, len(outcomes))
	for name, outcome := range outcomes {
		if outcome != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var checks []extractionCheck
	for _, name := range names[:min(len(names), 8)] {
		checks = append(checks, extractionCheck{Runner: "go test", Case: name, Outcome: outcomes[name]})
	}

	return checks
}

var conditionalTestAssertion = regexp.MustCompile(`(?i)(?:如果|若是|倘若|一旦|预计|预期|应该|\bif\b|\bexpect(?:ed)?\b|\bshould\b|\bwould\b)`)

func verifiedTestMemory(quote string, checks []extractionCheck) (string, bool) {
	// The source can justify a named regression check and its observed result.
	// It cannot substantiate a universal business rule or a causal explanation.
	if uncertainOwnerStatement.MatchString(quote) || hypotheticalExtraction.MatchString(quote) || conditionalTestAssertion.MatchString(quote) {
		return "", false
	}
	// Native assistants often wrap the case in code ticks and emphasize its
	// status in Markdown, after describing the command in the same sentence.
	plain := strings.NewReplacer("`", "", "**", "", "__", "").Replace(quote)
	for _, c := range checks {
		outcomes := `(?:passed\b|passes\b|已通过|测试通过|通过)`
		if c.Outcome == "fail" {
			outcomes = `(?:failed\b|fails\b|未通过|测试失败|失败)`
		}
		pattern := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(c.Case) + `\b\s*(?:[:：]\s*)?` + outcomes + `(?:$|[[:space:]。.,，;；！!])`)
		if pattern.MatchString(plain) {
			return "Go regression check " + c.Case + " (" + c.Outcome + ").", true
		}
	}
	return "", false
}

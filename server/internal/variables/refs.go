// Package variables implements personal variables (spec: personal-variable
// credentials): a member's own free-named tokens/accounts that an agent
// references from its instructions or config, resolved against the task's
// initiator at dispatch time.
//
// by AI.Coding
package variables

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// NamePattern is the only accepted variable-name shape. Uppercase-only keeps
// the name unambiguous on case-insensitive Windows daemons, which would
// otherwise resolve "Gitlab_Token" and "GITLAB_TOKEN" to the same variable.
var NamePattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// reservedNames are well-known environment names that ordinary instruction
// prose mentions ("set $PATH", "read $HOME"). Treating them as references
// would fail-closed every run whose text happens to name them, so they are
// ignored: never injected, never a missing-variable reason.
var reservedNames = map[string]struct{}{
	"PATH": {}, "HOME": {}, "SHELL": {}, "USER": {}, "PWD": {}, "TMPDIR": {},
	"LANG": {}, "LC_ALL": {}, "TERM": {}, "TZ": {}, "TMP": {}, "TEMP": {},
	"OSTYPE": {}, "HOSTNAME": {}, "LOGNAME": {}, "SHLVL": {}, "EDITOR": {},
	"PAGER": {}, "IFS": {}, "RANDOM": {}, "SECONDS": {}, "LINENO": {},
}

// IsReserved reports whether name is a shell/system name that references must
// not treat as a personal variable.
func IsReserved(name string) bool {
	_, ok := reservedNames[name]
	return ok
}

// substitutionExcludedNames are deployment-managed credentials whose value must
// never be substituted into agent-authored configuration. They reach the
// runtime through their dedicated channel only (the process environment for
// instruction references, and GITLAB_TOKEN through the server-side proxy /
// GIT_ASKPASS helper instead of an env entry — spec C-13/CB-3). An operator
// stores the value as a personal variable, so without this list author-written
// `$GITLAB_TOKEN` in custom_env / custom_args / mcp_config would be replaced by
// the plaintext before the daemon ever sees the reservation.
var substitutionExcludedNames = map[string]struct{}{
	GitLabTokenName: {},
}

// IsSubstitutionExcluded reports whether a credential name is reserved to its
// deployment channel and therefore never used for config substitution.
func IsSubstitutionExcluded(name string) bool {
	_, ok := substitutionExcludedNames[name]
	return ok
}

// ValidName reports whether name may be stored as a personal variable.
func ValidName(name string) bool {
	return NamePattern.MatchString(name)
}

// ref is one reference occurrence inside a string.
type ref struct {
	start, end int
	name       string
}

// scanRefs finds $NAME and ${NAME} occurrences, treating a backslash before
// the dollar as an escape ("\$NAME" is literal text, not a reference). A
// dangling "${" without a closing brace is not a reference.
func scanRefs(text string) []ref {
	var out []ref
	for i := 0; i < len(text); i++ {
		if text[i] != '$' {
			continue
		}
		// Escaped: \$ is a literal dollar and consumed as two characters.
		if i > 0 && text[i-1] == '\\' {
			continue
		}
		j := i + 1
		if j < len(text) && text[j] == '{' {
			close := strings.IndexByte(text[j:], '}')
			if close < 0 {
				continue // dangling "${" is literal
			}
			name := text[j+1 : j+close]
			if !ValidName(name) {
				continue
			}
			out = append(out, ref{start: i, end: j + close + 1, name: name})
			i = j + close
			continue
		}
		start := j
		for j < len(text) && isNameByte(text[j]) {
			j++
		}
		if j == start {
			continue // bare $ or "$1"
		}
		name := text[start:j]
		if !ValidName(name) {
			continue
		}
		out = append(out, ref{start: i, end: j, name: name})
		i = j - 1
	}
	return out
}

func isNameByte(b byte) bool {
	return b == '_' || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// ParseRefs returns the distinct referenced names in first-seen order,
// excluding reserved system names. Duplicates collapse so one name is
// resolved (and audited) once.
func ParseRefs(text string) []string {
	var names []string
	seen := map[string]struct{}{}
	for _, r := range scanRefs(text) {
		if IsReserved(r.name) {
			continue
		}
		if _, dup := seen[r.name]; dup {
			continue
		}
		seen[r.name] = struct{}{}
		names = append(names, r.name)
	}
	return names
}

// InstructionRefs returns only the names referenced in the agent's
// instructions. Those become the process environment; config references are
// substituted in place instead, so they never need an env entry (spec C-8/C-9).
func InstructionRefs(agent db.Agent) []string {
	return ParseRefs(agent.Instructions)
}

// CollectRefs returns every variable name an agent references, across the
// config surfaces that support references (spec C-7): instructions, the MCP
// config, the custom environment values, and the custom args. Skill file
// contents are NOT scanned.
func CollectRefs(agent agentsecret.Settings) []string {
	var sb strings.Builder
	sb.WriteString(agent.Instructions)
	appendJSONStrings(&sb, agent.McpConfig)
	appendJSONStrings(&sb, agent.CustomEnv)
	appendJSONStrings(&sb, agent.CustomArgs)
	return ParseRefs(sb.String())
}

// CollectRefsFromConfigs returns the references in a set of raw JSON configs
// (workspace MCP server configs), reusing the same string-walk as CollectRefs.
func CollectRefsFromConfigs(raws ...[]byte) []string {
	var sb strings.Builder
	for _, raw := range raws {
		appendJSONStrings(&sb, raw)
	}
	return ParseRefs(sb.String())
}

// MergeRefs unions two reference lists, preserving order and dropping
// duplicates, so a name is resolved and audited once.
func MergeRefs(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, name := range list {
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}
	return out
}

// appendJSONStrings walks a JSON document and appends every string value, so
// a reference buried in {"mcpServers":{"x":{"env":{"TOKEN":"$GITLAB_TOKEN"}}}}
// is discovered without hardcoding the config shape.
func appendJSONStrings(sb *strings.Builder, raw []byte) {
	if len(raw) == 0 {
		return
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return
	}
	var walk func(any)
	walk = func(node any) {
		switch t := node.(type) {
		case string:
			sb.WriteString(" ")
			sb.WriteString(t)
		case []any:
			for _, item := range t {
				walk(item)
			}
		case map[string]any:
			for _, item := range t {
				walk(item)
			}
		}
	}
	walk(v)
}

// Substitute replaces every reference whose name is present in values,
// unescapes "\$" to a literal "$", and leaves unknown references untouched.
// It is deliberately single-pass: a value that itself contains "$" is never
// re-expanded (spec G10).
//
// Names in substitutionExcludedNames are never replaced, whatever the caller
// passes: SubstituteMap / SubstituteSlice / SubstituteJSON all funnel here, so
// this single check keeps deployment-managed credentials (GITLAB_TOKEN) out of
// every configuration channel (spec CB-3). Their literal `$NAME` stays visible,
// which is exactly what the runtime's dedicated channel consumes.
func Substitute(text string, values map[string]string) string {
	if len(text) == 0 {
		return text
	}
	refs := scanRefs(text)
	if len(refs) == 0 {
		// Still unescape, so a literal "\$X" renders as "$X".
		return strings.ReplaceAll(text, `\$`, `$`)
	}
	var sb strings.Builder
	prev := 0
	for _, r := range refs {
		sb.WriteString(text[prev:r.start])
		if v, ok := values[r.name]; ok && !IsSubstitutionExcluded(r.name) {
			sb.WriteString(v)
		} else {
			sb.WriteString(text[r.start:r.end])
		}
		prev = r.end
	}
	sb.WriteString(text[prev:])
	return strings.ReplaceAll(sb.String(), `\$`, `$`)
}

// SubstituteJSON walks a JSON document and applies Substitute to every string
// value, preserving the document shape. An unparsable document is returned
// unchanged (the claim path must not break on a malformed stored config).
func SubstituteJSON(raw []byte, values map[string]string) []byte {
	if len(raw) == 0 || len(values) == 0 {
		return raw
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	var walk func(any) any
	walk = func(node any) any {
		switch t := node.(type) {
		case string:
			return Substitute(t, values)
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
			return t
		case map[string]any:
			for k := range t {
				t[k] = walk(t[k])
			}
			return t
		}
		return node
	}
	out, err := json.Marshal(walk(v))
	if err != nil {
		return raw
	}
	return out
}

// customEnvNames returns the keys of an agent's custom environment, used to
// refuse a variable whose name the agent already defines itself (spec C-4).
func customEnvNames(raw []byte) map[string]struct{} {
	out := map[string]struct{}{}
	if len(raw) == 0 {
		return out
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return out
	}
	for k := range m {
		out[k] = struct{}{}
	}
	return out
}

// SubstituteMap substitutes every value of a string map (custom environment
// values) in place, preserving keys.
func SubstituteMap(in map[string]string, values map[string]string) map[string]string {
	if len(in) == 0 {
		return in
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = Substitute(v, values)
	}
	return out
}

// SubstituteSlice substitutes every element of a string slice (custom args).
func SubstituteSlice(in []string, values map[string]string) []string {
	if len(in) == 0 {
		return in
	}
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = Substitute(v, values)
	}
	return out
}

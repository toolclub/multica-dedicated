package variables

import (
	"reflect"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// by AI.Coding

func TestParseRefs(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"bare", "use $GITLAB_TOKEN now", []string{"GITLAB_TOKEN"}},
		{"braced", "use ${GITLAB_TOKEN} now", []string{"GITLAB_TOKEN"}},
		{"dedup", "$A and $A and ${A}", []string{"A"}},
		{"multiple preserves order", "$B then $A", []string{"B", "A"}},
		{"escaped is literal", `cost \$USD and $REAL`, []string{"REAL"}},
		{"dangling brace is literal", "${NOTCLOSED x", nil},
		{"lowercase rejected", "$lower", nil},
		{"digit start rejected", "$1 and $9x", nil},
		{"reserved ignored", "set $PATH and $HOME", nil},
		{"reserved mixed with real", "$PATH then $MY_TOKEN", []string{"MY_TOKEN"}},
		{"bare dollar", "100$ and $$", nil},
		{"underscore name", "$_X1", []string{"_X1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseRefs(tt.in)
			if len(got) == 0 && len(tt.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("ParseRefs(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestSubstitute(t *testing.T) {
	vals := map[string]string{"TOKEN": "s3cret", "USER": "bob"}
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"bare", "$TOKEN", "s3cret"},
		{"braced", "${TOKEN}", "s3cret"},
		{"embedded", "Bearer $TOKEN!", "Bearer s3cret!"},
		{"multiple", "$USER:$TOKEN", "bob:s3cret"},
		{"unknown left as-is", "$MISSING", "$MISSING"},
		{"escape unescaped", `\$TOKEN`, "$TOKEN"},
		{"escape plus real", `\$TOKEN $TOKEN`, "$TOKEN s3cret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Substitute(tt.in, vals); got != tt.want {
				t.Fatalf("Substitute(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// A value containing "$" must not be re-expanded (single pass, spec G10).
func TestSubstituteIsNotRecursive(t *testing.T) {
	got := Substitute("$A", map[string]string{"A": "$B", "B": "boom"})
	if got != "$B" {
		t.Fatalf("got %q, want %q (no recursion)", got, "$B")
	}
}

func TestSubstituteJSON(t *testing.T) {
	in := []byte(`{"mcpServers":{"gl":{"env":{"TOKEN":"$DEPLOY_TOKEN"},"url":"https://x/${HOST}"}}}`)
	got := SubstituteJSON(in, map[string]string{"DEPLOY_TOKEN": "t0k", "HOST": "gl.internal"})
	want := `{"mcpServers":{"gl":{"env":{"TOKEN":"t0k"},"url":"https://x/gl.internal"}}}`
	if string(got) != want {
		t.Fatalf("SubstituteJSON =\n%s\nwant\n%s", got, want)
	}
}

// The reserved deployment credential is never substituted into configuration
// (spec CB-3): its value reaches the runtime through the process environment and
// the GIT_ASKPASS helper only, so an author-written reference stays literal.
func TestSubstituteExcludesDeploymentReservedNames(t *testing.T) {
	values := map[string]string{
		GitLabTokenName: "glpat-secret",
		"OTHER_TOKEN":   "other-secret",
	}
	if got := Substitute("$"+GitLabTokenName, values); got != "$"+GitLabTokenName {
		t.Fatalf("Substitute kept reserved name = %q, want the literal reference", got)
	}
	if got := Substitute("${"+GitLabTokenName+"} $OTHER_TOKEN", values); got != "${"+GitLabTokenName+"} other-secret" {
		t.Fatalf("Substitute = %q, want reserved literal plus the other value", got)
	}

	env := SubstituteMap(map[string]string{"K": "$" + GitLabTokenName, "OK": "$OTHER_TOKEN"}, values)
	if env["K"] != "$"+GitLabTokenName || env["OK"] != "other-secret" {
		t.Fatalf("SubstituteMap = %v", env)
	}

	args := SubstituteSlice([]string{"--token", "$" + GitLabTokenName}, values)
	if args[1] != "$"+GitLabTokenName {
		t.Fatalf("SubstituteSlice = %v", args)
	}

	conf := SubstituteJSON(
		[]byte(`{"env":{"A":"$`+GitLabTokenName+`","B":"$OTHER_TOKEN"}}`),
		values,
	)
	if !strings.Contains(string(conf), `"A":"$`+GitLabTokenName+`"`) || !strings.Contains(string(conf), `"B":"other-secret"`) {
		t.Fatalf("SubstituteJSON = %s", conf)
	}

	// The reservation is a name-level rule, not a value-level one: the same
	// plaintext under another name is substituted normally, and a non-reserved
	// name that merely looks similar is unaffected.
	if !IsSubstitutionExcluded(GitLabTokenName) || IsSubstitutionExcluded("GITLAB_TOKEN_2") {
		t.Fatal("IsSubstitutionExcluded misclassifies names")
	}
}

func TestSubstituteJSONUnparsableUnchanged(t *testing.T) {
	in := []byte(`not json`)
	if got := SubstituteJSON(in, map[string]string{"X": "y"}); string(got) != "not json" {
		t.Fatalf("got %q, want unchanged", got)
	}
}

// CollectRefs scans instructions, MCP config, custom env values and custom
// args — and nothing else.
func TestCollectRefs(t *testing.T) {
	agent := agentsecret.Settings{
		Instructions: "call $API_TOKEN",
		McpConfig:    []byte(`{"mcpServers":{"x":{"env":{"K":"$MCP_TOKEN"}}}}`),
		CustomEnv:    []byte(`{"WRAPPED":"$ENV_TOKEN"}`),
		CustomArgs:   []byte(`["--auth", "$ARG_TOKEN"]`),
	}
	got := CollectRefs(agent)
	want := map[string]bool{"API_TOKEN": true, "MCP_TOKEN": true, "ENV_TOKEN": true, "ARG_TOKEN": true}
	if len(got) != len(want) {
		t.Fatalf("CollectRefs = %v, want %d distinct names", got, len(want))
	}
	for _, n := range got {
		if !want[n] {
			t.Fatalf("unexpected ref %q in %v", n, got)
		}
	}
}

func TestValidName(t *testing.T) {
	for _, ok := range []string{"A", "GITLAB_TOKEN", "_X", "A1_B2"} {
		if !ValidName(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"", "lower", "1A", "A-B", "A B", "A.B"} {
		if ValidName(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

// InstructionRefs must ignore config-only references: those are substituted in
// place, never exported as environment variables (spec C-8/C-9).
func TestInstructionRefsExcludesConfigReferences(t *testing.T) {
	agent := agentsecret.Settings{
		Instructions: "run with $CLI_TOKEN",
		McpConfig:    []byte(`{"mcpServers":{"x":{"env":{"K":"$MCP_ONLY"}}}}`),
		CustomEnv:    []byte(`{"WRAPPED":"$ENV_ONLY"}`),
		CustomArgs:   []byte(`["$ARG_ONLY"]`),
	}
	got := InstructionRefs(db.Agent{Instructions: agent.Instructions})
	if len(got) != 1 || got[0] != "CLI_TOKEN" {
		t.Fatalf("InstructionRefs = %v, want [CLI_TOKEN]", got)
	}
	// The union still sees all four, which is what the fail-closed check uses.
	if all := CollectRefs(agent); len(all) != 4 {
		t.Fatalf("CollectRefs = %v, want all four surfaces", all)
	}
}

func TestSubstituteMapAndSlice(t *testing.T) {
	values := map[string]string{"TOKEN": "t0k"}
	gotMap := SubstituteMap(map[string]string{"A": "$TOKEN", "B": "plain"}, values)
	if gotMap["A"] != "t0k" || gotMap["B"] != "plain" {
		t.Fatalf("SubstituteMap = %v", gotMap)
	}
	gotSlice := SubstituteSlice([]string{"--auth", "$TOKEN", "x"}, values)
	want := []string{"--auth", "t0k", "x"}
	for i := range want {
		if gotSlice[i] != want[i] {
			t.Fatalf("SubstituteSlice = %v, want %v", gotSlice, want)
		}
	}
}

func TestCollectRefsFromConfigsAndMerge(t *testing.T) {
	refs := CollectRefsFromConfigs(
		[]byte(`{"headers":{"Authorization":"Bearer $WS_TOKEN"}}`),
		[]byte(`{"env":{"K":"$WS_ONLY"}}`),
	)
	if len(refs) != 2 {
		t.Fatalf("CollectRefsFromConfigs = %v", refs)
	}
	merged := MergeRefs([]string{"A", "B"}, []string{"B", "C"})
	want := []string{"A", "B", "C"}
	if len(merged) != len(want) {
		t.Fatalf("MergeRefs = %v, want %v", merged, want)
	}
	for i := range want {
		if merged[i] != want[i] {
			t.Fatalf("MergeRefs = %v, want %v", merged, want)
		}
	}
	if got := MergeRefs([]string{"A"}, nil); len(got) != 1 || got[0] != "A" {
		t.Fatalf("MergeRefs with empty b = %v", got)
	}
}

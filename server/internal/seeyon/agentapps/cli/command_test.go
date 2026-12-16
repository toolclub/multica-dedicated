package appscli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps/taskbridge"
	"github.com/spf13/cobra"
)

const capability = "/ABCDEF0123456789abcdef012345"

func setup(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	root := t.TempDir()
	identity := taskbridge.Identity{TaskID: "task", AgentID: "agent", WorkspaceID: "ws"}
	cleanup, err := taskbridge.Write(root, identity, map[string]string{"figma": server.URL + capability})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	for key, value := range map[string]string{"MULTICA_TASK_CONFIG_ROOT": root, "MULTICA_TASK_ID": "task", "MULTICA_AGENT_ID": "agent", "MULTICA_WORKSPACE_ID": "ws"} {
		t.Setenv(key, value)
	}
	return root
}
func execute(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	command := NewCommand()
	command.SilenceErrors = true
	command.SilenceUsage = true
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&output)
	command.SetIn(strings.NewReader(stdin))
	command.SetArgs(args)
	err := command.Execute()
	return output.String(), err
}
func TestAppListPrintsOnlyIDsAndToolsPreservesSchemas(t *testing.T) {
	var calls atomic.Int32
	setup(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"probe","inputSchema":{"type":"object"}}]}}`)
	})
	output, err := execute(t, "", "list")
	if err != nil || output != "figma\n" || calls.Load() != 0 {
		t.Fatalf("invalid list output: %q", output)
	}
	output, err = execute(t, "", "tools", "figma")
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Tools []struct {
			Schema map[string]string `json:"inputSchema"`
		} `json:"tools"`
	}
	if json.Unmarshal([]byte(output), &result) != nil || len(result.Tools) != 1 || result.Tools[0].Schema["type"] != "object" {
		t.Fatal("tool schema missing from JSON output")
	}
}
func TestAppCallReadsInlineFileAndStdinWithoutLosingNativeErrors(t *testing.T) {
	var got []string
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Params struct {
				Arguments map[string]string `json:"arguments"`
			} `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("invalid request")
		}
		got = append(got, request.Params.Arguments["source"])
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"isError":true,"content":[{"type":"text","text":"declined"}]}}`)
	})
	path := filepath.Join(t.TempDir(), "arguments with spaces.json")
	if err := os.WriteFile(path, []byte(`{"source":"file"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		stdin string
		args  []string
	}{{"", []string{"--arguments", `{"source":"inline"}`}}, {"", []string{"--arguments-file", path}}, {`{"source":"stdin"}`, []string{"--arguments-file", "-"}}} {
		output, err := execute(t, test.stdin, append([]string{"call", "figma", "probe"}, test.args...)...)
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			IsError bool `json:"isError"`
			Private bool `json:"_multica_private_tool_result"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal([]byte(output), &result) != nil || !result.IsError || !result.Private || len(result.Content) != 1 || result.Content[0].Text != "declined" || strings.Contains(output, capability) {
			t.Fatal("native result or private marker was lost, or capability leaked")
		}
	}
	if strings.Join(got, ",") != "inline,file,stdin" {
		t.Fatalf("wrong argument sources: %v", got)
	}
}
func TestAppCommandsFailClosedAndDoNotOverrideRootIdentityHook(t *testing.T) {
	root := setup(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`) })
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", "")
	if _, err := execute(t, "", "list"); err == nil {
		t.Fatal("command used owner configuration without a task")
	}
	parent := &cobra.Command{Use: "multica", PersistentPreRunE: func(*cobra.Command, []string) error { return os.Setenv("MULTICA_TASK_CONFIG_ROOT", root) }}
	parent.AddCommand(NewCommand())
	var output bytes.Buffer
	parent.SetOut(&output)
	parent.SetArgs([]string{"app", "list"})
	if err := parent.Execute(); err != nil || output.String() != "figma\n" {
		t.Fatal("application command bypassed or replaced root identity restoration")
	}
}
func TestAppCallRejectsMalformedOrOversizedArgumentsWithoutNetwork(t *testing.T) {
	var calls atomic.Int32
	setup(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	for _, test := range []struct {
		stdin string
		args  []string
	}{{"", []string{"--arguments", "[]"}}, {"null", []string{"--arguments-file", "-"}}, {strings.Repeat(" ", taskbridge.MaxArgumentsBytes+1), []string{"--arguments-file", "-"}}, {"", []string{"--arguments", "{}", "--arguments-file", "-"}}, {"", []string{"--arguments-file", "/missing/secret-path"}}} {
		output, err := execute(t, test.stdin, append([]string{"call", "figma", "probe"}, test.args...)...)
		if err == nil || strings.Contains(output, capability) || strings.Contains(err.Error(), "secret-path") {
			t.Fatal("bad arguments were accepted or an error leaked private configuration")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid command reached network")
	}
}

func TestAppResultPrivacyMarkerCannotBeDisabledAndNonobjectsFailClosed(t *testing.T) {
	for _, input := range []string{`{"content":[],"isError":false,"_multica_private_tool_result":false}`, `{"structuredContent":{"count":9007199254740993},"isError":true}`} {
		var output bytes.Buffer
		if err := printResult(&output, json.RawMessage(input)); err != nil {
			t.Fatal(err)
		}
		var object map[string]json.RawMessage
		if json.Unmarshal(output.Bytes(), &object) != nil || string(object[taskbridge.PrivateResultMarker]) != "true" {
			t.Fatal("private output marker was missing or overridden")
		}
		if strings.Contains(input, "9007199254740993") && !strings.Contains(output.String(), "9007199254740993") {
			t.Fatal("structured result precision changed")
		}
	}
	for _, input := range []string{`[]`, `null`, `true`, `"private scalar"`, `not json`} {
		var output bytes.Buffer
		if err := printResult(&output, json.RawMessage(input)); err == nil || output.Len() != 0 {
			t.Fatal("non-object application result escaped without a private marker")
		}
	}
}

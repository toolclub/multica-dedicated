package workflowcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

const referenceID = "11111111-1111-4111-8111-111111111111"

func run(t *testing.T, handler http.HandlerFunc, stdin string, args ...string) (string, error) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	cmd := NewCommand(Dependencies{
		NewClient: func(*cobra.Command) (*cli.APIClient, error) {
			return cli.NewAPIClient(server.URL, "workspace", "mat_test"), nil
		},
		ResolveIssue: func(_ context.Context, _ *cli.APIClient, ref string) (string, error) {
			if ref != "DEMO-1" {
				return "", fmt.Errorf("unknown issue")
			}
			return referenceID, nil
		},
	})
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return output.String(), err
}

func TestUpdateAppliesReturnedVersionAndPreservesAuth(t *testing.T) {
	var calls []string
	output, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer mat_test" || r.Header.Get("X-Workspace-ID") != "workspace" {
			t.Error("lost request identity")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		switch r.Method {
		case "PATCH":
			if body["version"] != float64(3) {
				t.Errorf("version: %v", body)
			}
			fmt.Fprint(w, `{"version":4,"name":"Example"}`)
		case "POST":
			if body["version"] != float64(4) {
				t.Errorf("apply must use returned version: %v", body)
			}
			fmt.Fprint(w, `{"version":5,"active_revision":1}`)
		}
	}, `{"nodes":[],"edges":[]}`, "update", referenceID, "--file", "-", "--version", "3", "--apply")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || !strings.Contains(output, `"active_revision": 1`) {
		t.Fatalf("calls=%v output=%s", calls, output)
	}
}

func TestConflictDoesNotRetryOrApply(t *testing.T) {
	calls := 0
	_, err := run(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"error":"version conflict"}`)
	}, `{"nodes":[],"edges":[]}`, "update", referenceID, "--file", "-", "--version", "3", "--apply")
	if err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestFailedApplyExplainsDraftWasSaved(t *testing.T) {
	_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PATCH" {
			fmt.Fprint(w, `{"version":7}`)
			return
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(w, `{"error":"assignee is required"}`)
	}, `{"nodes":[],"edges":[]}`, "update", referenceID, "--file", "-", "--version", "6", "--apply")
	if err == nil || !strings.Contains(err.Error(), "draft saved at version 7") {
		t.Fatalf("err=%v", err)
	}
}

func TestListResolvesHumanIssueIdentifier(t *testing.T) {
	_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("issue_id") != referenceID {
			t.Errorf("query=%s", r.URL.RawQuery)
		}
		fmt.Fprint(w, `[]`)
	}, "", "list", "--issue", "DEMO-1")
	if err != nil {
		t.Fatal(err)
	}
}

func TestGraphAndVersionInputNeverWriteOnInvalidInput(t *testing.T) {
	for _, input := range []struct{ graph, version string }{
		{`{"nodes":[],"edges":[]}`, "0"}, {`null`, "1"}, {`{"graph":{"nodes":[],"edges":[]}}`, "1"},
		{`{"nodes":{},"edges":[]}`, "1"}, {`{"nodes":[],"edges":null}`, "1"},
		{`{"nodes":[],"edges":[]} trailing`, "1"}, {strings.Repeat(" ", maxGraphBytes+1), "1"},
	} {
		t.Run(input.version+fmt.Sprint(len(input.graph)), func(t *testing.T) {
			_, err := run(t, func(_ http.ResponseWriter, _ *http.Request) { t.Error("invalid input reached API") }, input.graph,
				"update", referenceID, "--file", "-", "--version", input.version)
			if err == nil {
				t.Fatal("invalid input succeeded")
			}
		})
	}
}

func TestListInheritedReferenceRequiresAnIssue(t *testing.T) {
	_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("inherit") != "true" || r.URL.Query().Get("issue_id") != referenceID {
			t.Errorf("query=%s", r.URL.RawQuery)
		}
		fmt.Fprint(w, `[]`)
	}, "", "list", "--issue", "DEMO-1", "--inherit")
	if err != nil {
		t.Fatal(err)
	}
	_, err = run(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid scope reached API") }, "", "list", "--inherit")
	if err == nil {
		t.Fatal("accepted ancestor lookup without issue")
	}
}

func TestCreateDraft(t *testing.T) {
	for _, template := range []bool{false, true} {
		args := []string{"create", "--name", "Development", "--file", "-"}
		path := apiBase
		if template {
			args = append(args, "--template")
			path = "/api/seeyon/workflows/templates"
		} else {
			args = append(args, "--project", referenceID)
		}
		output, err := run(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != path || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer mat_test" {
				t.Fatalf("wrong creation target or credentials: %s %s", r.Method, r.URL.Path)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["name"] != "Development" || body["graph"] == nil || !template && body["project_id"] != referenceID {
				t.Fatalf("body=%v", body)
			}
			fmt.Fprint(w, `{"id":"created","version":1}`)
		}, `{"nodes":[],"edges":[]}`, args...)
		if err != nil || !strings.Contains(output, "created") {
			t.Fatalf("result=%s error=%v", output, err)
		}
	}
}

func TestReadEditAndPublishTemplate(t *testing.T) {
	for _, test := range []struct {
		args           []string
		method, suffix string
	}{
		{[]string{"publish", referenceID, "--version", "2"}, "POST", "/publish"},
		{[]string{"get", referenceID, "--template"}, "GET", ""},
		{[]string{"update", referenceID, "--template", "--version", "2", "--file", "-"}, "PATCH", ""},
	} {
		t.Run(test.args[0], func(t *testing.T) {
			_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != test.method || r.URL.Path != templateAPI+"/"+referenceID+test.suffix {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				fmt.Fprint(w, `{"published":true,"active_revision":3}`)
			}, `{"nodes":[],"edges":[]}`, test.args...)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCreateFromPublishedRevision(t *testing.T) {
	_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if r.Method != "POST" || r.URL.Path != apiBase || body["template_id"] != referenceID || body["template_revision"] != float64(2) || body["graph"] != nil {
			t.Fatalf("template provenance lost: %v", body)
		}
		fmt.Fprint(w, `{"version":1}`)
	}, "", "create", "--name", "Address book", "--from-template", referenceID, "--template-revision", "2")
	if err != nil {
		t.Fatal(err)
	}
}

func TestApplyStartUsesAppliedHashAndReturnsExecution(t *testing.T) {
	var calls []string
	out, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		switch r.URL.Path {
		case apiBase + "/" + referenceID + "/apply":
			fmt.Fprint(w, `{"active_revision":2,"execution_state":"unconfirmed","active_plan_hash":"chosen"}`)
		case apiBase + "/" + referenceID + "/execution/confirm":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["plan_hash"] != "chosen" {
				t.Fatal(body, err)
			}
			fmt.Fprint(w, `{"state":"active","nodes":[{"issue_id":"verified-node"}]}`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}, "", "apply", referenceID, "--version", "1", "--start")
	if err != nil || len(calls) != 2 || !strings.Contains(out, "verified-node") {
		t.Fatal(out, calls, err)
	}
}

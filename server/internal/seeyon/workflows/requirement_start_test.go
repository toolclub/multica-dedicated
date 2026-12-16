package workflows

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestRequirementStartCapturesAndInheritsScope(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	project := f.Project(t, "Organization")
	other := f.Project(t, "Other")
	runtime := f.Runtime(t, "Local runtime")
	agent := f.Agent(t, "Mika", runtime)
	chat := f.ChatSession(t, agent, testutil.Cols{"project_id": project})
	wrongChat := f.ChatSession(t, agent, testutil.Cols{"project_id": other})
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Review the <requirement_start> field", "graph": f.graph(), "project_id": project}, 201)
	id := ref["id"].(string)
	ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)

	ws, user := uid(f.ws), uid(f.user)
	selected := WithSelection(ctx, id, int32(ref["active_revision"].(float64)), f.user)
	start, err := WithRequirementStart(selected, RequirementStartInput{Version: " V8.3 ", Module: "通讯录"}, id, true)
	if err != nil {
		t.Fatal(err)
	}
	wrong := f.Task(t, agent, testutil.Cols{"chat_session_id": wrongChat, "runtime_id": runtime})
	if err := Capture(start, f.q, ws, user, uid(wrongChat), pgtype.UUID{}, uid(wrong)); err == nil || err.Error() != "workflow_project_mismatch" {
		t.Fatalf("mismatched project accepted: %v", err)
	}
	first := f.Task(t, agent, testutil.Cols{"chat_session_id": chat, "runtime_id": runtime})
	if err := Capture(start, f.q, ws, user, uid(chat), pgtype.UUID{}, uid(first)); err != nil {
		t.Fatal(err)
	}
	rows, err := SnapshotRefs(ctx, f.q, []pgtype.UUID{uid(first)})
	if err != nil {
		t.Fatal(err)
	}
	card := RequirementStartForMessage(rows[first])
	if card == nil || card.ProjectID != project || card.ProjectName != "Organization" || card.Version != "V8.3" || card.Module != "通讯录" {
		t.Fatalf("unexpected card: %+v", card)
	}
	assertRequirementScope := func(taskID pgtype.UUID) {
		t.Helper()
		task, err := f.q.GetAgentTask(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		payload, err := TaskContextV2(ctx, f.q, task)
		if err != nil || payload == nil || !strings.Contains(payload.Summary, `"version":"V8.3","module":"通讯录"`) {
			t.Fatalf("v2 delivery lost the authoritative quick-start scope: %+v (%v)", payload, err)
		}
		if strings.Count(payload.Summary, "preserve the node’s path order") != 1 || !strings.Contains(payload.Summary, "already receive these values") {
			t.Fatalf("v2 must send the original path order rule once: %q", payload.Summary)
		}
	}
	assertRequirementScope(uid(first))
	bound := f.request(t, "GET", "/references/"+id, nil, 200)
	f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(bound), "project_id": other}, 409)

	parent := f.Issue(t, "Parent", testutil.Cols{"project_id": project})
	f.request(t, "POST", "/references/"+id+"/bind", map[string]any{"version": version(bound), "issue_id": parent}, 200)
	child := f.Issue(t, "Node", testutil.Cols{"project_id": project, "parent_issue_id": parent})
	nodeRun := f.Task(t, agent, testutil.Cols{"issue_id": child, "runtime_id": runtime})
	task, err := f.q.GetAgentTask(ctx, uid(nodeRun))
	if err != nil {
		t.Fatal(err)
	}
	content, err := TaskContext(ctx, f.q, task)
	if err != nil || !strings.Contains(content, `"version":"V8.3"`) || !strings.Contains(content, `"module":"通讯录"`) {
		t.Fatalf("missing scope in node context: %s (%v)", content, err)
	}
	if strings.Count(content, "preserve the node’s path order") != 1 {
		t.Fatalf("legacy worker lost the path order rule: %q", content)
	}
	assertRequirementScope(task.ID)
	snapshot, err := f.q.SeeyonGetWorkflowTaskSnapshot(ctx, task.ID)
	if err != nil || RequirementStartForMessage(snapshot) != nil {
		t.Fatalf("descendant unexpectedly became the kickoff: %v", err)
	}
	followUp := f.Task(t, agent, testutil.Cols{"chat_session_id": chat, "runtime_id": runtime})
	if err := Capture(start, f.q, ws, user, uid(chat), pgtype.UUID{}, uid(followUp)); err == nil || err.Error() != "workflow_requirement_start_used" {
		t.Fatalf("repeat kickoff accepted: %v", err)
	}
}

func TestRequirementStartRejectsMissingWorkflowAndUnsafeDirectory(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, version, module, ref string
		mika                       bool
	}{
		{"blank version", " ", "", "ref", true},
		{"path", "../v8", "", "ref", true},
		{"module traversal", "v8", "..", "ref", true},
		{"separator", "v8", "a\\b", "ref", true},
		{"control", "v8\n1", "", "ref", true},
		{"missing attachment", "v8", "", "", true},
		{"non-coordinator", "v8", "", "ref", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := WithRequirementStart(ctx, RequirementStartInput{Version: tc.version, Module: tc.module}, tc.ref, tc.mika); err == nil {
				t.Fatal("invalid start accepted")
			}
		})
	}
}

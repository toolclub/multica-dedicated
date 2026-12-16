package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestOrchestrationProjectStatusCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name string
		def  issueworkflow.Definition
		code string
	}{
		{"default permits hidden backlog", issueworkflow.Definition{IsDefault: true, Steps: []issueworkflow.Step{{StatusKey: "todo"}, {StatusKey: "done"}, {StatusKey: "cancelled"}}}, ""},
		{"named needs backlog", issueworkflow.Definition{Steps: []issueworkflow.Step{{StatusKey: "todo"}, {StatusKey: "done"}, {StatusKey: "cancelled"}}}, "workflow_project_statuses_required"},
		{"named needs review", issueworkflow.Definition{Steps: []issueworkflow.Step{{StatusKey: "backlog"}, {StatusKey: "todo"}, {StatusKey: "in_progress"}, {StatusKey: "done"}, {StatusKey: "cancelled"}}}, "workflow_project_statuses_required"},
		{"named with custom columns", issueworkflow.Definition{Steps: []issueworkflow.Step{{StatusKey: "backlog"}, {StatusKey: "todo"}, {StatusKey: "in_progress"}, {StatusKey: "in_review"}, {StatusKey: "security_review"}, {StatusKey: "done"}, {StatusKey: "cancelled"}}}, ""},
		{"named automatic handoff", issueworkflow.Definition{Steps: []issueworkflow.Step{{StatusKey: "backlog"}, {StatusKey: "todo", Handler: issueworkflow.Handler{Type: issueworkflow.HandlerProjectLead}}, {StatusKey: "in_progress"}, {StatusKey: "in_review"}}}, ""},
		{"default automatic handoff", issueworkflow.Definition{IsDefault: true, Steps: []issueworkflow.Step{{StatusKey: "todo", Handler: issueworkflow.Handler{Type: issueworkflow.HandlerAgent, ID: "worker"}}}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateOrchestrationProjectDefinition(tc.def)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			guardCode(t, err, tc.code)
		})
	}
}

func TestOrchestrationProjectRejectsBeforeConfirmationAndRechecksNativeOperation(t *testing.T) {
	f, o, id, _, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	steps, _ := issueworkflow.EncodeKeys([]string{"todo", "done", "cancelled"})
	pipeline, err := f.q.CreateIssueWorkflow(ctx, db.CreateIssueWorkflowParams{WorkspaceID: ws, Name: "Project pipeline", InitialStatusKey: "todo", Steps: steps, OwnerID: user})
	if err != nil {
		t.Fatal(err)
	}
	f.Cleanup(t, "DELETE FROM issue_workflow WHERE id=$1", pipeline.ID)
	if _, err := f.q.SetProjectWorkflow(ctx, db.SetProjectWorkflowParams{WorkspaceID: ws, ID: uid(f.project), WorkflowID: pipeline.ID}); err != nil {
		t.Fatal(err)
	}
	status, err := o.Status(ctx, ws, doc)
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Confirm(ctx, ws, doc, user, status.PlanHash, false)
	guardCode(t, err, "workflow_project_statuses_required")
	if _, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: doc}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("incompatible confirmation persisted execution: %v", err)
	}

	steps, _ = issueworkflow.EncodeKeys([]string{"backlog", "todo", "in_progress", "in_review", "done", "cancelled"})
	if _, err := f.q.UpdateIssueWorkflow(ctx, db.UpdateIssueWorkflowParams{WorkspaceID: ws, ID: pipeline.ID, Name: pipeline.Name, InitialStatusKey: "todo", Steps: steps}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Confirm(ctx, ws, doc, user, status.PlanHash, false); err != nil {
		t.Fatal(err)
	}

	steps, _ = issueworkflow.EncodeKeys([]string{"todo", "done", "cancelled"})
	if _, err := f.q.UpdateIssueWorkflow(ctx, db.UpdateIssueWorkflowParams{WorkspaceID: ws, ID: pipeline.ID, Name: pipeline.Name, InitialStatusKey: "todo", Steps: steps}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, err = ExecuteNativeIssueOperation(ctx, f.q, WorkflowOperation{Generation: 1, WorkspaceID: ws, DocumentID: doc, Kind: "create_parent"}, func(context.Context, WorkflowOperation, string, string, any, string) (json.RawMessage, error) {
		calls++
		return []byte("{}"), nil
	})
	guardCode(t, err, "workflow_project_statuses_required")
	if calls != 0 {
		t.Fatal("native mutation ran after project configuration changed")
	}
}

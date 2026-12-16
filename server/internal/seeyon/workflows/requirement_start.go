package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type RequirementStartInput struct {
	Version string `json:"version"`
	Module  string `json:"module,omitempty"`
}

type RequirementStart struct {
	RequirementStartInput
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
}

type requirementStartRecord struct {
	RequirementStart
	FirstTaskID string `json:"first_task_id"`
}

type requirementStartKey struct{}

func WithRequirementStart(ctx context.Context, input RequirementStartInput, referenceID string, isHumanMikaChat bool) (context.Context, error) {
	if !isHumanMikaChat || referenceID == "" {
		return ctx, Fail(422, "workflow_requirement_start_invalid")
	}
	input.Version = strings.TrimSpace(input.Version)
	input.Module = strings.TrimSpace(input.Module)
	if !validDirectorySegment(input.Version) || (input.Module != "" && !validDirectorySegment(input.Module)) {
		return ctx, Fail(422, "workflow_requirement_start_invalid")
	}
	return context.WithValue(ctx, requirementStartKey{}, input), nil
}

func validDirectorySegment(value string) bool {
	return value != "" && value != "." && value != ".." &&
		utf8.RuneCountInString(value) <= 80 &&
		!strings.ContainsAny(value, "/\\") && strings.IndexFunc(value, unicode.IsControl) < 0
}

// Called under the same session/document locks as the first message capture.
func captureRequirementStart(ctx context.Context, q *db.Queries, d *db.SeeyonWorkflowDocument, chat, task pgtype.UUID) error {
	input, ok := ctx.Value(requirementStartKey{}).(RequirementStartInput)
	if !ok {
		return nil
	}
	if !chat.Valid || !task.Valid || d.ChatSessionID.Valid || d.IssueID.Valid || len(d.RequirementStart) != 0 {
		return Fail(409, "workflow_requirement_start_used")
	}
	hasMessage, err := q.ChatSessionHasPublicUserMessage(ctx, chat)
	if err != nil {
		return err
	}
	if hasMessage {
		return Fail(409, "workflow_requirement_start_used")
	}
	session, err := q.GetChatSession(ctx, chat)
	if err != nil {
		return err
	}
	if !d.ProjectID.Valid || d.ProjectID != session.ProjectID || d.WorkspaceID != session.WorkspaceID {
		return Fail(422, "workflow_project_mismatch")
	}
	project, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: d.ProjectID, WorkspaceID: d.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Fail(404, "workflow_project_unavailable")
	}
	if err != nil {
		return err
	}
	record := requirementStartRecord{
		RequirementStart: RequirementStart{RequirementStartInput: input, ProjectID: str(project.ID), ProjectName: project.Title},
		FirstTaskID:      str(task),
	}
	d.RequirementStart, err = json.Marshal(record)
	if err != nil {
		return err
	}
	d.ProjectLocked = true
	return q.SeeyonSetWorkflowRequirementStart(ctx, db.SeeyonSetWorkflowRequirementStartParams{
		WorkspaceID: d.WorkspaceID, ID: d.ID, RequirementStart: d.RequirementStart,
	})
}

func RequirementStartForMessage(snapshot db.SeeyonWorkflowTaskSnapshot) *RequirementStart {
	var record requirementStartRecord
	if len(snapshot.RequirementStart) > 0 && json.Unmarshal(snapshot.RequirementStart, &record) == nil &&
		record.FirstTaskID == str(snapshot.TaskID) && record.ProjectID != "" && record.Version != "" {
		return &record.RequirementStart
	}
	return nil
}

func requirementStartContext(raw []byte) string {
	var record requirementStartRecord
	if len(raw) == 0 || json.Unmarshal(raw, &record) != nil || record.ProjectID == "" || record.Version == "" {
		return ""
	}
	data, err := json.Marshal(record.RequirementStart)
	if err != nil {
		return ""
	}
	return "\n<requirement_start>\n" + string(data) + "\nThese values override conflicting chat and files. Agent runs already receive these values. Skip redundant kickoff comments. When substituting fields, preserve the node’s path order over field order or a coordinator paraphrase. If a required module is missing, check project context then ask before publishing.\n</requirement_start>\n"
}

// A member-authored workflow name or handoff can quote the marker. Only the
// complete canonical prefix proves that the captured scope is already present.
func withRequirementStartSummary(summary, requirement string) string {
	if requirement == "" {
		return summary
	}
	prefix := strings.TrimSpace(requirement) + "\n\n"
	if strings.HasPrefix(summary, prefix) {
		return summary
	}
	return prefix + strings.TrimSpace(summary)
}

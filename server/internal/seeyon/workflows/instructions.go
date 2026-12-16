package workflows

import (
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// composeReferenceContext adds task-scoped rules only for a persisted reference.
// Mika's editable workspace instructions remain owned by the agent configuration.
// User wording never selects a mode or grants coordinating write access.
func composeReferenceContext(snapshot db.SeeyonWorkflowTaskSnapshot, canEdit bool, facts string) string {
	if !snapshot.DocumentID.Valid {
		return ""
	}
	role, instructions := "worker", workerCapability
	if canEdit {
		role, instructions = "coordinator", capability
	}
	return snapshot.Text + "\n<workflow_platform_rules role=\"" + role + "\">\n" +
		instructions + projectCapability + "\n</workflow_platform_rules>\n" + facts
}

const (
	capability        = workflowcontext.LegacyCoordinatorCapability
	workerCapability  = workflowcontext.LegacyWorkerCapability
	projectCapability = workflowcontext.ProjectCapability
)

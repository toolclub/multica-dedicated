package handler

import (
	"net/http"
	"strings"
	"unicode"

	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// Handle only a provider-generated envelope before either persistent chat or
// the synthesized issue comment sees it. A legitimate silent tool run never
// enters this path, and a rejected reply retains the workdir and branch.
func (h *Handler) normalizePiCompletion(w http.ResponseWriter, r *http.Request, claimed db.AgentTaskQueue, taskID, workspaceID string, req *TaskCompleteRequest) bool {
	first := strings.TrimLeftFunc(req.Output, func(r rune) bool { return r == '\uFEFF' || unicode.IsSpace(r) })
	if !strings.HasPrefix(first, "<") {
		return true
	}
	visible, stripped := agent.PiPublicAnswer(req.Output)
	if !stripped {
		return true
	}
	rt, err := h.Queries.GetAgentRuntime(r.Context(), claimed.RuntimeID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not verify completion runtime")
		return false
	}
	if rt.Provider != "pi" && rt.Provider != "omp" {
		return true
	}
	if strings.TrimSpace(visible) != "" {
		req.Output = visible
		return true
	}
	h.failTask(w, r, taskID, workspaceID, protocol.TaskFailRequest{
		Error: "Pi returned no parseable output", FailureReason: string(taskfailure.ReasonAgentEmptyOrUnparseableOutput),
		SessionID: req.SessionID, WorkDir: req.WorkDir, DurableWorkDir: req.DurableWorkDir,
		BranchName: req.BranchName, SessionRolloutMissing: req.SessionRolloutMissing, RetiredSessionID: req.RetiredSessionID,
	})
	return false
}

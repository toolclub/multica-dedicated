package daemon

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps"
)

// seeyon: use the existing persisted task-message channel, not model output.
func (d *Daemon) reportAgentAppWarnings(ctx context.Context, task Task, seq *atomic.Int32, logger *slog.Logger) {
	if len(task.AgentAppWarnings) == 0 {
		return
	}
	message := TaskMessageData{
		Seq: int(seq.Add(1)), Type: "text", Tool: agentapps.WarningEventTool,
		Content: agentapps.ApplicationWarningSummary(task.AgentAppWarnings),
		Input:   map[string]any{"warnings": task.AgentAppWarnings}, CreatedAt: time.Now(),
	}
	reportCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := d.client.ReportTaskMessages(reportCtx, task.ID, []TaskMessageData{message}, 0); err != nil {
		logger.Warn("could not persist application availability notice", "task_id", task.ID)
	}
}

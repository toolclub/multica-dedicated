package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/seeyon/agents/workspacefiles"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *Daemon) handleSeeyonWorkspaceFile(ctx context.Context, runtimeID, id string) {
	if !workspacefiles.Supported {
		return
	}
	if _, err := uuid.Parse(id); err != nil {
		return
	}
	if _, loaded := d.workspaceFileJobs.LoadOrStore(id, struct{}{}); loaded {
		return
	}
	defer d.workspaceFileJobs.Delete(id)
	if d.findRuntime(runtimeID) == nil {
		return
	}
	// Start the local monotonic bound before requesting a claim, never after a
	// delayed reply. The server independently checks its own deadline on permit.
	started := time.Now()
	operationCtx, cancel := context.WithDeadline(ctx, started.Add(14*time.Second))
	defer cancel()
	var command protocol.WorkspaceFileCommand
	base := "/api/daemon/workspace-files/" + id
	if err := d.client.postJSON(operationCtx, base+"/claim", struct{}{}, &command); err != nil {
		return
	}
	if command.ID != id || command.RuntimeID != runtimeID || command.ClaimToken == "" || command.ExpiresAt <= time.Now().UnixMilli() {
		return
	}
	permit := func(ctx context.Context) error {
		return d.client.postJSON(ctx, base+"/permit", map[string]string{"claim_token": command.ClaimToken}, nil)
	}
	report := protocol.WorkspaceFileReport{ClaimToken: command.ClaimToken}
	var err error
	if command.Action == "memory_sync" {
		report.MemorySync, err = executeSeeyonMemorySync(operationCtx, command, permit)
		if err != nil {
			report.ErrorCode = memorySyncErrorCode(err)
		}
	} else if command.Action == "import_memory" {
		report.Import, err = workspacefiles.ReadMemoryEntries(operationCtx, command, permit)
		if err != nil {
			report.ErrorCode = err.Error()
		}
	} else {
		report.Result, err = workspacefiles.Execute(operationCtx, command, permit)
		if err != nil {
			report.ErrorCode = err.Error()
		}
	}
	// A timeout never re-executes a write. Late reports can resolve the original
	// durable operation after its UI has entered the unconfirmed state.
	reportCtx, reportCancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer reportCancel()
	for attempt := 0; attempt < 10; attempt++ {
		requestCtx, requestCancel := context.WithTimeout(reportCtx, 5*time.Second)
		err = d.client.postJSON(requestCtx, base+"/report", report, nil)
		requestCancel()
		if err == nil {
			return
		}
		if !isTransientError(err) {
			return
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-reportCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	d.logger.Warn("workspace file result unconfirmed", "operation_id", id)
}

func executeSeeyonMemorySync(ctx context.Context, command protocol.WorkspaceFileCommand, permit func(context.Context) error) (*protocol.MemorySyncResult, error) {
	b := command.MemoryBundle
	if b == nil || b.Root != command.Root || !filepath.IsAbs(command.Root) || len(command.MemoryChecksum) != 64 || command.Path != ".agents/multica/memory" {
		return nil, errors.New("memory_sync_invalid")
	}
	if err := agentmemory.ValidateLibrary(*b, command.WorkspaceID, command.AgentID, command.ID); err != nil {
		return nil, err
	}
	if err := validateLocalPath(command.Root); err != nil {
		return nil, err
	}
	if permit == nil {
		return nil, errors.New("memory_sync_authorization_required")
	}
	if err := permit(ctx); err != nil {
		return nil, err
	}
	delivery, err := agentmemory.MaterializeLibrary(ctx, command.Root, *b, permit)
	if err != nil {
		return nil, err
	}
	defer delivery.Release()
	return &protocol.MemorySyncResult{Checksum: command.MemoryChecksum, IndexPath: delivery.IndexPath, ConfirmedAt: time.Now().UTC().Format(time.RFC3339Nano)}, nil
}

func memorySyncErrorCode(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "memory_sync_timeout"
	}
	var request *requestError
	if errors.As(err, &request) && (request.StatusCode == 403 || request.StatusCode == 404) {
		return "memory_sync_authorization_revoked"
	}
	switch err.Error() {
	case "agent_memory_sync_superseded":
		return "memory_sync_superseded"
	case "agent_memory_root_changed":
		return "memory_sync_workspace_changed"
	case "agent_memory_unsafe_path", "agent_memory_local_edit_conflict", "agent_memory_git_tracked":
		return "memory_sync_workspace_conflict"
	}
	return "memory_sync_failed"
}

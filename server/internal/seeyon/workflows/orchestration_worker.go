package workflows

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// WorkflowSignals is a bounded hint channel, not the durable source of truth.
// Missed events and process restarts are repaired by the periodic database sweep.
func WorkflowSignals(bus *events.Bus) <-chan string {
	wake := make(chan string, 128)
	if bus != nil {
		for _, event := range []string{protocol.EventIssueUpdated, protocol.EventTaskCompleted, protocol.EventTaskFailed, protocol.EventTaskCancelled} {
			bus.Subscribe(event, func(event events.Event) {
				select {
				case wake <- event.WorkspaceID:
				default:
				}
			})
		}
	}
	return wake
}

func (o *Orchestrator) Run(ctx context.Context, wake <-chan string) {
	commands := make(chan workflowWake, 128)
	workflowCommandListeners.Lock()
	workflowCommandListeners.channels[commands] = struct{}{}
	workflowCommandListeners.Unlock()
	defer func() {
		workflowCommandListeners.Lock()
		delete(workflowCommandListeners.channels, commands)
		workflowCommandListeners.Unlock()
	}()

	cursor := uid("00000000-0000-0000-0000-000000000000")
	workspaceCursors := newWorkspaceCursorCache()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		var executions []db.SeeyonWorkflowExecution
		var err error
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			workspaceCursors.prune(time.Now())
			compactCtx, cancel := context.WithTimeout(ctx, time.Second)
			compactErr := o.Q.SeeyonCompactOldWorkflowOperationReceipts(compactCtx)
			cancel()
			if compactErr != nil {
				slog.WarnContext(ctx, "workflow receipt compaction deferred", "error", compactErr)
			}
			executions, cursor, err = workflowExecutionPage(ctx, o.Q, pgtype.UUID{}, cursor)
		case command := <-commands:
			executions, err = workflowCommandExecutions(ctx, o.Q, command, workspaceCursors)
		case workspace := <-wake:
			workspaces := map[string]bool{workspace: true}
			// Collapse a burst without delaying the synchronous event publisher.
			timer := time.NewTimer(100 * time.Millisecond)
		collect:
			for {
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case workspace := <-wake:
					workspaces[workspace] = true
				case <-timer.C:
					break collect
				}
			}
			for workspace := range workspaces {
				id := uid(workspace)
				if !id.Valid {
					continue
				}
				rows, next, readErr := workflowExecutionPage(ctx, o.Q, id, workspaceCursors.get(workspace, time.Now()))
				workspaceCursors.advance(workspace, next, time.Now())
				if readErr != nil {
					err = readErr
					break
				}
				executions = append(executions, rows...)
			}
		}
		if err != nil {
			slog.WarnContext(ctx, "workflow coordination scan failed", "error", err)
			continue
		}
		jobs := make(chan db.SeeyonWorkflowExecution)
		var workers sync.WaitGroup
		for i := 0; i < 4; i++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for execution := range jobs {
					if ctx.Err() != nil {
						continue
					}
					attemptCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
					_, err := o.Reconcile(attemptCtx, execution.WorkspaceID, execution.DocumentID)
					cancel()
					if err != nil {
						slog.WarnContext(ctx, "workflow coordination deferred", "document_id", str(execution.DocumentID), "error", err)
					}
				}
			}()
		}
		for _, execution := range executions {
			select {
			case jobs <- execution:
			case <-ctx.Done():
			}
		}
		close(jobs)
		workers.Wait()
	}
}

var workflowCommandListeners = struct {
	sync.RWMutex
	channels map[chan workflowWake]struct{}
}{channels: map[chan workflowWake]struct{}{}}

// WakeWorkflow wakes local workers after a command commits. The database sweep
// remains the recovery path when no worker is listening or its buffer is full.
type workflowWake struct{ Workspace, Document string }

func WakeWorkflow(workspace string) { WakeWorkflowDocument(workspace, "") }

// WakeWorkflowDocument targets a committed command without relying on a page
// that may contain two hundred unrelated executions in the same workspace.
func WakeWorkflowDocument(workspace, document string) {
	workflowCommandListeners.RLock()
	defer workflowCommandListeners.RUnlock()
	for ch := range workflowCommandListeners.channels {
		select {
		case ch <- workflowWake{Workspace: workspace, Document: document}:
		default:
		}
	}
}
func workflowCommandExecutions(ctx context.Context, q *db.Queries, command workflowWake, cursors *workspaceCursorCache) ([]db.SeeyonWorkflowExecution, error) {
	ws := uid(command.Workspace)
	if !ws.Valid {
		return nil, nil
	}
	if command.Document != "" {
		id := uid(command.Document)
		if !id.Valid {
			return nil, nil
		}
		execution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if execution.State == ExecutionCompleted {
			return nil, nil
		}
		return []db.SeeyonWorkflowExecution{execution}, nil
	}
	rows, next, err := workflowExecutionPage(ctx, q, ws, cursors.get(command.Workspace, time.Now()))
	if err == nil {
		cursors.advance(command.Workspace, next, time.Now())
	}
	return rows, err
}

const workspaceCursorTTL = 5 * time.Minute
const maxWorkspaceCursors = 1024

type workspaceCursorEntry struct {
	cursor pgtype.UUID
	used   time.Time
}
type workspaceCursorCache struct {
	entries map[string]workspaceCursorEntry
}

func newWorkspaceCursorCache() *workspaceCursorCache {
	return &workspaceCursorCache{entries: map[string]workspaceCursorEntry{}}
}
func (c *workspaceCursorCache) get(workspace string, now time.Time) pgtype.UUID {
	entry, ok := c.entries[workspace]
	if !ok {
		return pgtype.UUID{}
	}
	if now.Sub(entry.used) >= workspaceCursorTTL {
		delete(c.entries, workspace)
		return pgtype.UUID{}
	}
	return entry.cursor
}
func (c *workspaceCursorCache) advance(workspace string, cursor pgtype.UUID, now time.Time) {
	if !cursor.Valid || cursor.Bytes == [16]byte{} {
		delete(c.entries, workspace)
		return
	}
	c.entries[workspace] = workspaceCursorEntry{cursor: cursor, used: now}
	if len(c.entries) > maxWorkspaceCursors {
		oldest := ""
		var used time.Time
		for key, entry := range c.entries {
			if oldest == "" || entry.used.Before(used) {
				oldest, used = key, entry.used
			}
		}
		delete(c.entries, oldest)
	}
}
func (c *workspaceCursorCache) prune(now time.Time) {
	for workspace, entry := range c.entries {
		if now.Sub(entry.used) >= workspaceCursorTTL {
			delete(c.entries, workspace)
		}
	}
}

// workflowExecutionPage rotates a bounded keyset cursor independently of writes,
// so permanently waiting executions cannot starve later documents.
func workflowExecutionPage(ctx context.Context, q *db.Queries, ws, cursor pgtype.UUID) ([]db.SeeyonWorkflowExecution, pgtype.UUID, error) {
	zero := uid("00000000-0000-0000-0000-000000000000")
	if !cursor.Valid {
		cursor = zero
	}
	read := func(after pgtype.UUID) ([]db.SeeyonWorkflowExecution, error) {
		if ws.Valid {
			return q.SeeyonListActiveWorkflowExecutionsInWorkspacePage(ctx, db.SeeyonListActiveWorkflowExecutionsInWorkspacePageParams{WorkspaceID: ws, AfterDocumentID: after})
		}
		return q.SeeyonListActiveWorkflowExecutionsPage(ctx, after)
	}
	rows, err := read(cursor)
	if err != nil {
		return nil, cursor, err
	}
	if len(rows) == 0 && cursor != zero {
		rows, err = read(zero)
		if err != nil {
			return nil, cursor, err
		}
	}
	next := zero
	if len(rows) == 200 {
		next = rows[len(rows)-1].DocumentID
	}
	return rows, next, nil
}

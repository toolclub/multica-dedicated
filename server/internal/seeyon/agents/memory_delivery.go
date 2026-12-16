package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type memoryDeliveryEntry struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	Scope    string `json:"scope"`
	Selected bool   `json:"selected"`
	Checksum string `json:"checksum"`
}

func (s *Service) memoryRun(w http.ResponseWriter, r *http.Request) {
	store, a, ok := s.memoryStore(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "taskID")
	if !validID(id) {
		failHTTP(w, problem(400, "invalid_id"))
		return
	}
	q := db.New(store.Pool)
	// A former project member can still be the agent owner or run originator.
	// Apply the same visibility boundary to pending and completed receipts.
	workspace := memoryUUID(a.WorkspaceID)
	task, err := q.GetAgentTaskInWorkspace(r.Context(), db.GetAgentTaskInWorkspaceParams{
		ID: memoryUUID(id), WorkspaceID: workspace,
	})
	if err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	hidden, err := projectaccess.ForPrincipals(r.Context(), q, workspace, memoryUUID(a.UserID))
	if err != nil {
		failHTTP(w, err)
		return
	}
	if !hidden.Empty() {
		projects, err := projectaccess.TaskProjects(r.Context(), q, task)
		if err != nil {
			failHTTP(w, err)
			return
		}
		if !hidden.CanSeeProjects(projects) {
			failHTTP(w, problem(http.StatusNotFound, "not_found"))
			return
		}
	}
	row, err := q.SeeyonMemoryDeliveryView(r.Context(), db.SeeyonMemoryDeliveryViewParams{TaskID: id, WorkspaceID: a.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		pending, lookupErr := q.SeeyonMemoryRunPending(r.Context(), db.SeeyonMemoryRunPendingParams{TaskID: id, WorkspaceID: a.WorkspaceID, UserID: a.UserID})
		if lookupErr != nil {
			failHTTP(w, lookupErr)
			return
		}
		if pending {
			respond(w, 200, map[string]any{"status": "pending", "captured_at": "", "delivered_at": "", "checksum": "", "entries": []memoryDeliveryEntry{}, "delivery_location": "unknown"})
			return
		}
	}
	if err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	if row.OwnerID != a.UserID && row.OriginatorID != a.UserID {
		failHTTP(w, problem(404, "not_found"))
		return
	}
	var bundle storedTaskMemory
	if err = json.Unmarshal(row.Data, &bundle); err != nil {
		failHTTP(w, err)
		return
	}
	// An issue can move to another project after the snapshot was captured.
	if bundle.ScopedProjectID != nil && *bundle.ScopedProjectID != "" && !hidden.CanSeeProject(memoryUUID(*bundle.ScopedProjectID)) {
		failHTTP(w, problem(http.StatusNotFound, "not_found"))
		return
	}
	entries := make([]memoryDeliveryEntry, 0, len(bundle.Entries))
	for _, e := range bundle.Entries {
		if e.Scope == "agent" && (row.OwnerID != a.UserID || row.OriginatorID != a.UserID) {
			continue
		}
		entries = append(entries, memoryDeliveryEntry{ID: e.ID, Title: e.Title, Kind: e.Kind, Scope: e.Scope, Selected: e.Selected, Checksum: e.Checksum})
	}
	status, delivered := "prepared", ""
	if row.DeliveredAt.Valid {
		status = "delivered"
		delivered = row.DeliveredAt.Time.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")
	}
	var receipt struct {
		Location string `json:"delivery_location"`
	}
	_ = json.Unmarshal(row.Data, &receipt)
	if receipt.Location != "workspace" && receipt.Location != "execution" {
		receipt.Location = "unknown"
	}
	respond(w, 200, map[string]any{"delivery_location": receipt.Location, "status": status, "captured_at": bundle.CapturedAt, "delivered_at": delivered, "checksum": bundle.Checksum, "entries": entries})
}
func (s *Service) memoryDelivered(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, false)
	if !ok {
		return
	}
	id := chi.URLParam(r, "taskID")
	if a.Human || !validID(id) || a.TaskID != id || !validID(a.AgentID) {
		failHTTP(w, problem(403, "task_identity_required"))
		return
	}
	store, ok := s.Store.(*Store)
	if !ok || store.Pool == nil {
		failHTTP(w, problem(503, "memory_unavailable"))
		return
	}
	var input struct {
		Checksum         string `json:"checksum"`
		DeliveryLocation string `json:"delivery_location"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.DeliveryLocation == "" {
		input.DeliveryLocation = "unknown"
	}
	if input.DeliveryLocation != "unknown" && input.DeliveryLocation != "workspace" && input.DeliveryLocation != "execution" {
		failHTTP(w, problem(400, "invalid_memory_receipt"))
		return
	}
	q := db.New(store.Pool)
	task, err := q.GetAgentTask(r.Context(), memoryUUID(id))
	if err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	if task.AgentID != memoryUUID(a.AgentID) {
		failHTTP(w, problem(403, "task_identity_required"))
		return
	}
	n, err := q.SeeyonMemoryDeliveryAck(r.Context(), db.SeeyonMemoryDeliveryAckParams{TaskID: id, AgentID: a.AgentID, WorkspaceID: a.WorkspaceID, Checksum: input.Checksum, DeliveryLocation: input.DeliveryLocation})
	if err != nil {
		failHTTP(w, err)
		return
	}
	if n != 1 {
		failHTTP(w, problem(409, "memory_conflict"))
		return
	}
	respond(w, 200, map[string]bool{"delivered": true})
}

// The project pin is server-only. Keeping it out of the portable bundle also
// preserves the checksum understood by already-installed daemons.
type storedTaskMemory struct {
	agentmemory.Bundle
	TeamViewer      string  `json:"team_viewer,omitempty"`
	TeamOwner       string  `json:"team_owner,omitempty"`
	ScopedProjectID *string `json:"scoped_project_id,omitempty"`
}

func (s *Store) frozenTaskMemory(ctx context.Context, q *db.Queries, raw []byte, workspace, agent, task, project, root string, includePrivate bool, teamViewer, owner string) (*agentmemory.Bundle, error) {
	var stored storedTaskMemory
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, err
	}
	b := stored.Bundle
	if b.TaskID != task || b.WorkspaceID != workspace || b.AgentID != agent {
		return nil, problem(409, "memory_conflict")
	}
	if includePrivate {
		for _, e := range b.Entries {
			if e.Scope == "agent" && e.Kind == "experience" && e.Summary == agentmemory.OwnerAgentPolicySummary && requiresBoundProject(e.Content) {
				// Earlier projectless captures could label "this campaign" as agent-wide.
				return nil, problem(409, "memory_source_scope_unconfirmed")
			}
		}
	}
	conflict := false
	if stored.ScopedProjectID != nil {
		conflict = *stored.ScopedProjectID != "" && *stored.ScopedProjectID != project
	} else if len(b.Entries) > 0 {
		var err error
		conflict, err = q.SeeyonMemoryProjectConflict(ctx, db.SeeyonMemoryProjectConflictParams{WorkspaceID: workspace, AgentID: agent, TaskID: task, ProjectID: project})
		if err != nil {
			return nil, err
		}
	}
	if conflict {
		return nil, problem(409, "memory_task_project_changed")
	}
	if !includePrivate && (teamViewer == "" || teamViewer != stored.TeamViewer || owner != stored.TeamOwner) {
		return s.publicOnlySnapshot(ctx, q, b, root, project)
	}
	return &b, nil
}

func (s *Store) MemoryContinuationProjectChanged(ctx context.Context, workspace, agent, project, session, dir string) (bool, error) {
	if session == "" && dir == "" {
		return false, nil
	}
	return db.New(s.Pool).SeeyonMemoryProjectConflict(ctx, db.SeeyonMemoryProjectConflictParams{WorkspaceID: workspace, AgentID: agent, ProjectID: project, PriorSession: session, PriorWorkdir: dir})
}

// Old snapshots created before originator scoping must not leak private entries
// when a nonowner resumes an execution after the server has been upgraded.
func (s *Store) publicOnlySnapshot(ctx context.Context, q *db.Queries, b agentmemory.Bundle, root, project string) (*agentmemory.Bundle, error) {
	entries := make([]agentmemory.Entry, 0, len(b.Entries))
	for _, e := range b.Entries {
		if e.Scope != "agent" {
			entries = append(entries, e)
		}
	}
	if len(entries) == len(b.Entries) && b.Root == root {
		return &b, nil
	}
	previous := b.Checksum
	b.Root = root
	b.Entries = entries
	b.Seal()
	// Retain the proven project even if this redaction removes the only scoped
	// entry in a legacy delivery. SQL preserves any existing explicit pin.
	raw, _ := json.Marshal(storedTaskMemory{Bundle: b, ScopedProjectID: &project})
	raw, err := q.SeeyonMemoryRedactPrivateSnapshot(ctx, db.SeeyonMemoryRedactPrivateSnapshotParams{TaskID: b.TaskID, WorkspaceID: b.WorkspaceID, PreviousChecksum: previous, Data: raw})
	if errors.Is(err, pgx.ErrNoRows) {
		raw, err = q.SeeyonMemoryDeliveryGet(ctx, db.SeeyonMemoryDeliveryGetParams{TaskID: b.TaskID, WorkspaceID: b.WorkspaceID, AgentID: b.AgentID})
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(raw, &b)
	if err == nil && b.Root != root {
		return nil, problem(409, "memory_conflict")
	}
	if err == nil {
		for _, entry := range b.Entries {
			if entry.Scope == "agent" {
				return nil, problem(409, "memory_conflict")
			}
		}
	}
	return &b, err
}

// UnsafeMemoryContinuation tests one pointer at a time: a clean session cannot
// vouch for a workdir taken from a different task, or the other way around.
func (s *Store) UnsafeMemoryContinuation(ctx context.Context, workspace, agentWorkspace, agent, owner, sessionID, workDir, teamViewer string, privateRecipient bool) (bool, error) {
	if sessionID == "" && workDir == "" {
		return false, nil
	}
	unsafe, err := db.New(s.Pool).SeeyonMemoryUnsafeContinuation(ctx, db.SeeyonMemoryUnsafeContinuationParams{
		WorkspaceID: workspace, AgentWorkspaceID: agentWorkspace, AgentID: agent, OwnerID: owner, SessionID: sessionID, WorkDir: workDir, TeamViewer: teamViewer, PrivateRecipient: privateRecipient})
	return unsafe.Bool, err
}

// PriorSessionMemoryDelivery resolves compact metadata for the most recent
// completed memory snapshot delivered in the resumed provider session.
func (s *Store) PriorSessionMemoryDelivery(ctx context.Context, workspace, agent, currentTaskID, sessionID string) (*agentmemory.PriorDelivery, error) {
	if sessionID == "" {
		return nil, nil
	}
	q := db.New(s.Pool)
	raw, err := q.SeeyonMemoryLatestSessionDelivery(ctx, db.SeeyonMemoryLatestSessionDeliveryParams{
		WorkspaceID:   workspace,
		AgentID:       agent,
		SessionID:     sessionID,
		CurrentTaskID: currentTaskID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var stored struct {
		agentmemory.Bundle
		SummaryChecksums map[string]string `json:"summary_checksums,omitempty"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, err
	}
	prior := agentmemory.BuildPriorDelivery(stored.Bundle)
	if prior != nil && len(stored.SummaryChecksums) > 0 {
		for i := range prior.Entries {
			if prior.Entries[i].SummaryChecksum == "" {
				prior.Entries[i].SummaryChecksum = stored.SummaryChecksums[prior.Entries[i].ID]
			}
		}
	}
	return prior, nil
}

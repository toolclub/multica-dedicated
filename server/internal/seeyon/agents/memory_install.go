package agents

import (
	"context"
	"encoding/json"
	"path"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func memoryInstallationAgentID(op Operation) string {
	if op.Selection.TargetAgentID != "" {
		return op.Selection.TargetAgentID
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("multica-installation-agent:"+op.ID)).String()
}

func (s *Store) installationMemory(ctx context.Context, op Operation) (*agentmemory.Bundle, error) {
	q := db.New(s.Pool)
	actor := Actor{UserID: op.OwnerID, WorkspaceID: op.WorkspaceID}
	scope, err := resolveMemoryScope(ctx, q, actor, op.Selection.ListingID, "")
	if err != nil {
		return nil, err
	}
	entries, err := listMemoryScope(ctx, q, actor, scope)
	if err != nil {
		return nil, err
	}
	if op.Selection.TargetAgentID != "" {
		own, e := resolveMemoryScope(ctx, q, actor, "", op.Selection.TargetAgentID)
		if e != nil {
			return nil, e
		}
		private, e := listMemoryScope(ctx, q, actor, own)
		if e != nil {
			return nil, e
		}
		entries = append(entries, private...)
	}
	b := &agentmemory.Bundle{Format: agentmemory.Format, AgentID: memoryInstallationAgentID(op), TaskID: op.TaskID, WorkspaceID: op.WorkspaceID, Root: op.Selection.Root, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano), Entries: []agentmemory.Entry{}, Installation: true}
	for _, m := range entries {
		if !portableMemoryEnabled(m) || unlocatedAutoExperience(m) {
			continue
		}
		b.Entries = append(b.Entries, portableMemoryEntry(m))
	}
	if len(b.Entries) > agentmemory.MaxPortableEntries {
		return nil, problem(409, "memory_limit_exceeded")
	}
	if len(b.Entries) > agentmemory.MaxEntries {
		rt, e := q.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{ID: memoryUUID(op.Selection.RuntimeID), WorkspaceID: memoryUUID(op.WorkspaceID)})
		if e != nil {
			return nil, translateStoreError(e)
		}
		if !workspaceRuntimeCapability(rt, agentmemory.IndexedExperiencesCapability) ||
			(len(b.Entries) > agentmemory.PreviousPortableEntries && !workspaceRuntimeCapability(rt, agentmemory.ExpandedPortableLibraryCapability)) {
			return nil, problem(409, "memory_runtime_upgrade_required")
		}
		if !agentmemory.IndexFitsWorkspaceReader(*b) {
			return nil, problem(409, "memory_storage_budget_exceeded")
		}
	}
	b.Seal()
	if err = agentmemory.Validate(*b, b.WorkspaceID, b.AgentID, b.TaskID); err != nil {
		return nil, problem(409, "invalid_memory")
	}
	return b, nil
}

// Standalone projections carry applicability in the verified index. The source
// bodies and version 1 entry contract are shared with task snapshots.
func portableMemoryEntry(m Memory) agentmemory.Entry {
	entry := memoryWireEntry(m)
	constraints := ""
	if m.ProjectID != "" {
		constraints += "Only for project " + m.ProjectID + ". "
	}
	if m.TaskType != "" {
		constraints += "Only for task type " + m.TaskType + ". "
	}
	if constraints == "" {
		return entry
	}
	entry.Summary = constraints + entry.Summary
	if len(entry.Summary) > 2400 {
		entry.Summary = entry.Summary[:2400]
		for !utf8.ValidString(entry.Summary) {
			entry.Summary = entry.Summary[:len(entry.Summary)-1]
		}
	}
	return entry
}

// InstallationMemoryFiles uses the same immutable snapshot representation as
// daemon delivery. The worker initializes missing current pointers while
// preserving existing ones; the next task advances them through the daemon lock.
func InstallationMemoryFiles(op Operation) []File {
	if op.Context.MemoryBundle == nil {
		return nil
	}
	b := *op.Context.MemoryBundle
	contents, manifest := agentmemory.SnapshotFiles(b)
	base := path.Join(".agents/multica/memory", b.AgentID)
	prefix := path.Join("runs", b.TaskID)
	result := make([]File, 0, len(contents)+2)
	for name, body := range contents {
		result = append(result, File{Path: path.Join(base, prefix, name), Content: body, SHA256: Digest([]byte(body))})
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	result = append(result, File{Path: path.Join(base, prefix, "manifest.json"), Content: string(raw), SHA256: Digest(raw)})
	{
		current := manifest
		current.IndexPath = path.Join(prefix, manifest.IndexPath)
		current.Files = map[string]string{}
		for name, sha := range manifest.Files {
			current.Files[path.Join(prefix, name)] = sha
		}
		raw, _ = json.MarshalIndent(current, "", "  ")
		result = append(result, File{Path: path.Join(base, "manifest.json"), Content: string(raw), SHA256: Digest(raw)})
	}
	return result
}
func validateMemoryReceipt(op Operation, receipt Receipt) error {
	expected := InstallationMemoryFiles(op)
	if op.Context.MemoryBundle == nil {
		return nil
	}
	if len(receipt.MemoryFiles) > len(expected) || len(receipt.MemoryFiles) < len(expected)-1 {
		return problem(400, "memory_receipt_required")
	}
	allowed := map[string]bool{}
	for _, f := range expected {
		allowed[f.Path] = true
	}
	for name := range receipt.MemoryFiles {
		if !allowed[name] {
			return problem(400, "memory_receipt_required")
		}
	}
	for _, f := range expected {
		if op.Selection.TargetAgentID != "" && f.Path == path.Join(".agents/multica/memory", op.Context.MemoryBundle.AgentID, "manifest.json") && receipt.MemoryFiles[f.Path] == "" {
			continue
		}
		if receipt.MemoryFiles[f.Path] != f.SHA256 {
			return problem(400, "memory_receipt_required")
		}
	}
	return nil
}

func (s *Store) freezeInstallationMemory(ctx context.Context, op Operation, bundle *agentmemory.Bundle) (*agentmemory.Bundle, error) {
	raw, err := json.Marshal(bundle)
	if err != nil {
		return nil, err
	}
	saved, err := db.New(s.Pool).SeeyonMemoryFreezeInstallation(ctx, db.SeeyonMemoryFreezeInstallationParams{OperationID: op.ID, OwnerID: op.OwnerID, TaskID: op.TaskID, Attempt: int32(op.Attempt), Bundle: raw})
	if err != nil {
		return nil, translateStoreError(err)
	}
	var current Operation
	if err = json.Unmarshal(saved, &current); err != nil {
		return nil, err
	}
	return current.Context.MemoryBundle, nil
}

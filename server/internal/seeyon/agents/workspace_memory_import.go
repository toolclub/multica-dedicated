package agents

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type memoryImportSummary struct {
	Added     int `json:"added"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	Preserved int `json:"preserved"`
	Skipped   int `json:"skipped"`
}

func workspaceMemoryImportSupported(rt db.AgentRuntime) bool {
	return workspaceRuntimeCapability(rt, protocol.SeeyonWorkspaceMemoryImportCapability)
}

func validImportReport(report protocol.WorkspaceFileReport) bool {
	if report.Result != nil || report.MemorySync != nil {
		return false
	}
	if report.ErrorCode != "" {
		return report.Import == nil && len(report.ErrorCode) <= 100 && !strings.ContainsAny(report.ErrorCode, " /\\\r\n")
	}
	i := report.Import
	if i == nil || i.Skipped < 0 || i.Skipped > 4096 || len(i.Documents) > protocol.MaxWorkspaceMemoryFiles {
		return false
	}
	total := 0
	seen := map[string]bool{}
	for _, doc := range i.Documents {
		if !protocol.ValidWorkspaceMemoryName(doc.Name) || seen[doc.Name] || len(doc.Content) > agentmemory.MaxContentBytes {
			return false
		}
		seen[doc.Name] = true
		total += len(doc.Content)
	}
	return total <= protocol.MaxWorkspaceMemoryBytes
}

func (s *Service) reportWorkspaceImport(ctx context.Context, p *PlatformHost, row db.SeeyonWorkspaceFileOperation, data workspaceFileData, report protocol.WorkspaceFileReport) error {
	if !validImportReport(report) {
		return problem(400, "workspace_file_result_invalid")
	}
	raw, _ := json.Marshal(report)
	digest := agentmemory.Digest(string(raw))
	tx, err := p.Store.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if _, err = q.SeeyonPlazaStoreLockWorkspaceForPublish(ctx, row.WorkspaceID); err != nil {
		return translateStoreError(err)
	}
	if _, err = q.SeeyonLockAgentForWorkspaceLink(ctx, db.SeeyonLockAgentForWorkspaceLinkParams{AgentID: row.AgentID, OwnerID: row.OwnerID, WorkspaceID: row.WorkspaceID}); err != nil {
		return translateStoreError(err)
	}
	if err = validateLockedWorkspaceTarget(ctx, q, row, data); err != nil {
		return err
	}
	row, err = q.SeeyonWorkspaceFileGet(ctx, row.ID)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(row.Data, &data); err != nil {
		return err
	}
	if row.Status != "running" {
		if data.ImportDigest == digest {
			return nil
		}
		return problem(409, "workspace_file_result_changed")
	}
	data.ImportDigest = digest
	data.ErrorCode = report.ErrorCode
	if time.Now().After(row.ExpiresAt.Time) {
		data.ErrorCode = "workspace_file_lease_expired"
	}
	if data.ErrorCode == "" {
		newer, e := q.SeeyonWorkspaceMemoryImportSuperseded(ctx, db.SeeyonWorkspaceMemoryImportSupersededParams{WorkspaceID: row.WorkspaceID, AgentID: row.AgentID, OwnerID: row.OwnerID, ID: row.ID, CreatedAt: row.CreatedAt})
		if e != nil {
			return e
		}
		if newer {
			data.ErrorCode = "workspace_memory_refresh_superseded"
		}
	}
	status := "failed"
	if data.ErrorCode == "" {
		summary, e := applyWorkspaceImport(ctx, q, row, data.Root, *report.Import)
		if e != nil {
			return e
		}
		data.ImportSummary = &summary
		status = "completed"
	}
	raw, _ = json.Marshal(data)
	n, err := q.SeeyonWorkspaceFileComplete(ctx, db.SeeyonWorkspaceFileCompleteParams{ID: row.ID, ClaimToken: report.ClaimToken, Status: status, Data: raw})
	if err != nil {
		return err
	}
	if n != 1 {
		return problem(409, "workspace_file_result_changed")
	}
	return tx.Commit(ctx)
}

func workspaceDocumentMemory(doc protocol.WorkspaceMemoryDocument, scope memoryScope) (Memory, error) {
	title := strings.TrimSuffix(doc.Name, ".md")
	// Workspace-compose task summaries use several top-level section headings.
	// Only a single top-level heading can be the document title.
	var heading, summary string
	count := 0
	for _, line := range strings.Split(doc.Content, "\n") {
		line = strings.TrimSpace(line)
		if h, ok := strings.CutPrefix(line, "# "); ok {
			count++
			heading = strings.TrimSpace(h)
		} else if summary == "" && line != "" && !strings.HasPrefix(line, "#") {
			summary = strings.TrimPrefix(line, "- ")
		}
	}
	if count == 1 && heading != "" {
		title = heading
	}
	if utf8.RuneCountInString(summary) > 180 {
		summary = string([]rune(summary)[:180])
	}
	if utf8.RuneCountInString(title) > 160 {
		title = string([]rune(title)[:160])
	}
	return validateMemory(memoryInput{Kind: "experience", Title: title, Content: doc.Content, Summary: summary, LoadMode: "on_demand"}, scope)
}

func applyWorkspaceImport(ctx context.Context, q *db.Queries, row db.SeeyonWorkspaceFileOperation, root string, batch protocol.WorkspaceMemoryImport) (memoryImportSummary, error) {
	summary := memoryImportSummary{Skipped: batch.Skipped}
	a := Actor{UserID: row.OwnerID, WorkspaceID: row.WorkspaceID, Human: true}
	scope, err := resolveMemoryScope(ctx, q, a, "", row.AgentID)
	if err != nil {
		return summary, err
	}
	if err = q.SeeyonMemoryScopeLock(ctx, row.WorkspaceID+":agent:"+row.AgentID); err != nil {
		return summary, err
	}
	entries, err := listMemoryScope(ctx, q, a, scope)
	if err != nil {
		return summary, err
	}
	for _, doc := range batch.Documents {
		m, e := workspaceDocumentMemory(doc, scope)
		if e != nil {
			summary.Skipped++
			continue
		}
		// Imported IDs describe the owner, agent, machine, directory and source filename.
		key, _ := json.Marshal([]string{"workspace-memory", row.WorkspaceID, row.OwnerID, row.AgentID, row.RuntimeID, row.DaemonID, root, doc.Name})
		m.ID = uuid.NewSHA1(uuid.NameSpaceOID, key).String()
		m.SourceType = "workspace"
		m.UpdatedBy = row.OwnerID
		m.Checksum = memoryChecksum(m)
		old, e := q.SeeyonMemoryGetCreateResult(ctx, db.SeeyonMemoryGetCreateResultParams{ID: m.ID, WorkspaceID: row.WorkspaceID, Scope: "agent", ScopeID: row.AgentID})
		exists := e == nil
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return summary, e
		}
		if exists {
			if old.Deleted {
				summary.Preserved++
				continue
			}
			var prior Memory
			if err = json.Unmarshal(old.Data, &prior); err != nil {
				return summary, err
			}
			if prior.ManuallyEdited || prior.SourceType != "workspace" {
				summary.Preserved++
				continue
			}
			if old.Checksum == m.Checksum {
				summary.Unchanged++
				continue
			}
		}
		if checkMemorySaveBudget(entries, m) != nil {
			summary.Skipped++
			continue
		}
		body, _ := json.Marshal(m)
		var n int64
		action := "created"
		if exists {
			n, err = q.SeeyonMemoryUpdate(ctx, db.SeeyonMemoryUpdateParams{ID: m.ID, WorkspaceID: row.WorkspaceID, PreviousChecksum: old.Checksum, Checksum: m.Checksum, Data: body})
			action = "updated"
		} else {
			n, err = q.SeeyonMemoryInsert(ctx, db.SeeyonMemoryInsertParams{ID: m.ID, WorkspaceID: row.WorkspaceID, Scope: "agent", ScopeID: row.AgentID, Checksum: m.Checksum, Data: body})
		}
		if err != nil {
			return summary, err
		}
		if n != 1 {
			return summary, problem(409, "memory_conflict")
		}
		if err = recordMemoryEvent(ctx, q, a, scope, m, old.Checksum, action); err != nil {
			return summary, err
		}
		if exists {
			for idx := range entries {
				if entries[idx].ID == m.ID {
					entries[idx] = m
					break
				}
			}
			summary.Updated++
		} else {
			entries = append(entries, m)
			summary.Added++
		}
	}
	return summary, nil
}

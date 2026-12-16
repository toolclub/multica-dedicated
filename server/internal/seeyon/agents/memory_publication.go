package agents

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A reference pins the private source revision the human selected, without
// copying private notebook contents into a helper runtime or its transcript.
type PublicationMemoryRef struct {
	ID       string `json:"id"`
	Checksum string `json:"checksum"`
}

// Only the owner reads this export picker. Return titles and revision pins
// for review; candidate bodies and private evidence stay on the server.
type publicationOption struct {
	ID          string `json:"id"`
	AgentID     string `json:"agent_id"`
	Title       string `json:"title"`
	Category    string `json:"category"`
	Scope       string `json:"scope"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	Checksum    string `json:"checksum"`
	Publishable bool   `json:"publishable"`
}

func publicExperience(src Memory, listing string) (Memory, error) {
	return validateMemory(memoryInput{Kind: "experience", Title: src.Title, Summary: src.Summary, Content: src.Content, Category: src.Category, Tags: src.Tags, ProjectID: src.ProjectID, TaskType: src.TaskType, LoadMode: "on_demand"}, memoryScope{Kind: "listing", ID: listing})
}

func publicationOptions(rows []Memory) []publicationOption {
	result := make([]publicationOption, 0, len(rows))
	for _, m := range rows {
		if m.Scope != "agent" || m.Kind != "experience" || (m.Status != "active" && m.Status != "searchable") {
			continue
		}
		_, err := publicExperience(m, "")
		result = append(result, publicationOption{ID: m.ID, AgentID: m.AgentID, Title: m.Title, Category: m.Category, Scope: m.Scope, Kind: m.Kind, Status: m.Status, Checksum: m.Checksum, Publishable: err == nil})
	}
	return result
}
func validatePublicationRefs(refs []PublicationMemoryRef) error {
	if len(refs) > agentmemory.MaxPrivateLibraryEntries {
		return problem(400, "memory_library_limit_exceeded")
	}
	seen := make(map[string]bool, len(refs))
	for i, r := range refs {
		id := canonicalMemoryID(r.ID)
		if !validID(r.ID) || seen[id] || len(r.Checksum) != 64 {
			return problem(400, "invalid_memory_selection")
		}
		if _, err := hex.DecodeString(r.Checksum); err != nil {
			return problem(400, "invalid_memory_selection")
		}
		seen[id] = true
		refs[i].ID = id
	}
	slices.SortFunc(refs, func(a, b PublicationMemoryRef) int { return strings.Compare(a.ID, b.ID) })
	return nil
}

func publishSelectedMemories(ctx context.Context, q *db.Queries, actor Actor, listing, source string, refs []PublicationMemoryRef, files []File) error {
	if err := validatePublicationRefs(refs); err != nil {
		return err
	}
	// Pin current source ownership and workspace membership for the transaction.
	if err := uploadGuard(ctx, q, actor, source); err != nil {
		return err
	}
	if err := q.SeeyonMemoryScopeLock(ctx, actor.WorkspaceID+":agent:"+source); err != nil {
		return err
	}
	if err := q.SeeyonMemoryScopeLock(ctx, actor.WorkspaceID+":listing:"+listing); err != nil {
		return err
	}
	rows, err := listMemoryScope(ctx, q, actor, memoryScope{Kind: "agent", ID: source, Owner: actor.UserID})
	if err != nil {
		return err
	}
	available := make(map[string]*Memory, len(rows))
	for i := range rows {
		m := &rows[i]
		if m.Kind == "experience" && (m.Status == "active" || m.Status == "searchable") {
			available[m.ID] = m
		}
	}
	// An entry previously imported from this directory can be selected twice.
	// Let the exported local entry supply its own public seed. Keep user edits
	// and project/task-specific knowledge independent.
	localBodies := make(map[string]bool)
	for _, f := range files {
		if strings.HasPrefix(f.Path, "knowledge/entries/") && strings.HasSuffix(f.Path, ".md") {
			localBodies[f.Content] = true
		}
	}
	entries := make([]Memory, 0, len(refs))
	for _, r := range refs {
		src := available[r.ID]
		if src == nil || src.Checksum != r.Checksum {
			return problem(409, "memory_selection_changed")
		}
		// Carry only publishable knowledge and its applicability. Provenance,
		// quotations, account IDs, uploads and task links stay in the notebook.
		m, err := publicExperience(*src, listing)
		if err != nil {
			return err
		}
		if src.SourceType == "workspace" && !src.ManuallyEdited && src.ProjectID == "" && src.TaskType == "" && localBodies[src.Content] {
			continue
		}
		m.ID = uuid.NewSHA1(uuid.NameSpaceOID, []byte("multica-public-experience:"+listing+":"+source+":"+r.ID)).String()
		m.SourceType = "published_experience"
		m.UpdatedBy = actor.UserID
		m.Checksum = memoryChecksum(m)
		entries = append(entries, m)
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	return q.SeeyonPublishSelectedMemories(ctx, db.SeeyonPublishSelectedMemoriesParams{WorkspaceID: actor.WorkspaceID, ListingID: listing, SourceType: "published_experience", Entries: raw})
}

// Workspace files travel in the review draft only. Publish their bytes through
// the live listing notebook so installed tasks honor later edits and deletions.
func publishWorkspaceMemories(ctx context.Context, q *db.Queries, actor Actor, listing string, files []File) error {
	if err := q.SeeyonMemoryScopeLock(ctx, actor.WorkspaceID+":listing:"+listing); err != nil {
		return err
	}
	entries := make([]Memory, 0, len(files))
	for _, file := range files {
		title := ""
		for _, line := range strings.Split(file.Content, "\n") {
			if plain := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#-* ")); plain != "" {
				title = plain
				break
			}
		}
		if utf8.RuneCountInString(title) > 160 {
			title = string([]rune(title)[:160])
		}
		m, err := workspaceDocumentMemory(protocol.WorkspaceMemoryDocument{Name: title + ".md", Content: file.Content}, memoryScope{Kind: "listing", ID: listing})
		if err != nil {
			return err
		}
		m.ID = uuid.NewSHA1(uuid.NameSpaceOID, []byte("multica-public-workspace-entry:"+listing+":"+file.Path)).String()
		m.Category = extractedCategory(m.Title)
		m.SourceType = "published_workspace"
		m.UpdatedBy = actor.UserID
		m.Checksum = memoryChecksum(m)
		entries = append(entries, m)
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	return q.SeeyonPublishSelectedMemories(ctx, db.SeeyonPublishSelectedMemoriesParams{WorkspaceID: actor.WorkspaceID, ListingID: listing, SourceType: "published_workspace", Entries: raw})
}

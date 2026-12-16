package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type Memory struct {
	lastConfirmed  int64
	sourceAnchor   recallAnchor
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	Title          string    `json:"title"`
	Summary        string    `json:"summary"`
	Content        string    `json:"content"`
	Category       string    `json:"category"`
	Tags           []string  `json:"tags"`
	ProjectID      string    `json:"project_id"`
	TaskType       string    `json:"task_type"`
	LoadMode       string    `json:"load_mode"`
	Status         string    `json:"status"`
	RestoreStatus  string    `json:"restore_status,omitempty"`
	Scope          string    `json:"scope"`
	ListingID      string    `json:"listing_id"`
	AgentID        string    `json:"agent_id"`
	SourceType     string    `json:"source_type"`
	SourceBasis    string    `json:"source_basis,omitempty"`
	SourceLineage  string    `json:"source_lineage,omitempty"`
	SourceObserved int64     `json:"source_observed,omitempty"`
	SourceTopic    string    `json:"source_topic,omitempty"`
	SourceFile     string    `json:"source_file,omitempty"`
	SourcePath     string    `json:"source_path,omitempty"`
	SourceEvidence string    `json:"source_evidence,omitempty"`
	SourceTaskID   string    `json:"source_task_id"`
	UpdatedAt      time.Time `json:"updated_at"`
	EditedBy       string    `json:"edited_by,omitempty"`
	UpdatedBy      string    `json:"updated_by"`
	Checksum       string    `json:"checksum"`
	CanEdit        bool      `json:"can_edit"`
	ManuallyEdited bool      `json:"manually_edited,omitempty"`
}

type memoryInput struct {
	uploaded  bool     // Set from the stored row only.
	RequestID string   `json:"request_id,omitempty"`
	ListingID string   `json:"listing_id"`
	AgentID   string   `json:"agent_id"`
	Kind      string   `json:"kind"`
	Title     string   `json:"title"`
	Summary   string   `json:"summary"`
	Content   string   `json:"content"`
	Category  string   `json:"category"`
	Tags      []string `json:"tags"`
	ProjectID string   `json:"project_id"`
	TaskType  string   `json:"task_type"`
	LoadMode  string   `json:"load_mode"`
	Status    string   `json:"status"`
	Checksum  string   `json:"checksum"`
}

type memoryScope struct {
	Kind, ID, Owner, ListingID string
	CollaborativeEdit          bool
	RuntimeSupported           bool
}
type memoryList struct {
	Items            []Memory `json:"items"`
	CanManage        bool     `json:"can_manage"`
	RuntimeSupported *bool    `json:"runtime_supported,omitempty"`
}

func (s *Service) registerMemoryRoutes(r chi.Router) {
	s.registerMemoryUploadRoutes(r)
	r.Get("/memory", s.memoryList)
	r.Get("/memory/sync", s.memorySyncState)
	r.Post("/memory/sync", s.createMemorySync)
	r.Get("/memory/events", s.memoryEvents)
	r.Get("/memory/runs/{taskID}", s.memoryRun)
	r.Post("/memory/runs/{taskID}/delivered", s.memoryDelivered)
	r.Post("/memory", s.memoryCreate)
	r.Patch("/memory/{memoryID}", s.memoryUpdate)
	r.Delete("/memory/{memoryID}", s.memoryDelete)
}
func (s *Service) memoryStore(w http.ResponseWriter, r *http.Request) (*Store, Actor, bool) {
	actor, ok := s.actor(w, r, true)
	return s.storeForActor(w, actor, ok)
}
func (s *Service) maintenanceStore(w http.ResponseWriter, r *http.Request) (*Store, Actor, bool) {
	actor, ok := s.maintenanceActor(w, r)
	return s.storeForActor(w, actor, ok)
}
func (s *Service) storeForActor(w http.ResponseWriter, actor Actor, ok bool) (*Store, Actor, bool) {
	if !ok {
		return nil, actor, false
	}
	store, ok := s.Store.(*Store)
	if !ok || store.Pool == nil {
		failHTTP(w, problem(503, "memory_unavailable"))
		return nil, actor, false
	}
	actor.WorkspaceID = canonicalMemoryID(actor.WorkspaceID)
	actor.UserID = canonicalMemoryID(actor.UserID)
	return store, actor, true
}
func resolveMemoryScope(ctx context.Context, q *db.Queries, a Actor, listingID, agentID string) (memoryScope, error) {
	if (listingID == "") == (agentID == "") {
		return memoryScope{}, problem(400, "memory_scope_required")
	}
	if listingID != "" {
		if !validID(listingID) {
			return memoryScope{}, problem(400, "invalid_id")
		}
		listingID = canonicalMemoryID(listingID)
		row, err := q.SeeyonMemoryListingScope(ctx, db.SeeyonMemoryListingScopeParams{ScopeID: listingID, WorkspaceID: a.WorkspaceID})
		if err != nil {
			return memoryScope{}, translateStoreError(err)
		}
		return memoryScope{Kind: "listing", ID: listingID, Owner: row.OwnerID, ListingID: listingID}, nil
	}
	scope, err := agentMemoryScope(ctx, q, a.WorkspaceID, agentID)
	if err == nil && scope.Owner != a.UserID {
		return memoryScope{}, problem(404, "not_found")
	}
	return scope, err
}

func agentMemoryScope(ctx context.Context, q *db.Queries, workspaceID, agentID string) (memoryScope, error) {
	if !validID(agentID) {
		return memoryScope{}, problem(400, "invalid_id")
	}
	agentID = canonicalMemoryID(agentID)
	row, err := q.SeeyonMemoryAgentScope(ctx, db.SeeyonMemoryAgentScopeParams{ScopeID: agentID, WorkspaceID: workspaceID})
	if err != nil {
		return memoryScope{}, translateStoreError(err)
	}
	return memoryScope{Kind: "agent", ID: agentID, Owner: row.OwnerID, ListingID: row.ListingID, RuntimeSupported: memoryRuntimeSupported(row.RuntimeMetadata)}, nil
}

// Keep management rights separate from the owner's task and machine credentials.
func managedMemoryScope(ctx context.Context, q *db.Queries, a Actor, listingID, agentID string, write bool) (memoryScope, error) {
	if agentID == "" || listingID != "" {
		return resolveMemoryScope(ctx, q, a, listingID, agentID)
	}
	access, err := maintenanceAccess(ctx, q, a, agentID, write)
	if err != nil {
		return memoryScope{}, err
	}
	scope, err := agentMemoryScope(ctx, q, a.WorkspaceID, agentID)
	if err == nil && scope.Owner != access.OwnerID {
		return memoryScope{}, problem(409, "agent_owner_changed")
	}
	scope.CollaborativeEdit = access.CanManage.Bool
	return scope, err
}
func (scope memoryScope) editableBy(a Actor) bool {
	return scope.CollaborativeEdit || scope.Owner == a.UserID
}

// Task source pointers are separate from the shared experience text.
func visibleMemory(m Memory, scope memoryScope, caller Actor) Memory {
	if scope.Kind == "agent" && scope.Owner != caller.UserID && m.SourceTaskID != "" {
		m.SourceEvidence = ""
		m.SourceTaskID = ""
	}
	return m
}

func memoryChecksum(m Memory) string {
	m.Checksum = ""
	m.CanEdit = false
	m.UpdatedAt = time.Time{}
	raw, _ := json.Marshal(m)
	return agentmemory.Digest(string(raw))
}
func validateMemory(input memoryInput, scope memoryScope) (Memory, error) {
	m := Memory{Kind: input.Kind, Title: strings.TrimSpace(input.Title), Summary: strings.TrimSpace(input.Summary), Content: input.Content, Category: strings.TrimSpace(input.Category), Tags: input.Tags, ProjectID: input.ProjectID, TaskType: strings.TrimSpace(input.TaskType), LoadMode: input.LoadMode, Status: input.Status, Scope: scope.Kind, SourceType: "manual"}
	if scope.Kind == "listing" {
		m.ListingID = scope.ID
	} else {
		m.AgentID = scope.ID
	}
	if m.Tags == nil {
		m.Tags = []string{}
	}
	if m.LoadMode == "" {
		m.LoadMode = "on_demand"
	}
	if m.Status == "" {
		m.Status = "active"
	}
	if (m.Kind != "rule" && m.Kind != "experience") || m.Title == "" || utf8.RuneCountInString(m.Title) > 160 || len(m.Title) > 640 || utf8.RuneCountInString(m.Summary) > 600 || len(m.Summary) > 2400 || strings.TrimSpace(m.Content) == "" || len(m.Content) > agentmemory.MaxContentBytes || len(m.Category) > 120 || (m.TaskType != "" && m.TaskType != "issue" && m.TaskType != "chat") || len(m.Tags) > 12 || (m.ProjectID != "" && !validID(m.ProjectID)) {
		return m, problem(400, "invalid_memory")
	}
	if m.ProjectID != "" {
		m.ProjectID = canonicalMemoryID(m.ProjectID)
	}
	if m.LoadMode != "always" && m.LoadMode != "matched" && m.LoadMode != "on_demand" {
		return m, problem(400, "invalid_memory")
	}
	searchable := input.uploaded && m.Status == "searchable" && scope.Kind == "agent" && m.Kind == "experience" && m.LoadMode == "on_demand"
	if m.Status != "active" && m.Status != "disabled" && m.Status != "pending" && !searchable {
		return m, problem(400, "invalid_memory")
	}
	for _, tag := range m.Tags {
		if len(tag) > 80 || strings.TrimSpace(tag) == "" {
			return m, problem(400, "invalid_memory")
		}
	}
	if !utf8.ValidString(m.Content) || strings.ContainsRune(m.Content+m.Title+m.Summary+m.Category+strings.Join(m.Tags, ""), 0) {
		return m, problem(400, "invalid_memory")
	}
	if finding := ScanText(m.Content + "\n" + m.Title + "\n" + m.Summary + "\n" + m.Category + "\n" + strings.Join(m.Tags, "\n")); finding != "" && !(scope.Kind == "agent" && finding == "personal_absolute_path") {
		return m, problem(400, "private_content_detected")
	}
	return m, nil
}

// Bump this when existing releases need a new import or seed repair pass.
const memorySeedRevision = 1

// importMemory creates stable seed entries once; tombstones prevent deleted
// entries from returning and edited entries are never overwritten by a release.
func importMemory(ctx context.Context, q *db.Queries, a Actor, scope memoryScope) error {
	if scope.Kind != "listing" {
		return nil
	}
	meta, err := q.SeeyonMemoryListingScope(ctx, db.SeeyonMemoryListingScopeParams{ScopeID: scope.ID, WorkspaceID: a.WorkspaceID})
	if err != nil {
		return err
	}
	if meta.ReleaseID == "" || meta.SeedRevision >= memorySeedRevision {
		return nil
	}
	release, err := q.SeeyonPlazaStoreGetRelease(ctx, db.SeeyonPlazaStoreGetReleaseParams{ListingID: scope.ID, WorkspaceID: a.WorkspaceID, ReleaseID: meta.ReleaseID})
	if err != nil {
		return err
	}
	var p Package
	if err = json.Unmarshal(release.PackageContent, &p); err != nil {
		return err
	}
	for _, seeds := range legacyMemorySeeds(scope, p) {
		// Only repair byte-identical seeds generated by the previous long-rule
		// importer. A manually changed or disabled entry is never rewritten.
		if len(seeds) > 1 && seeds[0].Kind == "rule" {
			for _, m := range seeds {
				old := m
				old.LoadMode = "on_demand"
				old.Checksum = memoryChecksum(old)
				raw, _ := json.Marshal(m)
				if _, err = q.SeeyonMemoryUpdate(ctx, db.SeeyonMemoryUpdateParams{ID: m.ID, WorkspaceID: a.WorkspaceID, PreviousChecksum: old.Checksum, Checksum: m.Checksum, Data: raw}); err != nil {
					return err
				}
			}
		}
		raw, _ := json.Marshal(seeds)
		if err = q.SeeyonMemoryImportEntries(ctx, db.SeeyonMemoryImportEntriesParams{WorkspaceID: a.WorkspaceID, ScopeID: scope.ID, Entries: raw}); err != nil {
			return err
		}
	}
	// Record completion only after every seed and repair succeeded. When the
	// caller has a transaction this marker commits with the seed rows.
	return q.SeeyonMemoryMarkSeeded(ctx, db.SeeyonMemoryMarkSeededParams{
		ReleaseID: meta.ReleaseID, ListingID: scope.ID, Revision: memorySeedRevision,
	})
}
func hiddenActorProjects(ctx context.Context, q *db.Queries, a Actor) (projectaccess.Hidden, error) {
	return projectaccess.ForPrincipals(ctx, q, memoryUUID(a.WorkspaceID), memoryUUID(a.UserID))
}

func checkMemoryProject(ctx context.Context, q *db.Queries, a Actor, project string, existing bool) error {
	hidden, err := hiddenActorProjects(ctx, q, a)
	if err != nil {
		return err
	}
	id := memoryUUID(project)
	if !hidden.CanSeeProject(id) {
		if existing {
			return problem(404, "not_found")
		}
		return problem(400, "invalid_memory")
	}
	if project != "" && !existing {
		_, err = q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: id, WorkspaceID: memoryUUID(a.WorkspaceID)})
		if errors.Is(err, pgx.ErrNoRows) {
			return problem(400, "invalid_memory")
		}
	}
	return err
}

func listMemoryScope(ctx context.Context, q *db.Queries, a Actor, scope memoryScope) ([]Memory, error) {
	hidden, err := hiddenActorProjects(ctx, q, a)
	if err != nil {
		return nil, err
	}
	return readMemoryScope(ctx, q, a, scope, hidden)
}

// Storage limits count all entries even when a manager can only see part of the library.
func readMemoryScope(ctx context.Context, q *db.Queries, a Actor, scope memoryScope, hidden projectaccess.Hidden) ([]Memory, error) {
	if err := importMemory(ctx, q, a, scope); err != nil {
		return nil, err
	}
	rows, err := q.SeeyonMemoryList(ctx, db.SeeyonMemoryListParams{WorkspaceID: a.WorkspaceID, Scope: scope.Kind, ScopeID: scope.ID, HiddenProjectIds: hidden.Param()})
	if err != nil {
		return nil, err
	}
	result := make([]Memory, 0, len(rows))
	for _, row := range rows {
		var stored struct {
			Memory
			Anchor recallAnchor `json:"upload_anchor"`
		}
		if err = json.Unmarshal(row.Data, &stored); err != nil {
			return nil, err
		}
		m := stored.Memory
		if row.LastConfirmedAt.Valid {
			m.lastConfirmed = row.LastConfirmedAt.Time.UnixMicro()
		}
		m.sourceAnchor = stored.Anchor
		// All private writers, including the original manual editor, record
		// the human owner. Ownership of the Agent can subsequently change.
		if (scope.Kind == "agent" && m.UpdatedBy != scope.Owner) || (scope.Kind != "agent" && m.SourceType == "upload") {
			continue
		}
		if scope.Kind == "listing" && scope.Owner != a.UserID && m.Status != "active" {
			continue
		}
		m.UpdatedAt = row.UpdatedAt.Time
		m.Checksum = row.Checksum
		m.CanEdit = scope.editableBy(a)
		result = append(result, visibleMemory(m, scope, a))
	}
	return result, nil
}
func (s *Service) memoryList(w http.ResponseWriter, r *http.Request) {
	store, a, ok := s.maintenanceStore(w, r)
	if !ok {
		return
	}
	q := db.New(store.Pool)
	scope, err := managedMemoryScope(r.Context(), q, a, r.URL.Query().Get("listing_id"), r.URL.Query().Get("agent_id"), false)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if r.URL.Query().Get("view") == "publication" {
		if scope.Kind != "agent" || scope.Owner != a.UserID {
			failHTTP(w, problem(404, "not_found"))
			return
		}
		rows, err := listMemoryScope(r.Context(), q, a, scope)
		if err != nil {
			failHTTP(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": publicationOptions(rows)})
		return
	}
	items, err := listMemoryScope(r.Context(), q, a, scope)
	if err == nil && scope.Kind == "agent" && scope.ListingID != "" {
		var public memoryScope
		public, err = resolveMemoryScope(r.Context(), q, a, scope.ListingID, "")
		if err == nil {
			var inherited []Memory
			inherited, err = listMemoryScope(r.Context(), q, a, public)
			for i := range inherited {
				inherited[i].CanEdit = false
			}
			items = append(items, inherited...)
		}
	}
	if err != nil {
		failHTTP(w, err)
		return
	}
	result := memoryList{Items: items, CanManage: scope.editableBy(a)}
	if scope.Kind == "agent" {
		result.RuntimeSupported = &scope.RuntimeSupported
	}
	respond(w, 200, result)
}
func (s *Service) memoryCreate(w http.ResponseWriter, r *http.Request) {
	store, a, ok := s.maintenanceStore(w, r)
	if !ok {
		return
	}
	var input memoryInput
	if !decode(w, r, &input) {
		return
	}
	if input.RequestID != "" && !validID(input.RequestID) {
		failHTTP(w, problem(400, "invalid_id"))
		return
	}
	tx, err := store.Pool.Begin(r.Context())
	if err != nil {
		failHTTP(w, err)
		return
	}
	defer tx.Rollback(r.Context())
	q := db.New(tx)
	if _, err = q.SeeyonPlazaStoreLockWorkspaceForPublish(r.Context(), a.WorkspaceID); err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	scope, err := managedMemoryScope(r.Context(), q, a, input.ListingID, input.AgentID, true)
	if err == nil && !scope.editableBy(a) {
		err = problem(403, "memory_read_only")
	}
	if err != nil {
		failHTTP(w, err)
		return
	}
	if err = q.SeeyonMemoryScopeLock(r.Context(), a.WorkspaceID+":"+scope.Kind+":"+scope.ID); err != nil {
		failHTTP(w, err)
		return
	}
	m, err := validateMemory(input, scope)
	if err != nil {
		failHTTP(w, err)
		return
	}
	// Normalize the input before fingerprinting it. The row identity is scoped to
	// the creator, and the original fingerprint remains with edits and tombstones.
	id, fingerprint := NewID(), ""
	if input.RequestID != "" {
		id = uuid.NewSHA1(uuid.NameSpaceOID, []byte("multica-memory-create:"+a.WorkspaceID+":"+a.UserID+":"+scope.Kind+":"+scope.ID+":"+canonicalMemoryID(input.RequestID))).String()
		fingerprint = memoryChecksum(m)
		prior, found, replayErr := replayMemoryCreate(r.Context(), q, a, scope, id, fingerprint)
		if replayErr != nil {
			failHTTP(w, replayErr)
			return
		}
		if found {
			respond(w, 201, prior)
			return
		}
	}
	if err = checkMemoryProject(r.Context(), q, a, m.ProjectID, false); err != nil {
		failHTTP(w, err)
		return
	}
	rows, err := readMemoryScope(r.Context(), q, a, scope, projectaccess.Hidden{})
	if err != nil {
		failHTTP(w, err)
		return
	}
	m.ID = id
	m.UpdatedBy = a.UserID
	if scope.Kind == "agent" && scope.Owner != a.UserID {
		m.EditedBy = a.UserID
		m.UpdatedBy = scope.Owner
	}
	m.Checksum = memoryChecksum(m)
	if err = checkMemorySaveBudget(rows, m); err != nil {
		failHTTP(w, err)
		return
	}
	raw, _ := json.Marshal(struct {
		Memory
		CreateFingerprint string `json:"create_fingerprint,omitempty"`
	}{m, fingerprint})
	n, err := q.SeeyonMemoryInsert(r.Context(), db.SeeyonMemoryInsertParams{ID: m.ID, WorkspaceID: a.WorkspaceID, Scope: scope.Kind, ScopeID: scope.ID, Data: raw, Checksum: m.Checksum})
	if err == nil && n != 1 {
		err = problem(409, "memory_request_conflict")
	}
	if err == nil {
		err = recordMemoryEvent(r.Context(), q, a, scope, m, "", "created")
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		failHTTP(w, err)
		return
	}
	m.UpdatedAt = time.Now().UTC()
	m.CanEdit = true
	respond(w, 201, m)
}

func replayMemoryCreate(ctx context.Context, q *db.Queries, a Actor, scope memoryScope, id, fingerprint string) (Memory, bool, error) {
	row, err := q.SeeyonMemoryGetCreateResult(ctx, db.SeeyonMemoryGetCreateResultParams{ID: id, WorkspaceID: a.WorkspaceID, Scope: scope.Kind, ScopeID: scope.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Memory{}, false, nil
	}
	if err != nil {
		return Memory{}, false, err
	}
	if row.CreateFingerprint != fingerprint {
		return Memory{}, false, problem(409, "memory_request_conflict")
	}
	if row.Deleted {
		return Memory{}, false, problem(409, "memory_import_removed")
	}
	var memory Memory
	if err = json.Unmarshal(row.Data, &memory); err != nil {
		return Memory{}, false, err
	}
	if err = checkMemoryProject(ctx, q, a, memory.ProjectID, true); err != nil {
		return Memory{}, false, err
	}
	if scope.Kind == "agent" && memory.UpdatedBy != scope.Owner {
		return Memory{}, false, problem(409, "memory_request_conflict")
	}
	memory.UpdatedAt = row.UpdatedAt.Time
	memory.Checksum = row.Checksum
	memory.CanEdit = true
	return visibleMemory(memory, scope, a), true, nil
}
func (s *Service) memoryUpdate(w http.ResponseWriter, r *http.Request) { s.memoryChange(w, r, false) }
func (s *Service) memoryDelete(w http.ResponseWriter, r *http.Request) { s.memoryChange(w, r, true) }
func (s *Service) memoryChange(w http.ResponseWriter, r *http.Request, remove bool) {
	store, a, ok := s.maintenanceStore(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "memoryID")
	if !validID(id) {
		failHTTP(w, problem(400, "invalid_id"))
		return
	}
	id = canonicalMemoryID(id)
	var patch map[string]json.RawMessage
	if !decode(w, r, &patch) {
		return
	}
	tx, err := store.Pool.Begin(r.Context())
	if err != nil {
		failHTTP(w, err)
		return
	}
	defer tx.Rollback(r.Context())
	q := db.New(tx)
	if _, err = q.SeeyonPlazaStoreLockWorkspaceForPublish(r.Context(), a.WorkspaceID); err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	row, err := q.SeeyonMemoryGet(r.Context(), db.SeeyonMemoryGetParams{ID: id, WorkspaceID: a.WorkspaceID})
	if err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	listingID, agentID := "", ""
	if row.Scope == "listing" {
		listingID = row.ScopeID
	} else {
		agentID = row.ScopeID
	}
	scope, err := managedMemoryScope(r.Context(), q, a, listingID, agentID, true)
	if err == nil && !scope.editableBy(a) {
		err = problem(403, "memory_read_only")
	}
	if err != nil {
		failHTTP(w, err)
		return
	}
	if err = q.SeeyonMemoryScopeLock(r.Context(), a.WorkspaceID+":"+scope.Kind+":"+scope.ID); err != nil {
		failHTTP(w, err)
		return
	}
	var old Memory
	if err = json.Unmarshal(row.Data, &old); err != nil {
		failHTTP(w, err)
		return
	}
	if scope.Kind == "agent" && old.UpdatedBy != scope.Owner {
		failHTTP(w, problem(404, "not_found"))
		return
	}
	if err = checkMemoryProject(r.Context(), q, a, old.ProjectID, true); err != nil {
		failHTTP(w, err)
		return
	}
	input, err := mergeMemoryPatch(old, patch)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if input.Checksum == "" || input.Checksum != row.Checksum {
		failHTTP(w, problem(409, "memory_conflict"))
		return
	}
	var n int64
	var m Memory
	if remove {
		n, err = q.SeeyonMemoryDelete(r.Context(), db.SeeyonMemoryDeleteParams{ID: id, WorkspaceID: a.WorkspaceID, Checksum: input.Checksum})
	} else {
		input.uploaded = old.SourceType == "upload" || old.SourceType == "auto_extracted"
		m, err = validateMemory(input, scope)
		if err != nil {
			failHTTP(w, err)
			return
		}

		if err = checkMemoryProject(r.Context(), q, a, m.ProjectID, false); err != nil {
			failHTTP(w, err)
			return
		}
		m.ID = id
		rows, e := readMemoryScope(r.Context(), q, a, scope, projectaccess.Hidden{})
		if e != nil {
			failHTTP(w, e)
			return
		}
		if sameMemoryContent(old, m) {
			m.ManuallyEdited = old.ManuallyEdited
			if !old.ManuallyEdited {
				m.SourceBasis = old.SourceBasis
			}
		} else {
			m.ManuallyEdited = true
			if sameAttestedExperience(old, m) {
				m.SourceBasis = old.SourceBasis
				m.ManuallyEdited = false
			}
		}
		searchableEligible := (old.SourceType == "upload" || old.SourceType == "auto_extracted") && scope.Kind == "agent" && m.Kind == "experience" && m.LoadMode == "on_demand"
		if m.Status == "disabled" && searchableEligible && (old.Status == "searchable" || (old.Status == "disabled" && old.RestoreStatus == "searchable")) {
			m.RestoreStatus = "searchable"
		}
		m.SourceFile, m.SourcePath = old.SourceFile, old.SourcePath
		m.SourceType = old.SourceType
		m.SourceTaskID = old.SourceTaskID
		m.SourceEvidence = old.SourceEvidence
		m.SourceTopic = old.SourceTopic
		m.SourceLineage = old.SourceLineage
		m.SourceObserved = old.SourceObserved
		m.UpdatedBy = a.UserID
		if scope.Kind == "agent" && scope.Owner != a.UserID {
			m.EditedBy = a.UserID
			m.UpdatedBy = scope.Owner
		}
		m.Checksum = memoryChecksum(m)
		if e = checkMemorySaveBudget(rows, m); e != nil {
			failHTTP(w, e)
			return
		}
		raw, _ := json.Marshal(m)
		n, err = q.SeeyonMemoryUpdate(r.Context(), db.SeeyonMemoryUpdateParams{ID: id, WorkspaceID: a.WorkspaceID, PreviousChecksum: input.Checksum, Checksum: m.Checksum, Data: raw})
	}
	if err != nil {
		failHTTP(w, err)
		return
	}
	if n != 1 {
		failHTTP(w, problem(409, "memory_conflict"))
		return
	}
	eventMemory, action := m, "updated"
	if remove {
		eventMemory = old
		action = "deleted"
	}
	if err = recordMemoryEvent(r.Context(), q, a, scope, eventMemory, row.Checksum, action); err != nil {
		failHTTP(w, err)
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		failHTTP(w, err)
		return
	}
	if remove {
		respond(w, 200, map[string]bool{"deleted": true})
	} else {
		m.UpdatedAt = time.Now().UTC()
		m.CanEdit = true
		respond(w, 200, visibleMemory(m, scope, a))
	}
}

// MemoryDelivery freezes a task's authorized context on first claim. A resumed
// claim receives the same bytes even when its publisher edits an entry meanwhile.
func (s *Store) MemoryDelivery(ctx context.Context, workspace, agent, owner, viewer, task, project, taskType, prompt, root string, indexedExperiences bool, issueContext ...string) (*agentmemory.Bundle, error) {
	if !validID(owner) {
		return nil, nil
	}
	q := db.New(s.Pool)
	teamViewer := ""
	if indexedExperiences && validID(viewer) && viewer != owner {
		allowed, err := CanReceiveTeamExperience(ctx, q, db.SeeyonTeamMemoryViewerParams{Task: memoryUUID(task), Agent: memoryUUID(agent), Workspace: memoryUUID(workspace), Owner: memoryUUID(owner), Viewer: memoryUUID(viewer)}, project)
		if err != nil {
			return nil, err
		}
		if allowed {
			teamViewer = viewer
		}
	}
	raw, err := q.SeeyonMemoryDeliveryGet(ctx, db.SeeyonMemoryDeliveryGetParams{TaskID: task, WorkspaceID: workspace, AgentID: agent})
	if err == nil {
		return s.frozenTaskMemory(ctx, q, raw, workspace, agent, task, project, root, owner == viewer, teamViewer, owner)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	actor := Actor{WorkspaceID: workspace, UserID: owner}
	scope, err := resolveMemoryScope(ctx, q, actor, "", agent)
	if err != nil {
		return nil, err
	}
	entries := []Memory{}
	if owner == viewer {
		entries, err = listMemoryScope(ctx, q, actor, scope)
		if err != nil {
			return nil, err
		}
	} else if teamViewer != "" {
		rows, err := q.SeeyonTeamExperiences(ctx, db.SeeyonTeamExperiencesParams{Workspace: memoryUUID(workspace), Agent: memoryUUID(agent), Owner: owner, Project: project})
		if err != nil {
			return nil, err
		}
		for _, data := range rows {
			var m Memory
			if err := json.Unmarshal(data, &m); err != nil {
				return nil, err
			}
			entries = append(entries, m)
		}
	}
	if scope.ListingID != "" {
		public, e := resolveMemoryScope(ctx, q, actor, scope.ListingID, "")
		if e != nil {
			return nil, e
		}
		inherited, e := listMemoryScope(ctx, q, actor, public)
		if e != nil {
			return nil, e
		}
		entries = append(inherited, entries...)
	}
	b := agentmemory.Bundle{Format: agentmemory.Format, AgentID: agent, TaskID: task, WorkspaceID: workspace, Root: root, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano), IndexedExperiences: indexedExperiences, Entries: []agentmemory.Entry{}}
	var directoryRules []agentmemory.Entry
	if owner == viewer && scope.ListingID == "" {
		rules, e := manualWorkspaceRules(ctx, q, workspace, agent, owner)
		if e != nil {
			return nil, e
		}
		directoryRules = rules
	}
	scopedProject := projectTaskExperiences(&b, entries, directoryRules, owner == viewer || teamViewer != "", project, taskType, prompt, issueContext...)
	if len(b.Entries) == 0 && scope.ListingID == "" {
		history, e := q.SeeyonMemoryHasAgentHistory(ctx, db.SeeyonMemoryHasAgentHistoryParams{WorkspaceID: workspace, AgentID: agent})
		if e != nil {
			return nil, e
		}
		if !history.Bool {
			return nil, nil
		}
	}
	if !agentmemory.IndexFitsWorkspaceReader(b) {
		return nil, problem(409, "memory_storage_budget_exceeded")
	}
	if len(b.Entries) > agentmemory.MaxIndexedTaskEntries {
		return nil, problem(409, "memory_limit_exceeded")
	}
	if !indexedExperiences && len(b.Entries) > agentmemory.MaxEntries {
		return nil, problem(409, "memory_runtime_upgrade_required")
	}
	b.Seal()
	if err := agentmemory.Validate(b, workspace, agent, task); err != nil {
		return nil, problem(409, "invalid_memory")
	}
	snapshot := storedTaskMemory{Bundle: b, ScopedProjectID: &scopedProject}
	if teamViewer != "" {
		snapshot.TeamViewer = teamViewer
		snapshot.TeamOwner = owner
	}
	raw, _ = json.Marshal(snapshot)
	if len(raw) > b.ByteLimit() {
		return nil, problem(409, "memory_limit_exceeded")
	}
	raw, err = q.SeeyonMemoryDeliveryPut(ctx, db.SeeyonMemoryDeliveryPutParams{TaskID: task, WorkspaceID: workspace, AgentID: agent, Data: raw})
	if err != nil {
		return nil, err
	}
	return s.frozenTaskMemory(ctx, q, raw, workspace, agent, task, project, root, owner == viewer, teamViewer, owner)
}
func matchesMemory(m Memory, prompt string) bool {
	text := strings.ToLower(prompt)
	for _, tag := range append(append([]string{}, m.Tags...), m.Category, m.Title) {
		if len(strings.TrimSpace(tag)) >= 2 && strings.Contains(text, strings.ToLower(strings.TrimSpace(tag))) {
			return true
		}
	}
	return m.ProjectID != "" || m.TaskType != ""
}

func memoryUUID(value string) pgtype.UUID { id, _ := parseID(value); return id }

// Long legacy documents stay editable and discoverable without exceeding the
// per-entry delivery budget or silently truncating their original content.
func splitMemoryContent(content string) []string {
	parts := []string{}
	for len(content) > agentmemory.MaxContentBytes {
		cut := agentmemory.MaxContentBytes
		for cut > 0 && !utf8.RuneStart(content[cut]) {
			cut--
		}
		if newline := strings.LastIndexByte(content[:cut], '\n'); newline > cut/2 {
			cut = newline + 1
		}
		parts = append(parts, content[:cut])
		content = content[cut:]
	}
	return append(parts, content)
}
func checkMemorySummaryBudget(existing []Memory, candidate Memory) error {
	experienceBytes, experienceCount := 0, 0
	for index, m := range append(existing, candidate) {
		if index < len(existing) && m.ID != "" && m.ID == candidate.ID {
			continue
		}
		if m.Kind == "experience" && m.Status == "active" && m.LoadMode == "always" {
			experienceBytes += len(m.Title) + len(m.Summary) + 128
			experienceCount++
		}
	}
	if experienceBytes > 8*1024 || experienceCount > 8 {
		return problem(400, "memory_context_budget_exceeded")
	}
	return nil
}

// Always-loaded experience has a bounded summary budget at save time. Matching
// experiences fill the remaining space; the rest remain available in the index.
func selectMemoryExperiences(entries []agentmemory.Entry) {
	count, size := 0, 0
	for _, mode := range []string{"always", "matched"} {
		for i := range entries {
			e := &entries[i]
			if e.Kind != "experience" || !e.Selected || e.LoadMode != mode {
				continue
			}
			cost := len(e.Title) + len(e.Summary) + 128
			if count >= agentmemory.DefaultInlineExperienceCount || size+cost > agentmemory.DefaultInlineExperienceBytes {
				e.Selected = false
				continue
			}
			count++
			size += cost
		}
	}
}

func memoryRuntimeSupported(raw []byte) bool {
	var info struct {
		Capabilities []string `json:"capabilities"`
	}
	if json.Unmarshal(raw, &info) != nil {
		return false
	}
	for _, value := range info.Capabilities {
		if value == "seeyon-agent-memory-v2" {
			return true
		}
	}
	return false
}

func sameMemoryContent(old, next Memory) bool {
	return old.Kind == next.Kind && old.Content == next.Content && old.Title == next.Title && old.Summary == next.Summary &&
		old.ProjectID == next.ProjectID && old.TaskType == next.TaskType && old.Category == next.Category && slices.Equal(old.Tags, next.Tags) &&
		old.LoadMode == next.LoadMode
}

func mergeMemoryPatch(old Memory, patch map[string]json.RawMessage) (memoryInput, error) {
	input := memoryInput{ListingID: old.ListingID, AgentID: old.AgentID, Kind: old.Kind, Title: old.Title, Summary: old.Summary, Content: old.Content, Category: old.Category, Tags: old.Tags, ProjectID: old.ProjectID, TaskType: old.TaskType, LoadMode: old.LoadMode, Status: old.Status}
	raw, _ := json.Marshal(input)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	for key, value := range patch {
		if _, ok := fields[key]; !ok {
			return input, problem(400, "invalid_memory")
		}
		if string(value) == "null" {
			if key == "tags" {
				value = json.RawMessage(`[]`)
			} else {
				return input, problem(400, "invalid_memory")
			}
		}
		if key == "listing_id" || key == "agent_id" {
			var id string
			if json.Unmarshal(value, &id) != nil {
				return input, problem(400, "invalid_memory")
			}
			expected := old.AgentID
			if key == "listing_id" {
				expected = old.ListingID
			}
			if id == "" {
				continue
			}
			if id != expected {
				return input, problem(400, "invalid_memory")
			}
		}
		fields[key] = value
	}
	raw, _ = json.Marshal(fields)
	if err := json.Unmarshal(raw, &input); err != nil {
		return input, problem(400, "invalid_memory")
	}
	return input, nil
}

func selectMemoryRules(entries []agentmemory.Entry) {
	inline := 0
	for i := range entries {
		e := &entries[i]
		if e.Kind != "rule" || !e.Selected || e.RequiredRead {
			continue
		}
		if inline+len(e.Content) > agentmemory.DefaultInlineRuleBytes {
			e.RequiredRead = true
		} else {
			inline += len(e.Content)
		}
	}
}

const memoryScopeWireBudget = 7 * 1024 * 1024 / 2

func memoryWireEntry(m Memory) agentmemory.Entry {
	return agentmemory.Entry{ID: m.ID, Kind: m.Kind, Title: m.Title, Summary: m.Summary, Content: m.Content, LoadMode: m.LoadMode, Scope: m.Scope, Checksum: agentmemory.Digest(m.Content)}
}
func checkMemorySaveBudget(existing []Memory, candidate Memory) error {
	// Large mandatory rules remain usable through required-read pointers.
	if err := checkMemorySummaryBudget(existing, candidate); err != nil {
		return err
	}
	projected := make([]Memory, 0, len(existing)+1)
	for _, m := range existing {
		if candidate.ID != "" && m.ID == candidate.ID {
			continue
		}
		projected = append(projected, m)
	}
	projected = append(projected, candidate)
	if candidate.Scope == "agent" {
		return checkPrivateLibraryBudget(projected)
	}
	return checkPublicMemoryBudget(projected)
}
func checkMemoryWireBudget(entries []Memory) error {
	projected := make([]agentmemory.Entry, 0, len(entries))
	for _, m := range entries {
		if m.Status == "active" {
			projected = append(projected, memoryWireEntry(m))
		}
	}
	raw, _ := json.Marshal(projected)
	if len(raw) > memoryScopeWireBudget {
		return problem(400, "memory_storage_budget_exceeded")
	}
	return nil
}

func legacyMemorySeeds(scope memoryScope, p Package) [][]Memory {
	result := [][]Memory{}
	for _, f := range p.Files {
		kind, title, mode := "", "", "on_demand"
		switch f.Path {
		case "profile/rules.md":
			kind, title, mode = "rule", "工作规则", "always"
		case "knowledge/experience.md":
			kind, title = "experience", "提炼经验"
		default:
			continue
		}
		parts := splitMemoryContent(f.Content)
		seeds := []Memory{}
		for partIndex, content := range parts {
			seedPath, partTitle, summary, partMode := f.Path, title, "", mode
			if partIndex > 0 {
				seedPath = fmt.Sprintf("%s#part-%d", f.Path, partIndex+1)
			}
			if len(parts) > 1 {
				partTitle = fmt.Sprintf("%s · %d/%d", title, partIndex+1, len(parts))
				summary = "历史长文已分段保留，可逐条整理适用范围和加载方式。"
				if kind != "rule" {
					partMode = "on_demand"
				}
			}
			id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("multica-memory:"+scope.ID+":"+seedPath)).String()
			m := Memory{ID: id, Kind: kind, Title: partTitle, Summary: summary, Content: content, Tags: []string{}, LoadMode: partMode, Status: "active", Scope: "listing", ListingID: scope.ID, SourceType: "distilled", UpdatedBy: scope.Owner}
			m.Checksum = memoryChecksum(m)
			seeds = append(seeds, m)
		}
		result = append(result, seeds)
	}
	return result
}

// Publication checks potential first-import content under the same scope lock
// as manual saves, so new public seeds cannot exceed installed Agents' budget.
func checkPublishedMemoryBudget(ctx context.Context, q *db.Queries, actor Actor, listing string, p Package) error {
	if err := q.SeeyonMemoryScopeLock(ctx, actor.WorkspaceID+":listing:"+listing); err != nil {
		return err
	}
	rows, err := q.SeeyonMemoryList(ctx, db.SeeyonMemoryListParams{WorkspaceID: actor.WorkspaceID, Scope: "listing", ScopeID: listing})
	if err != nil {
		return err
	}
	entries := []Memory{}
	for _, row := range rows {
		var m Memory
		if err = json.Unmarshal(row.Data, &m); err != nil {
			return err
		}
		entries = append(entries, m)
	}
	for _, seeds := range legacyMemorySeeds(memoryScope{Kind: "listing", ID: listing, Owner: actor.UserID}, p) {
		present, e := q.SeeyonMemorySeedExists(ctx, db.SeeyonMemorySeedExistsParams{WorkspaceID: actor.WorkspaceID, ID: seeds[0].ID})
		if e != nil {
			return e
		}
		if !present {
			entries = append(entries, seeds...)
		}
	}
	return checkPublicMemoryBudget(entries)
}

func checkPublicMemoryBudget(entries []Memory) error {
	if len(entries) > agentmemory.MaxPublicLibraryEntries {
		return problem(400, "memory_limit_exceeded")
	}
	if len(entries) > agentmemory.MaxEntries {
		b := agentmemory.Bundle{Installation: true}
		for _, m := range entries {
			if m.Status == "active" {
				b.Entries = append(b.Entries, portableMemoryEntry(m))
			}
		}
		if !agentmemory.IndexFitsWorkspaceReader(b) {
			return problem(400, "memory_storage_budget_exceeded")
		}
	}
	return checkMemoryWireBudget(entries)
}

func canonicalMemoryID(value string) string {
	id, err := uuid.Parse(value)
	if err != nil {
		return value
	}
	return id.String()
}

// LegacyMemoryClaim specifies which memory and prior context an older CLI would actually use.
type LegacyMemoryClaim struct {
	TaskID, ProjectID, TaskType, PriorSession, PriorWorkdir string
	IncludePrivate                                          bool
}

// A cold ordinary task with no applicable guidance can use the old protocol.
// A frozen task or reused execution context must not silently lose its rules or revocations.
func (s *Store) MemoryRuntimeRequired(ctx context.Context, workspace, agent string, claim LegacyMemoryClaim) (bool, error) {
	q := db.New(s.Pool)
	scope, err := q.SeeyonMemoryAgentScope(ctx, db.SeeyonMemoryAgentScopeParams{ScopeID: agent, WorkspaceID: workspace})
	if err != nil || scope.ListingID != "" {
		return scope.ListingID != "", err
	}
	state, err := q.SeeyonLegacyMemoryClaim(ctx, db.SeeyonLegacyMemoryClaimParams{
		RelativeProject: relativeProject.String(),
		WorkspaceID:     workspace, AgentID: agent, TaskID: claim.TaskID, ProjectID: claim.ProjectID, TaskType: claim.TaskType,
		PriorSession: claim.PriorSession, PriorWorkdir: claim.PriorWorkdir, IncludePrivate: claim.IncludePrivate,
	})
	if err != nil {
		return false, err
	}
	if state.PriorRequired {
		return true, nil
	}
	if state.UnknownPrior {
		history, e := q.SeeyonMemoryHasAgentHistory(ctx, db.SeeyonMemoryHasAgentHistoryParams{WorkspaceID: workspace, AgentID: agent})
		if e != nil || history.Bool {
			return history.Bool, e
		}
	}
	if state.Frozen {
		return state.FrozenRequired, nil
	}
	if state.PrivateRequired || !claim.IncludePrivate {
		return state.PrivateRequired, nil
	}
	rules, err := manualWorkspaceRules(ctx, q, workspace, agent, scope.OwnerID)
	return len(rules) > 0, err
}

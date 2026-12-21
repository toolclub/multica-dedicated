// Shared-agent skill copy (shared-agent-skill-copy, seeyon fork).
//
// A shared agent can be duplicated into the receiving workspace, but its skills
// live in the publisher's workspace and an agent_skill row must point at a
// skill of the same workspace. This file clones those skills on the way in:
// the agent create hook calls attachCreateAgentSkills, which resolves every
// requested skill id into one of three cases — local (attach as-is), copyable
// through a share (clone into this workspace inside the create transaction),
// or rejected (400). Upstream files only carry the one-line call; the SQL lives
// in pkg/db/queries/seeyon_shared_skill_copy.sql.
package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	skillpkg "github.com/multica-ai/multica/server/internal/skill"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// agentCopyOriginType is the skill.config.origin.type written on a clone, next
// to the import provenance types the skill UI already understands.
const agentCopyOriginType = "agent-copy"

// Machine-readable refusals. The create endpoint otherwise reserves 409 for an
// agent-name conflict and has no 413; giving the copy refusals their own stable
// codes is what lets the form explain them instead of toasting the English
// sentence or claiming the agent name is taken.
const (
	sharedSkillCopyCapExceededCode   = "shared_skill_copy_cap_exceeded"
	sharedSkillCopyNameExhaustedCode = "shared_skill_copy_name_exhausted"
)

// Cap categories travel with the 413 so the client can localize which limit
// was broken while still reading one stable code.
const (
	skillCopyCapCategoryFileSize   = "file_size"
	skillCopyCapCategoryBundleSize = "bundle_size"
	skillCopyCapCategoryFileCount  = "file_count"
)

// errSharedSkillCopyNameExhausted means every rename attempt collided, so the
// clone could not get a name. It aborts the agent create rather than attaching
// a differently named skill the user did not ask for.
var errSharedSkillCopyNameExhausted = errors.New("no free name left for the copied skill")

// sharedSkillCopyCapError is a cap violation with the machine facts the client
// needs (category + display limit) on top of the same errImportCapExceeded
// family the skill import path reports.
type sharedSkillCopyCapError struct {
	category string
	limit    string
	err      error
}

func (e *sharedSkillCopyCapError) Error() string { return e.err.Error() }
func (e *sharedSkillCopyCapError) Unwrap() error { return e.err }

func newSharedSkillCopyCapError(category, limit, format string, args ...any) error {
	return &sharedSkillCopyCapError{
		category: category,
		limit:    limit,
		err:      fmt.Errorf("%w: "+format, append([]any{errImportCapExceeded}, args...)...),
	}
}

// mibLabel renders a byte cap the way the API reports it to the client.
func mibLabel(bytes int) string { return fmt.Sprintf("%d MiB", bytes>>20) }

// uniqueSkillIDs keeps the first occurrence of every requested id.
func uniqueSkillIDs(ids []pgtype.UUID) []pgtype.UUID {
	if len(ids) < 2 {
		return ids
	}
	seen := make(map[pgtype.UUID]struct{}, len(ids))
	out := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// sharedSkillCopyFileSize is the compare-only view of a supporting file: the
// metadata pre-flight (octet lengths) and the post-read recheck (actual byte
// lengths) both validate through it, so the two passes cannot drift.
type sharedSkillCopyFileSize struct {
	path string
	size int64
}

// sharedSkillCopyAfterPreflight is a test seam. It runs between the metadata
// pre-flight and the content/file reads, which is the only deterministic point
// to stage the source changing mid-copy for the TOCTOU recheck test. Production
// leaves it nil.
var sharedSkillCopyAfterPreflight func(ctx context.Context, skillID pgtype.UUID)

// sharedSkillCopyReadContent is a test seam around the body query. It lets a
// cap test assert that a rejected skill never reaches the query that loads the
// body. Production calls the generated query.
var sharedSkillCopyReadContent = func(ctx context.Context, qtx *db.Queries, skillID pgtype.UUID) (string, error) {
	return qtx.GetSharedSkillCopyContent(ctx, skillID)
}

// validateSharedSkillCopyLimits applies the skill-import caps to a copy using
// only sizes: the body length plus each supporting file's byte length. It runs
// twice — once on metadata before anything is read, and once on the bytes that
// were actually read, because a publisher can change the skill between the two
// statements (READ COMMITTED).
//
// The body counts as one file for the per-file cap and into the bundle total.
// The 256-file cap counts supporting files only, exactly like the import path,
// where SKILL.md is the body rather than a bundle entry.
func validateSharedSkillCopyLimits(contentBytes int64, files []sharedSkillCopyFileSize) error {
	if contentBytes > int64(maxImportFileSize) {
		return newSharedSkillCopyCapError(skillCopyCapCategoryFileSize, mibLabel(maxImportFileSize),
			"SKILL.md is %d bytes, exceeding the %d byte per-file limit", contentBytes, maxImportFileSize)
	}
	totalBytes := contentBytes
	supportingFiles := 0
	for _, file := range files {
		if skillpkg.IsReservedContentPath(file.path) {
			continue
		}
		supportingFiles++
		if supportingFiles > maxImportFileCount {
			return newSharedSkillCopyCapError(skillCopyCapCategoryFileCount, fmt.Sprintf("%d", maxImportFileCount),
				"skill copy exceeds the %d file limit", maxImportFileCount)
		}
		if file.size > int64(maxImportFileSize) {
			return newSharedSkillCopyCapError(skillCopyCapCategoryFileSize, mibLabel(maxImportFileSize),
				"%s is %d bytes, exceeding the %d byte per-file limit", file.path, file.size, maxImportFileSize)
		}
		totalBytes += file.size
		if totalBytes > int64(maxImportTotalSize) {
			return newSharedSkillCopyCapError(skillCopyCapCategoryBundleSize, mibLabel(maxImportTotalSize),
				"skill copy is %d bytes, exceeding the %d byte limit", totalBytes, maxImportTotalSize)
		}
	}
	return nil
}

// attachCreateAgentSkills resolves the requested skill ids against the new
// agent and attaches them inside the caller's transaction. A local skill
// attaches as-is; a cross-workspace skill is cloned first when it is reachable
// through an active share row or a global agent; any other id keeps the
// historical 400. It returns false after writing the HTTP error, leaving the
// caller to return and the deferred rollback to discard everything.
//
// creatorID is the copying user: the clone records them as its creator.
func (h *Handler) attachCreateAgentSkills(
	w http.ResponseWriter, r *http.Request, tx pgx.Tx, qtx *db.Queries,
	agentID, workspaceID, creatorID pgtype.UUID, skillIDs, disabledSkillIDs []pgtype.UUID, viewer skillViewer,
) bool {
	ctx := r.Context()
	// A duplicate can carry the source agent's per-skill enable state. Match it
	// by the REQUESTED id: for a cloned cross-workspace skill that id names the
	// source row, while the row attached here has a fresh local id.
	disabled := make(map[pgtype.UUID]struct{}, len(disabledSkillIDs))
	for _, id := range disabledSkillIDs {
		disabled[id] = struct{}{}
	}
	// Read the workspace policy lazily: most creates only attach local skills
	// and must not pay for an extra workspace read.
	policyRead := false
	policyDenied := false
	ensurePolicy := func() bool {
		if policyRead {
			return !policyDenied
		}
		policyRead = true
		ws, err := qtx.GetWorkspace(ctx, workspaceID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load workspace settings")
			return false
		}
		policyDenied = sharing.PolicyDenies(sharing.ParsePolicy(ws.Settings))
		return !policyDenied
	}

	// A repeated id is a malformed duplicate, not a request to clone the same
	// skill twice (the second AddAgentSkill would collide after the first clone
	// already attached a row).
	for _, skillID := range uniqueSkillIDs(skillIDs) {
		local, err := qtx.GetSkillInWorkspace(ctx, db.GetSkillInWorkspaceParams{
			ID:          skillID,
			WorkspaceID: workspaceID,
		})
		if err == nil {
			if !viewer.canViewSkill(skillAccessOf(local)) {
				writeError(w, http.StatusBadRequest, "skill does not belong to this workspace")
				return false
			}
			if err := qtx.AddAgentSkill(ctx, db.AddAgentSkillParams{
				AgentID: agentID,
				SkillID: local.ID,
			}); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to attach agent skill")
				return false
			}
			if _, off := disabled[skillID]; off {
				if _, err := qtx.SetAgentSkillEnabled(ctx, db.SetAgentSkillEnabledParams{
					AgentID: agentID,
					SkillID: local.ID,
					Enabled: false,
				}); err != nil {
					writeError(w, http.StatusInternalServerError, "failed to disable copied skill")
					return false
				}
			}
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to load skill")
			return false
		}

		source, err := qtx.GetSkillCopyableThroughAgentShare(ctx, db.GetSkillCopyableThroughAgentShareParams{
			SkillID:     skillID,
			WorkspaceID: workspaceID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				// The one branch that preserves the pre-copy behavior: an id
				// that is neither local nor reachable through a share.
				writeError(w, http.StatusBadRequest, "skill does not belong to this workspace")
				return false
			}
			writeError(w, http.StatusInternalServerError, "failed to load skill")
			return false
		}

		// CP-14: a workspace that has banned foreign agents must not become a
		// skill-export path. The policy is checked after reachability so an
		// unrelated id still gets the same 400 as before, and so the denial
		// only ever describes skills this workspace can actually see.
		if !ensurePolicy() {
			if policyDenied {
				writeErrorCode(w, http.StatusConflict, "workspace_foreign_agent_policy_denied",
					"this workspace does not accept foreign agents; their skills cannot be copied")
			}
			return false
		}

		cloned, err := h.cloneSharedAgentSkill(ctx, r, tx, qtx, source, workspaceID, creatorID)
		if err != nil {
			var capErr *sharedSkillCopyCapError
			if errors.As(err, &capErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
					"error":    capErr.Error(),
					"code":     sharedSkillCopyCapExceededCode,
					"category": capErr.category,
					"limit":    capErr.limit,
				})
			} else if errors.Is(err, errSharedSkillCopyNameExhausted) {
				writeErrorCode(w, http.StatusConflict, sharedSkillCopyNameExhaustedCode, err.Error())
			} else {
				slog.Warn("agent create: clone shared skill failed", append(
					logger.RequestAttrs(r),
					"workspace_id", uuidToString(workspaceID),
					"skill_id", uuidToString(skillID),
					"error", err,
				)...)
				writeError(w, http.StatusInternalServerError, "failed to copy shared skill")
			}
			return false
		}
		if err := qtx.AddAgentSkill(ctx, db.AddAgentSkillParams{
			AgentID: agentID,
			SkillID: cloned,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to attach agent skill")
			return false
		}
		if _, off := disabled[skillID]; off {
			if _, err := qtx.SetAgentSkillEnabled(ctx, db.SetAgentSkillEnabledParams{
				AgentID: agentID,
				SkillID: cloned,
				Enabled: false,
			}); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to disable copied skill")
				return false
			}
		}
	}
	return true
}

// cloneSharedAgentSkill copies one reachable cross-workspace skill, including
// its supporting files, into workspaceID inside the caller's transaction. The
// returned id is the new local skill.
//
// Import caps are reused verbatim: a clone is another way for bytes to enter a
// workspace, so it must not be a way around the file count / per-file / bundle
// limits. The body counts as one file (single-file cap) and into the bundle
// total, so an oversized SKILL.md is refused like any other file.
//
// The read is three steps: (1) metadata — body octet length + path/size for
// every skill_file row — (2) validate, (3) load the body and file contents and
// validate the bytes actually read. A bundle over a cap therefore never has its
// text loaded, and a change made between (2) and (3) is caught by the second
// validation instead of slipping a file past the cap.
func (h *Handler) cloneSharedAgentSkill(
	ctx context.Context, r *http.Request, tx pgx.Tx, qtx *db.Queries,
	source db.GetSkillCopyableThroughAgentShareRow,
	workspaceID, creatorID pgtype.UUID,
) (pgtype.UUID, error) {
	sizeRows, err := qtx.ListSharedSkillCopyFileSizes(ctx, source.ID)
	if err != nil {
		return pgtype.UUID{}, err
	}
	sizes := make([]sharedSkillCopyFileSize, len(sizeRows))
	for i, row := range sizeRows {
		sizes[i] = sharedSkillCopyFileSize{path: row.Path, size: row.Size}
	}
	if err := validateSharedSkillCopyLimits(source.ContentBytes, sizes); err != nil {
		return pgtype.UUID{}, err
	}

	if sharedSkillCopyAfterPreflight != nil {
		sharedSkillCopyAfterPreflight(ctx, source.ID)
	}

	content, err := sharedSkillCopyReadContent(ctx, qtx, source.ID)
	if err != nil {
		return pgtype.UUID{}, err
	}
	files, err := qtx.ListSkillFiles(ctx, source.ID)
	if err != nil {
		return pgtype.UUID{}, err
	}

	// Recheck against what was actually read: the metadata pass and this read
	// are separate READ COMMITTED statements, so the publisher may have added
	// or enlarged a file in between.
	actual := make([]sharedSkillCopyFileSize, len(files))
	for i, file := range files {
		actual[i] = sharedSkillCopyFileSize{path: file.Path, size: int64(len(file.Content))}
	}
	if err := validateSharedSkillCopyLimits(int64(len(content)), actual); err != nil {
		return pgtype.UUID{}, err
	}

	supporting := make([]CreateSkillFileRequest, 0, len(files))
	for _, file := range files {
		// SKILL.md is the body (skill.Content), not a supporting file.
		if skillpkg.IsReservedContentPath(file.Path) {
			continue
		}
		supporting = append(supporting, CreateSkillFileRequest{Path: file.Path, Content: file.Content})
	}

	origin := map[string]any{
		"type":           agentCopyOriginType,
		"workspace_id":   uuidToString(source.WorkspaceID),
		"workspace_slug": source.SourceWorkspaceSlug,
		"agent_id":       uuidToString(source.SourceAgentID),
		"agent_name":     source.SourceAgentName,
		"skill_id":       uuidToString(source.ID),
		"skill_name":     source.Name,
		"copied_at":      time.Now().UTC().Format(time.RFC3339),
	}
	input := skillCreateInput{
		WorkspaceID: workspaceID,
		CreatorID:   creatorID,
		Name:        source.Name,
		Description: source.Description,
		Content:     content,
		// Only the copy provenance is carried over. Any other keys belong to
		// the source skill's own configuration, which the receiver never saw.
		Config: map[string]any{"origin": origin},
		Files:  supporting,
	}

	created, err := createSkillWithFreeNameInTx(ctx, tx, qtx, input)
	if err != nil {
		return pgtype.UUID{}, err
	}

	slog.Info("agent create: copied shared skill", append(
		logger.RequestAttrs(r),
		"workspace_id", uuidToString(workspaceID),
		"source_workspace_id", uuidToString(source.WorkspaceID),
		"source_agent_id", uuidToString(source.SourceAgentID),
		"source_skill_id", uuidToString(source.ID),
		"skill_id", created.ID,
		"name", created.Name,
		"renamed", created.Name != source.Name,
		"file_count", len(supporting),
	)...)

	return parseUUID(created.ID), nil
}

// createSkillWithFreeNameInTx picks the first free name for the clone and writes
// it with the shared skill-create helper. The unique index on
// (workspace_id, name) stays the final authority: a concurrent create can take
// the name after the probe, so each attempt runs in its own savepoint and a
// unique violation rolls back only that attempt before trying the next suffix.
// Without the savepoint, one lost race would abort the whole agent transaction.
func createSkillWithFreeNameInTx(
	ctx context.Context,
	tx pgx.Tx,
	qtx *db.Queries,
	input skillCreateInput,
) (SkillWithFilesResponse, error) {
	base := input.Name
	for attempt := 1; attempt <= maxImportRenameAttempts; attempt++ {
		candidate := base
		if attempt > 1 {
			candidate = fmt.Sprintf("%s (%d)", base, attempt)
		}
		if _, err := qtx.GetSkillByWorkspaceAndName(ctx, db.GetSkillByWorkspaceAndNameParams{
			WorkspaceID: input.WorkspaceID,
			Name:        candidate,
		}); err == nil {
			continue
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return SkillWithFilesResponse{}, err
		}

		input.Name = candidate
		savepoint, err := tx.Begin(ctx)
		if err != nil {
			return SkillWithFilesResponse{}, err
		}
		created, err := createSkillWithFilesInTx(ctx, qtx.WithTx(savepoint), input)
		if err != nil {
			_ = savepoint.Rollback(ctx)
			if isUniqueViolation(err) {
				continue
			}
			return SkillWithFilesResponse{}, err
		}
		if err := savepoint.Commit(ctx); err != nil {
			return SkillWithFilesResponse{}, err
		}
		return created, nil
	}
	return SkillWithFilesResponse{}, errSharedSkillCopyNameExhausted
}

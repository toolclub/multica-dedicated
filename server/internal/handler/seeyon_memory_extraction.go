package handler

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func claimExtractionRoute(ctx context.Context, q *db.Queries, task *db.AgentTaskQueue, agent db.Agent, rt db.AgentRuntime, workspace string) string {
	if task.OriginatorSource.String != "direct_human" || rt.RuntimeMode != "local" || rt.ProfileID.Valid || !runtimeHasCapability(rt.Metadata, protocol.SeeyonMemoryExtractionCapability) {
		return ""
	}
	if !privateMemoryDestination(task, rt, agent, workspace) {
		if task.IssueID.Valid == task.ChatSessionID.Valid || !agent.OwnerID.Valid || rt.OwnerID != agent.OwnerID || rt.ID != agent.RuntimeID || rt.WorkspaceID != agent.WorkspaceID || uuidToString(agent.WorkspaceID) != workspace {
			return ""
		}
		allowed, err := q.SeeyonCanContributeExperience(ctx, task.ID)
		if err != nil || !allowed {
			return ""
		}
	}
	var m struct {
		Route string `json:"memory_extraction_route"`
	}
	if json.Unmarshal(rt.Metadata, &m) != nil || len(m.Route) != 64 {
		return ""
	}
	return m.Route
}

// A daemon hosts multiple providers. Its binary capability alone cannot prove that
// this runtime has a configured inference endpoint for background extraction.
func extractionRegistrationCapabilities(r *http.Request, profile, provider, available, route string) []string {
	caps := requestClientCapabilities(r)
	_, routeErr := hex.DecodeString(route)
	if len(route) == 64 && routeErr == nil && profile == "" && provider != "" && available == protocol.SeeyonMemoryExtractionCapability {
		return caps
	}
	return slices.DeleteFunc(caps, func(c string) bool {
		return c == protocol.SeeyonMemoryExtractionCapability || c == protocol.SeeyonUploadExtractionCapability || c == protocol.SeeyonUploadArchiveCapability || c == protocol.SeeyonArchiveCoverageCapability || c == protocol.SeeyonArchiveDetailCapability
	})
}

func (h *Handler) pendingSeeyonMemoryExtractions(ctx context.Context, workspace, owner, runtime, daemon, capability string, allowArchive bool) []string {
	if h.SeeyonAgentStore == nil || workspace == "" || owner == "" {
		return nil
	}
	probe, cancel := context.WithTimeout(ctx, heartbeatHasPendingTimeout)
	defer cancel()
	var ids []string
	var err error
	if capability == protocol.SeeyonUploadExtractionCapability {
		ids, err = h.SeeyonAgentStore.UploadExtractionPending(probe, workspace, owner, runtime, daemon, allowArchive)
	} else {
		ids, err = h.SeeyonAgentStore.MemoryExtractionPending(probe, workspace, owner, runtime, daemon)
	}
	if err != nil {
		return nil
	}
	return ids
}

func (h *Handler) memoryExtractionRuntime(w http.ResponseWriter, r *http.Request, capability string) (db.AgentRuntime, string, bool) {
	if _, control := r.Context().Value(ldapControlKey{}).(ldapControlClaims); control || r.Header.Get("X-Actor-Source") == "task_token" {
		writeError(w, 403, "daemon identity required")
		return db.AgentRuntime{}, "", false
	}
	jobID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return db.AgentRuntime{}, "", false
	}
	rt, ok := h.requireDaemonRuntimeAccess(w, r, chi.URLParam(r, "runtimeId"))
	if !ok {
		return rt, "", false
	}
	if h.SeeyonAgentStore == nil || !rt.OwnerID.Valid || rt.RuntimeMode != "local" || rt.DaemonID.String == "" ||
		!requestHasClientCapability(r, capability) || !runtimeHasCapability(rt.Metadata, capability) {
		writeError(w, 404, "background job unavailable")
		return rt, "", false
	}
	return rt, uuidToString(jobID), true
}

func writeMemoryExtractionError(w http.ResponseWriter, err error) {
	var api *plaza.APIError
	if errors.As(err, &api) {
		writeErrorCode(w, api.Status, api.Code, "background job unavailable")
		return
	}
	writeError(w, 500, "background job unavailable")
}

func (h *Handler) ClaimSeeyonMemoryExtraction(w http.ResponseWriter, r *http.Request) {
	h.claimExtraction(w, r, protocol.SeeyonMemoryExtractionCapability)
}

func (h *Handler) ClaimSeeyonUploadExtraction(w http.ResponseWriter, r *http.Request) {
	h.claimExtraction(w, r, protocol.SeeyonUploadExtractionCapability)
}

func (h *Handler) claimExtraction(w http.ResponseWriter, r *http.Request, capability string) {
	rt, id, ok := h.memoryExtractionRuntime(w, r, capability)
	if !ok {
		return
	}
	var command *protocol.MemoryExtractionCommand
	var err error
	if capability == protocol.SeeyonUploadExtractionCapability {
		command, err = h.SeeyonAgentStore.ClaimUploadExtraction(r.Context(), uuidToString(rt.WorkspaceID), uuidToString(rt.OwnerID), uuidToString(rt.ID), rt.DaemonID.String, id, supportsArchiveCoverage(r))
	} else {
		command, err = h.SeeyonAgentStore.ClaimMemoryExtraction(r.Context(), uuidToString(rt.WorkspaceID), uuidToString(rt.OwnerID), uuidToString(rt.ID), rt.DaemonID.String, id)
	}
	if err != nil {
		writeMemoryExtractionError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if command != nil && !requestHasClientCapability(r, protocol.SeeyonArchiveDetailCapability) {
		command.DocumentName = ""
		command.DetailedReview = false
	}
	writeJSON(w, http.StatusOK, command)
}

func (h *Handler) ReportSeeyonMemoryExtraction(w http.ResponseWriter, r *http.Request) {
	h.reportExtraction(w, r, protocol.SeeyonMemoryExtractionCapability)
}

func (h *Handler) ReportSeeyonUploadExtraction(w http.ResponseWriter, r *http.Request) {
	h.reportExtraction(w, r, protocol.SeeyonUploadExtractionCapability)
}

func (h *Handler) reportExtraction(w http.ResponseWriter, r *http.Request, capability string) {
	rt, id, ok := h.memoryExtractionRuntime(w, r, capability)
	if !ok {
		return
	}
	var report protocol.MemoryExtractionReport
	limit := int64(128 << 10)
	allowArchive := capability == protocol.SeeyonUploadExtractionCapability && supportsArchiveCoverage(r) && runtimeHasCapability(rt.Metadata, protocol.SeeyonArchiveCoverageCapability)
	if allowArchive {
		// Includes JSON-escaped source names in the per-member coverage receipt.
		limit = protocol.MaxArchiveReportBytes
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if dec.Decode(&report) != nil || dec.Decode(&struct{}{}) != io.EOF || report.ClaimToken == "" {
		writeError(w, 400, "invalid background job report")
		return
	}
	if report.DocumentReviewed && (!allowArchive || !requestHasClientCapability(r, protocol.SeeyonArchiveDetailCapability) || !runtimeHasCapability(rt.Metadata, protocol.SeeyonArchiveDetailCapability)) {
		writeError(w, 400, "invalid document review receipt")
		return
	}
	var err error
	if capability == protocol.SeeyonUploadExtractionCapability {
		err = h.SeeyonAgentStore.ReportUploadExtraction(r.Context(), uuidToString(rt.WorkspaceID), uuidToString(rt.OwnerID), uuidToString(rt.ID), rt.DaemonID.String, id, report, allowArchive)
	} else {
		err = h.SeeyonAgentStore.ReportMemoryExtraction(r.Context(), uuidToString(rt.WorkspaceID), uuidToString(rt.OwnerID), uuidToString(rt.ID), rt.DaemonID.String, id, report)
	}
	if err != nil {
		writeMemoryExtractionError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func supportsArchiveCoverage(r *http.Request) bool {
	return requestHasClientCapability(r, protocol.SeeyonUploadArchiveCapability) &&
		requestHasClientCapability(r, protocol.SeeyonArchiveCoverageCapability)
}

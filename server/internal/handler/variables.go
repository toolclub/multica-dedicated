// Handlers for personal variables (spec: personal-variable credentials).
// Write-only contract: the API accepts a value on save and returns only the
// hint, status and timestamps — never the stored value. by AI.Coding

package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/util"
)

// SetVariableRequest is the body of PUT /api/me/variables.
type SetVariableRequest struct {
	Name      string  `json:"name"`
	Value     string  `json:"value"`
	ExpiresAt *string `json:"expires_at,omitempty"` // RFC3339, optional
}

// ListMyVariables — GET /api/me/variables
func (h *Handler) ListMyVariables(w http.ResponseWriter, r *http.Request) {
	if !h.requireVariables(w) {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	uid, err := util.ParseUUID(userID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	infos, err := h.Variables.ListVariables(r.Context(), uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list variables")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"variables": infos})
}

// SetMyVariable — PUT /api/me/variables (create or overwrite by name).
func (h *Handler) SetMyVariable(w http.ResponseWriter, r *http.Request) {
	if !h.requireVariables(w) {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	uid, err := util.ParseUUID(userID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	var req SetVariableRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	var expiresAt *time.Time
	if req.ExpiresAt != nil && *req.ExpiresAt != "" {
		t, perr := time.Parse(time.RFC3339, *req.ExpiresAt)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid expires_at, want RFC3339")
			return
		}
		expiresAt = &t
	}
	info, err := h.Variables.SetVariable(r.Context(), uid, req.Name, req.Value, expiresAt, uid)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

// RevokeMyVariable — DELETE /api/me/variables/{name}
func (h *Handler) RevokeMyVariable(w http.ResponseWriter, r *http.Request) {
	if !h.requireVariables(w) {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	uid, err := util.ParseUUID(userID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	name := chi.URLParam(r, "name")
	if name == "" {
		writeError(w, http.StatusBadRequest, "variable name is required")
		return
	}
	if err := h.Variables.RevokeVariable(r.Context(), uid, name); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke variable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

// RevealMyVariable — POST /api/me/variables/{name}/reveal.
//
// The only endpoint that returns a variable's plaintext. It is owner-scoped
// (the row is looked up by the authenticated user), explicit, and audited
// server-side; the value is returned once and never cached by the API.
func (h *Handler) RevealMyVariable(w http.ResponseWriter, r *http.Request) {
	if !h.requireVariables(w) {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	uid, err := util.ParseUUID(userID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	name := chi.URLParam(r, "name")
	if name == "" {
		writeError(w, http.StatusBadRequest, "variable name is required")
		return
	}
	value, err := h.Variables.RevealVariable(r.Context(), uid, name)
	if err != nil {
		// Both "no such variable" and "cannot decrypt" are answered the same
		// way: the caller learns only that there is nothing to reveal.
		writeError(w, http.StatusNotFound, "variable not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name, "value": value})
}

// requireVariables guards against the service not being wired (missing
// encryption key) so the handlers return a clear 503 instead of panicking.
func (h *Handler) requireVariables(w http.ResponseWriter) bool {
	if h.Variables == nil {
		writeError(w, http.StatusServiceUnavailable, "personal variables not configured")
		return false
	}
	return true
}

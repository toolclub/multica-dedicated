// Workspace management endpoints for the credential-sharing confirmation
// policy (Seeyon-only). The values and the only read path live in confirm.go;
// this file owns authorization, validation, persistence and the effective
// value echoed back. by AI.Coding
package sharing

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// credentialPolicyRequest is the body of PUT /api/credential-sharing-policy.
type credentialPolicyRequest struct {
	Mode string `json:"mode"`
}

// credentialPolicyResponse carries the effective mode only — never the rest of
// the workspace settings.
type credentialPolicyResponse struct {
	Mode string `json:"mode"`
}

// GetCredentialSharingPolicy returns the workspace's effective credential
// sharing confirmation mode. Like GetPolicy it is owner/admin-only (the
// workspace middleware synthesizes an owner-role member for instance super
// admins), and a missing or invalid setting reads as "off" — the
// compatibility-first default for already-installed clients.
func (a *API) GetCredentialSharingPolicy(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := a.requireAdmin(w, r)
	if !ok {
		return
	}
	mode := ConfirmationPolicyOff
	if ws, err := a.Q.GetWorkspace(r.Context(), util.MustParseUUID(workspaceID)); err == nil {
		mode = ParseConfirmationPolicy(ws.Settings)
	} else {
		slog.WarnContext(r.Context(), "credential sharing policy: load workspace failed",
			"workspace_id", workspaceID, "error", err)
	}
	writeJSON(w, http.StatusOK, credentialPolicyResponse{Mode: mode})
}

// PutCredentialSharingPolicy validates the mode, merges it into
// workspace.settings through WithConfirmationPolicy and returns the value now
// in effect. Requiring a confirmation does not stop anything already running,
// so unlike PutPolicy there is no destructive preflight: both directions
// apply immediately.
func (a *API) PutCredentialSharingPolicy(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := a.requireAdmin(w, r)
	if !ok {
		return
	}
	var req credentialPolicyRequest
	// A missing, malformed or unknown mode must never be written: an invalid
	// value would silently read back as "off" and hide the caller's mistake.
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil ||
		(req.Mode != ConfirmationPolicyOff && req.Mode != ConfirmationPolicyRequired) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_mode"})
		return
	}
	wsUUID := util.MustParseUUID(workspaceID)
	ws, err := a.Q.GetWorkspace(r.Context(), wsUUID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_load_workspace"})
		return
	}
	merged, err := WithConfirmationPolicy(ws.Settings, req.Mode)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_merge_settings"})
		return
	}
	// UpdateWorkspace leaves the other fields untouched (COALESCE), so sending
	// only the ID and settings changes exactly the one policy key.
	if _, err := a.Q.UpdateWorkspace(r.Context(), db.UpdateWorkspaceParams{
		ID:       wsUUID,
		Settings: merged,
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_update_policy"})
		return
	}
	// Echo the persisted value, not the request body: callers can trust that
	// what they read matches what a later GET observes.
	writeJSON(w, http.StatusOK, credentialPolicyResponse{Mode: ParseConfirmationPolicy(merged)})
}

// 发起人确认：经共享到达的智能体会把发起人的变量值下发到发布方机器，
// 交互入口要先让发起人知道这件事（spec CB-4/CB-5）。本文件只做判定与事实装配，
// 响应与留痕在 handler/seeyon_credential_sharing.go。 by AI.Coding
package sharing

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ConfirmationHeader is the request header an interactive caller sets to
// acknowledge that their variable values will be sent to the publisher's
// machine. Absent means "not confirmed": when the workspace policy requires a
// confirmation the request is refused with a 409 carrying Confirmation.Names so
// the UI can explain and retry.
const ConfirmationHeader = "X-Confirm-Credential-Sharing"

// Workspace policy values for `workspace.settings.credential_sharing_confirmation`
// (spec CB-4). The DEFAULT is off: requiring an acknowledgement would otherwise
// break already-installed CLI/desktop clients that cannot send the header, so
// only a workspace that explicitly opts in gets the 409 (an admin who turns it
// on knowingly accepts that old clients are blocked).
const (
	ConfirmationPolicyOff      = "off"
	ConfirmationPolicyRequired = "required"
)

// ConfirmationPolicyKey is the key inside workspace.settings(JSONB).
const ConfirmationPolicyKey = "credential_sharing_confirmation"

// ParseConfirmationPolicy reads the workspace's credential-sharing confirmation
// policy. Missing, empty or invalid values mean "off" — the compatibility-first
// default (spec CB-4). Like ParsePolicy it is the only place that reads the key;
// callers must not parse the settings JSON themselves.
func ParseConfirmationPolicy(settings json.RawMessage) string {
	if len(settings) == 0 {
		return ConfirmationPolicyOff
	}
	var m map[string]any
	if err := json.Unmarshal(settings, &m); err != nil {
		return ConfirmationPolicyOff
	}
	if v, ok := m[ConfirmationPolicyKey].(string); ok && v == ConfirmationPolicyRequired {
		return ConfirmationPolicyRequired
	}
	return ConfirmationPolicyOff
}

// ConfirmationRequired reports whether the policy asks for an acknowledgement.
func ConfirmationRequired(policy string) bool { return policy == ConfirmationPolicyRequired }

// WithConfirmationPolicy merges the policy into workspace settings, preserving
// the other keys (the same contract as WithPolicy).
func WithConfirmationPolicy(settings json.RawMessage, policy string) (json.RawMessage, error) {
	m := map[string]any{}
	if len(settings) > 0 {
		if err := json.Unmarshal(settings, &m); err != nil {
			return nil, err
		}
	}
	m[ConfirmationPolicyKey] = policy
	return json.Marshal(m)
}

// Confirmation is the answer to "must this invocation be confirmed?", plus the
// variable names that would actually be sent (never their values).
type Confirmation struct {
	Required bool
	Names    []string
}

// ConfirmationFor is the pure rule behind Adapter.CredentialConfirmation.
//
// A confirmation is required when the agent is reached from another workspace
// (share or is_global — in both cases the run happens on the publisher's
// machine) AND the initiator has usable values for names the agent references.
// refs order is preserved so the list is stable across requests.
func ConfirmationFor(callerWorkspaceID, agentWorkspaceID string, refs, initiatorNames []string) Confirmation {
	if callerWorkspaceID == "" || agentWorkspaceID == "" || callerWorkspaceID == agentWorkspaceID {
		return Confirmation{}
	}
	if len(refs) == 0 || len(initiatorNames) == 0 {
		return Confirmation{}
	}
	available := make(map[string]struct{}, len(initiatorNames))
	for _, name := range initiatorNames {
		available[name] = struct{}{}
	}
	names := make([]string, 0, len(refs))
	for _, name := range refs {
		if _, ok := available[name]; ok {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return Confirmation{}
	}
	return Confirmation{Required: true, Names: names}
}

// CredentialConfirmation gathers the facts the confirmation rule needs: the
// workspace policy, the agent's effective references (agent row + bound enabled
// workspace MCP servers, the same surfaces BuildTaskOverlay resolves) and the
// names the caller currently has usable values for. Values are never decrypted
// here — only names are read, so an expired value must be dropped explicitly.
//
// The policy is read first, after the cheap "same workspace" check: with the
// default `off` this returns without touching any reference surface, which is
// what keeps the compatibility default cheap as well as safe.
//
// A read failure is returned to the caller, which fails closed: sending
// someone's credentials without the confirmation this gate exists to obtain is
// worse than refusing the request.
func (a *Adapter) CredentialConfirmation(ctx context.Context, agent db.Agent, callerWorkspaceID string, callerUserID pgtype.UUID) (Confirmation, error) {
	if a == nil || a.Queries == nil || !callerUserID.Valid || !agent.ID.Valid {
		return Confirmation{}, nil
	}
	if callerWorkspaceID == "" || !agent.WorkspaceID.Valid {
		return Confirmation{}, nil
	}
	agentWorkspaceID := util.UUIDToString(agent.WorkspaceID)
	if agentWorkspaceID == callerWorkspaceID {
		return Confirmation{}, nil
	}
	wsUUID, err := util.ParseUUID(callerWorkspaceID)
	if err != nil {
		return Confirmation{}, nil
	}
	ws, err := a.Queries.GetWorkspace(ctx, wsUUID)
	if err != nil {
		return Confirmation{}, fmt.Errorf("load credential sharing confirmation policy: %w", err)
	}
	if !ConfirmationRequired(ParseConfirmationPolicy(ws.Settings)) {
		return Confirmation{}, nil
	}
	settings, err := a.AgentSecrets.Settings(agent)
	if err != nil {
		return Confirmation{}, err
	}
	// Match the exact set of references that dispatch resolves, including bound MCP servers.
	refs, err := (&variables.Service{Queries: a.Queries, AgentSecrets: a.AgentSecrets}).EffectiveRefs(ctx, settings)
	if err != nil {
		return Confirmation{}, err
	}
	if len(refs) == 0 {
		return Confirmation{}, nil
	}

	rows, err := a.Queries.ListActiveUserVariablesByNames(ctx, db.ListActiveUserVariablesByNamesParams{
		UserID: callerUserID,
		Names:  refs,
	})
	if err != nil {
		return Confirmation{}, fmt.Errorf("load initiator variables: %w", err)
	}
	now := time.Now()
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.ExpiresAt.Valid && row.ExpiresAt.Time.Before(now) {
			// An expired value is not dispatched (BuildTaskOverlay treats it as
			// missing), so it must not be announced as "will be sent".
			continue
		}
		names = append(names, row.Name)
	}
	return ConfirmationFor(callerWorkspaceID, agentWorkspaceID, refs, names), nil
}

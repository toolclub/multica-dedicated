package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Dispatch carries only the extension's addition to the existing task payload.
// The host still owns invocation authorization and the LDAP execution lease.
type Dispatch struct {
	ResponseOnly bool
	OperationID  string
	// Verified, bounded operation facts for an explanatory follow-up task.
	OperationSummary string
	FullAccess       bool
	LocalRoot        string
	DaemonID         string
	ProjectID        string
	WorkspaceID      string
}

// ResponseOnlySummary uses the persisted operation and its validated receipt.
// A stopped chat task is not evidence that a completed installation failed.
func ResponseOnlySummary(op Operation) string {
	summary := fmt.Sprintf("Agent Plaza operation %s: kind=%s, state=%s, stage=%s, attempt=%d.", op.ID, op.Kind, op.State, op.Stage, op.Attempt)
	if op.ErrorCode != "" {
		summary += " Error code: " + op.ErrorCode + "."
	}
	if op.AgentID != "" {
		summary += " Registered agent ID: " + op.AgentID + "."
	}
	if op.Kind == "install" && len(op.Receipt) > 0 {
		var receipt Receipt
		if err := json.Unmarshal(op.Receipt, &receipt); err == nil && receipt.OperationID == op.ID {
			summary += fmt.Sprintf(" Validated installation receipt: workspace=%s, compose_version=%s, doctor=%s (%d checks).", receipt.WorkspaceStatus, receipt.ComposeVersion, receipt.Doctor.Status, receipt.Doctor.Checks)
		} else {
			summary += " Receipt exists but could not be summarized; report this evidence gap."
		}
	} else if op.Kind == "install" {
		summary += " No installation receipt is recorded for this operation."
	}
	return summary
}

func SupportsAssembly(provider string) bool {
	switch provider {
	case "codex", "claude", "opencode", "cursor", "pi", "omp", "dsh":
		return true
	}
	return false
}

// AssemblyArgs uses the daemon's existing provider adapters. Codex's explicit
// per-task CLI settings override its platform-dependent default sandbox.
func AssemblyArgs(provider string, current []string) ([]string, error) {
	if !SupportsAssembly(provider) {
		return nil, problem(409, "full_access_provider_unsupported")
	}
	args := append([]string(nil), current...)
	if provider == "codex" {
		args = append(args, "-c", `approval_policy="never"`, "-c", `sandbox_mode="danger-full-access"`)
	}
	return args, nil
}

func (s *Store) ResolveDispatch(ctx context.Context, taskID, sessionID, agentID, runtimeID, daemonID, ownerID, originatorID string) (Dispatch, error) {
	if sessionID != "" {
		d, matched, err := s.resolveConversationDispatch(ctx, taskID, sessionID, agentID, runtimeID, daemonID, originatorID)
		if err != nil || matched {
			return d, err
		}
	}

	b, err := s.Binding(ctx, agentID)
	if err != nil || b == nil {
		return Dispatch{}, err
	}
	if b.RuntimeID != runtimeID || b.DaemonID != daemonID || b.OwnerID != ownerID {
		return Dispatch{}, problem(409, "workspace_binding_changed")
	}
	if strings.TrimSpace(b.LocalRoot) == "" {
		return Dispatch{}, problem(409, "workspace_binding_missing")
	}
	return Dispatch{LocalRoot: b.LocalRoot, DaemonID: b.DaemonID, ProjectID: b.ProjectID, WorkspaceID: b.WorkspaceID}, nil
}

func BindingInstructions(root string) string {
	// JSON quoting keeps whitespace and backticks in user paths unambiguous.
	quoted, _ := json.Marshal(root)
	return fmt.Sprintf("\n\nSeeyon Workspace binding: %s. Read AGENTS.md in this workspace before work, then load the relevant project skills. Ordinary tasks run in this directory. Coordinator tasks retain their coordination environment and must read the bound workspace by its absolute path; do not initialize a replacement workspace.", quoted)
}

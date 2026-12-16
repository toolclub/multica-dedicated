package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type workspaceTarget struct {
	agent        db.Agent
	runtime      db.AgentRuntime
	binding      *Binding
	snapshot     json.RawMessage
	ownedRuntime bool
	unboundKey   string
}

func (s *Service) workspaceTarget(ctx context.Context, actor Actor, agentID string) (workspaceTarget, error) {
	var t workspaceTarget
	p, err := s.fileHost()
	if err != nil {
		return t, err
	}
	return loadWorkspaceTarget(ctx, p.Queries, actor, agentID)
}

func loadWorkspaceTarget(ctx context.Context, q *db.Queries, actor Actor, agentID string) (workspaceTarget, error) {
	var t workspaceTarget
	p := &PlatformHost{Queries: q}
	id, err := parseID(agentID)
	if err != nil {
		return t, err
	}
	a, err := p.Queries.GetAgent(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return t, err
	}
	if err != nil || a.Kind != "user" || a.ArchivedAt.Valid || util.UUIDToString(a.OwnerID) != actor.UserID || util.UUIDToString(a.WorkspaceID) != actor.WorkspaceID {
		return t, problem(404, "agent_not_found")
	}
	if err = p.member(ctx, actor.UserID, actor.WorkspaceID); err != nil {
		return t, err
	}
	t.agent = a
	t.binding, err = installationBinding(ctx, q, agentID)
	if err != nil {
		return t, err
	}
	if a.RuntimeID.Valid {
		t.runtime, err = p.Queries.GetAgentRuntime(ctx, a.RuntimeID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return t, err
		}
		t.ownedRuntime = err == nil && t.runtime.RuntimeMode == "local" && t.runtime.DaemonID.String != "" && util.UUIDToString(t.runtime.WorkspaceID) == actor.WorkspaceID && util.UUIDToString(t.runtime.OwnerID) == actor.UserID
	}
	if !t.ownedRuntime {
		return t, nil
	}
	l, err := p.Queries.SeeyonAgentWorkspaceLink(ctx, db.SeeyonAgentWorkspaceLinkParams{AgentID: agentID, WorkspaceID: actor.WorkspaceID, OwnerID: actor.UserID})
	if errors.Is(err, pgx.ErrNoRows) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	if l.RuntimeID != util.UUIDToString(t.runtime.ID) || l.DaemonID != t.runtime.DaemonID.String {
		return t, nil
	}
	if l.Generation != "" {
		t.unboundKey = Digest([]byte(l.Generation))
	}
	if t.binding == nil && l.LocalRoot != "" && l.Generation != "" && allowedConfinedRoot(a.ConfinedWorkdir.String, l.LocalRoot) {
		t.binding = &Binding{Generation: l.Generation, AgentID: agentID, OwnerID: l.OwnerID, WorkspaceID: l.WorkspaceID, LocalRoot: l.LocalRoot, RuntimeID: l.RuntimeID, DaemonID: l.DaemonID}
	}
	if t.binding != nil && t.binding.Generation == l.Generation && t.binding.LocalRoot == l.LocalRoot && t.binding.OwnerID == actor.UserID && t.binding.WorkspaceID == actor.WorkspaceID && t.binding.RuntimeID == l.RuntimeID && t.binding.DaemonID == l.DaemonID {
		t.snapshot = l.Snapshot
	}
	return t, nil
}

// Keep a generation after unlink so delayed edits from a previously empty form
// cannot restore a directory that the owner deliberately removed.
func (t workspaceTarget) editKey() string {
	if t.binding == nil {
		return t.unboundKey
	}
	return workspaceBindingKey(t.binding)
}

func (s *Service) writeWorkspaceOptions(w http.ResponseWriter, r *http.Request, a Actor, id string) {
	id = canonicalMemoryID(id)
	t, err := s.workspaceTarget(r.Context(), a, id)
	if err != nil {
		failHTTP(w, err)
		return
	}
	source, root, reason := "none", "", "workspace_binding_missing"
	rt := t.runtime
	supported := false
	canBind := t.ownedRuntime
	if !canBind {
		reason = "runtime_binding_required"
	}
	if b := t.binding; b != nil {
		source = "installation"
		if b.Generation != "" {
			source = "manual"
		} else {
			canBind = false
		}
		if !t.ownedRuntime || b.RuntimeID != util.UUIDToString(rt.ID) || b.DaemonID != rt.DaemonID.String || b.OwnerID != a.UserID || b.WorkspaceID != a.WorkspaceID {
			reason = "workspace_binding_changed"
		} else {
			root = b.LocalRoot
			switch {
			case !workspaceFileSupported(rt):
				reason = "runtime_upgrade_required"
			case rt.Status != "online" || !rt.LastSeenAt.Valid || time.Since(rt.LastSeenAt.Time) > 5*time.Minute:
				reason = "runtime_offline"
			default:
				supported = true
				reason = ""
			}
		}
	}
	paths := []map[string]string{}
	if root != "" {
		paths = append(paths, map[string]string{"path": "AGENTS.md", "label": "AGENTS.md"})
	}
	suggested := ""
	if source == "none" && canBind {
		var config struct {
			Workdir string `json:"workdir"`
		}
		_ = json.Unmarshal(t.agent.RuntimeConfig, &config)
		suggested = t.agent.ConfinedWorkdir.String
		if suggested == "" {
			suggested = config.Workdir
		}
		if !validWorkspaceLinkRoot(suggested) {
			suggested = ""
		}
	}
	respond(w, 200, map[string]any{"binding_key": t.editKey(), "suggested_root": suggested, "agent_id": id, "binding_source": source, "can_bind": canBind, "runtime_id": util.UUIDToString(t.agent.RuntimeID), "local_root": root, "supported": supported, "reason": reason, "paths": paths, "snapshot": t.snapshot, "import_supported": supported && workspaceMemoryImportSupported(rt)})
}

type workspaceLinkInput struct {
	AgentID            string  `json:"agent_id"`
	RuntimeID          string  `json:"runtime_id"`
	LocalRoot          string  `json:"local_root"`
	ExpectedBindingKey string  `json:"expected_binding_key"`
	ExpectedRoot       *string `json:"expected_root"`
}

func allowedConfinedRoot(confined, root string) bool {
	// A textual descendant may traverse a symlink outside the jail. Only the
	// exact configured root can be independently validated without a daemon probe.
	return confined == "" || confined == root
}

func validWorkspaceLinkRoot(root string) bool {
	if root == "" {
		return true
	}
	if len(root) > 1024 || strings.TrimSpace(root) != root || strings.IndexFunc(root, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) != -1 {
		return false
	}
	normalized := root
	if len(root) > 2 && root[1] == ':' && (root[0] >= 'A' && root[0] <= 'Z' || root[0] >= 'a' && root[0] <= 'z') {
		normalized = strings.ReplaceAll(root[2:], "\\", "/")
	}
	return strings.HasPrefix(normalized, "/") && normalized != "/" && path.Clean(normalized) == normalized
}

func (s *Service) setWorkspaceLink(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var in workspaceLinkInput
	if !decode(w, r, &in) {
		return
	}
	if !validID(in.AgentID) || !validID(in.RuntimeID) || in.ExpectedRoot == nil || !validWorkspaceLinkRoot(in.LocalRoot) {
		failHTTP(w, problem(400, "invalid_workspace_root"))
		return
	}
	in.AgentID = canonicalMemoryID(in.AgentID)
	in.RuntimeID = canonicalMemoryID(in.RuntimeID)
	p, err := s.fileHost()
	if err != nil {
		failHTTP(w, err)
		return
	}
	ctx := r.Context()
	tx, err := p.Store.Pool.Begin(ctx)
	if err != nil {
		failHTTP(w, err)
		return
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	_, err = q.SeeyonLockAgentForWorkspaceLink(ctx, db.SeeyonLockAgentForWorkspaceLinkParams{AgentID: in.AgentID, OwnerID: a.UserID, WorkspaceID: a.WorkspaceID})
	if err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	t, err := loadWorkspaceTarget(ctx, q, a, in.AgentID)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if !t.ownedRuntime || util.UUIDToString(t.runtime.ID) != in.RuntimeID {
		failHTTP(w, problem(409, "runtime_binding_required"))
		return
	}
	old := ""
	if t.binding != nil {
		if t.binding.Generation == "" {
			failHTTP(w, problem(409, "workspace_installation_managed"))
			return
		}
		old = t.binding.LocalRoot
	}
	if in.LocalRoot != "" && !allowedConfinedRoot(t.agent.ConfinedWorkdir.String, in.LocalRoot) {
		failHTTP(w, problem(409, "workspace_confined_directory_required"))
		return
	}
	if old != in.LocalRoot && (old != *in.ExpectedRoot || in.ExpectedBindingKey != t.editKey()) {
		failHTTP(w, problem(409, "workspace_binding_changed"))
		return
	}
	if old != in.LocalRoot {
		err = q.SeeyonSetAgentWorkspaceLink(ctx, db.SeeyonSetAgentWorkspaceLinkParams{AgentID: in.AgentID, OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, RuntimeID: in.RuntimeID, DaemonID: t.runtime.DaemonID.String, LocalRoot: in.LocalRoot, Generation: NewID()})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		failHTTP(w, err)
		return
	}
	s.writeWorkspaceOptions(w, r, a, in.AgentID)
}

func workspaceBindingKey(b *Binding) string {
	if b == nil {
		return ""
	}
	identity, _ := json.Marshal([]string{b.Generation, b.AgentID, b.WorkspaceID, b.RuntimeID, b.DaemonID, b.LocalRoot})
	return Digest(identity)
}

// The caller holds the agent row lock and has already checked the request epoch.
// Every lookup here must use the transaction's connection.
func validateLockedWorkspaceTarget(ctx context.Context, q *db.Queries, row db.SeeyonWorkspaceFileOperation, data workspaceFileData) error {
	actor := Actor{UserID: row.OwnerID, WorkspaceID: row.WorkspaceID, Human: true}
	t, err := loadWorkspaceTarget(ctx, q, actor, row.AgentID)
	if err != nil {
		return err
	}
	b, rt, err := t.authorizedBinding(actor, false)
	if err != nil {
		return err
	}
	if b.Generation != data.BindingGeneration || b.LocalRoot != data.Root || b.RuntimeID != row.RuntimeID || b.DaemonID != row.DaemonID || !workspaceFileSupported(rt) || data.Input.Action == "import_memory" && !workspaceMemoryImportSupported(rt) {
		return problem(409, "workspace_binding_changed")
	}
	return nil
}

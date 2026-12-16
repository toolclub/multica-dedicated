package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type boundWorkdir struct {
	Revision  string `json:"revision,omitempty"`
	Path      string `json:"path"`
	RuntimeID string `json:"runtime_id"`
	DaemonID  string `json:"daemon_id"`
	OwnerID   string `json:"owner_id"`
}

func decodeBoundWorkdir(raw []byte) (boundWorkdir, bool) {
	var b boundWorkdir
	ok := json.Unmarshal(raw, &b) == nil && b.Path != "" && validWorkspaceLinkRoot(b.Path) &&
		b.DaemonID != "" && validID(b.RuntimeID) && validID(b.OwnerID)
	return b, ok
}

func canBindWorkdirRuntime(a db.Agent, rt db.AgentRuntime) bool {
	return a.RuntimeID.Valid && rt.ID == a.RuntimeID && rt.RuntimeMode == "local" &&
		rt.WorkspaceID == a.WorkspaceID && rt.OwnerID == a.OwnerID && strings.TrimSpace(rt.DaemonID.String) != ""
}

func (b boundWorkdir) matches(a db.Agent, rt db.AgentRuntime) bool {
	return canBindWorkdirRuntime(a, rt) && b.RuntimeID == util.UUIDToString(rt.ID) &&
		b.DaemonID == rt.DaemonID.String && b.OwnerID == util.UUIDToString(a.OwnerID)
}

// ResolveBoundWorkdir is called only when the ordinary run has no project directory.
func ResolveBoundWorkdir(a db.Agent, rt db.AgentRuntime) (string, error) {
	if len(a.BoundWorkdir) == 0 {
		return "", nil
	}
	if strings.TrimSpace(a.ConfinedWorkdir.String) != "" {
		return "", problem(http.StatusConflict, "bound_workdir_confined")
	}
	b, ok := decodeBoundWorkdir(a.BoundWorkdir)
	if !ok || !b.matches(a, rt) {
		return "", problem(http.StatusConflict, "bound_workdir_changed")
	}
	return b.Path, nil
}

type boundWorkdirOptions struct {
	CanManage   bool      `json:"can_manage"`
	SharedPaths *[]string `json:"shared_paths,omitempty"`
	Revision    string    `json:"revision"`
	Path        string    `json:"path"`
	RuntimeID   string    `json:"runtime_id"`
	Configured  bool      `json:"configured"`
	Stale       bool      `json:"stale"`
	CanBind     bool      `json:"can_bind"`
	Reason      string    `json:"reason"`
}

func workdirOptions(ctx context.Context, q *db.Queries, a db.Agent, actor Actor) (boundWorkdirOptions, db.AgentRuntime, error) {
	opt := boundWorkdirOptions{RuntimeID: util.UUIDToString(a.RuntimeID), Configured: len(a.BoundWorkdir) != 0}
	var rt db.AgentRuntime
	access, err := maintenanceAccess(ctx, q, actor, util.UUIDToString(a.ID), false)
	if err != nil {
		return opt, rt, err
	}
	opt.CanManage = access.CanManage.Bool
	if a.RuntimeID.Valid {
		var err error
		rt, err = q.GetAgentRuntime(ctx, a.RuntimeID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return opt, rt, err
		}
	}
	if opt.Configured {
		b, ok := decodeBoundWorkdir(a.BoundWorkdir)
		opt.Revision = b.Revision
		if opt.Revision == "" {
			// Existing bindings predate explicit revision tokens.
			opt.Revision = Digest(a.BoundWorkdir)
		}
		if ok && b.OwnerID == util.UUIDToString(a.OwnerID) {
			opt.Path = b.Path
		}
		opt.Stale = !ok || !b.matches(a, rt)
	}
	installation, err := installationBinding(ctx, q, util.UUIDToString(a.ID))
	if err != nil {
		return opt, rt, err
	}
	switch {
	case installation != nil:
		opt.Reason = "bound_workdir_installation_managed"
	case strings.TrimSpace(a.ConfinedWorkdir.String) != "":
		opt.Reason = "bound_workdir_confined"
	case !canBindWorkdirRuntime(a, rt):
		opt.Reason = "bound_workdir_runtime_required"
	default:
		opt.CanBind = opt.CanManage
		if opt.CanManage && rt.Visibility != "public" && !actor.WorkspaceAdmin && access.OwnerID != actor.UserID {
			paths, e := q.SeeyonSharedWorkdirs(ctx, db.SeeyonSharedWorkdirsParams{WorkspaceID: a.WorkspaceID, OwnerID: rt.OwnerID, Daemon: rt.DaemonID.String})
			if e != nil {
				return opt, rt, e
			}
			if paths == nil {
				paths = []string{}
			}
			opt.SharedPaths = &paths
		}
	}
	return opt, rt, nil
}

func (s *Service) registerBoundWorkdirRoutes(r chi.Router) {
	r.Get("/bound-workdir", s.readBoundWorkdir)
	r.Put("/bound-workdir", s.writeBoundWorkdir)
}

func (s *Service) workdirAgent(w http.ResponseWriter, r *http.Request, agentID string) (*PlatformHost, Actor, db.Agent, bool) {
	actor, ok := s.maintenanceActor(w, r)
	if !ok {
		return nil, actor, db.Agent{}, false
	}
	p, err := s.fileHost()
	if err != nil {
		failHTTP(w, err)
		return nil, actor, db.Agent{}, false
	}
	id, err := parseID(agentID)
	if err != nil {
		failHTTP(w, problem(http.StatusBadRequest, "invalid_id"))
		return nil, actor, db.Agent{}, false
	}
	ctx := r.Context()
	a, err := p.Queries.GetAgent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (a.Kind != "user" || a.ArchivedAt.Valid || util.UUIDToString(a.WorkspaceID) != actor.WorkspaceID)) {
		err = problem(http.StatusNotFound, "agent_not_found")
	}
	if err != nil {
		failHTTP(w, err)
		return nil, actor, db.Agent{}, false
	}
	return p, actor, a, true
}

func (s *Service) readBoundWorkdir(w http.ResponseWriter, r *http.Request) {
	p, actor, a, ok := s.workdirAgent(w, r, r.URL.Query().Get("agent_id"))
	if !ok {
		return
	}
	opt, _, err := workdirOptions(r.Context(), p.Queries, a, actor)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, http.StatusOK, opt)
}

func (s *Service) writeBoundWorkdir(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ExpectedRevision *string `json:"expected_revision"`
		AgentID          string  `json:"agent_id"`
		RuntimeID        string  `json:"runtime_id"`
		Path             *string `json:"path"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if !decode(w, r, &in) {
		return
	}
	if in.Path == nil || !validWorkspaceLinkRoot(*in.Path) {
		failHTTP(w, problem(http.StatusBadRequest, "invalid_workspace_root"))
		return
	}
	p, actor, a, ok := s.workdirAgent(w, r, in.AgentID)
	if !ok {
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
	if _, err = q.SeeyonLockAgentForWorkspaceLink(ctx, db.SeeyonLockAgentForWorkspaceLinkParams{AgentID: in.AgentID, OwnerID: util.UUIDToString(a.OwnerID), WorkspaceID: actor.WorkspaceID}); err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	a, err = q.GetAgent(ctx, a.ID)
	if err != nil {
		failHTTP(w, err)
		return
	}
	opt, rt, err := workdirOptions(ctx, q, a, actor)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if !opt.CanManage {
		failHTTP(w, problem(403, "agent_maintenance_read_only"))
		return
	}
	if in.ExpectedRevision == nil || *in.ExpectedRevision != opt.Revision || in.RuntimeID != opt.RuntimeID {
		failHTTP(w, problem(http.StatusConflict, "bound_workdir_changed"))
		return
	}
	opt.Revision = ""
	var stored []byte
	if *in.Path != "" {
		if !opt.CanBind {
			failHTTP(w, problem(http.StatusConflict, opt.Reason))
			return
		}
		if opt.SharedPaths != nil && !slices.Contains(*opt.SharedPaths, *in.Path) {
			failHTTP(w, problem(403, "bound_workdir_unshared_path"))
			return
		}
		opt.Revision = NewID()
		stored, _ = json.Marshal(boundWorkdir{Revision: opt.Revision, Path: *in.Path, RuntimeID: opt.RuntimeID, DaemonID: rt.DaemonID.String, OwnerID: util.UUIDToString(a.OwnerID)})
	}
	if _, err = q.SeeyonSetAgentBoundWorkdir(ctx, db.SeeyonSetAgentBoundWorkdirParams{BoundWorkdir: stored, AgentID: a.ID, WorkspaceID: a.WorkspaceID, OwnerID: a.OwnerID}); err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		failHTTP(w, err)
		return
	}
	opt.Path, opt.Configured, opt.Stale = *in.Path, stored != nil, false
	respond(w, http.StatusOK, opt)
}

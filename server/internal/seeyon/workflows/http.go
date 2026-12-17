package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type Beginner interface {
	Begin(context.Context) (pgx.Tx, error)
}
type ReferenceChangePublisher func(context.Context, pgtype.UUID, []pgtype.UUID)

type API struct {
	Q       *db.Queries
	TX      Beginner
	Publish ReferenceChangePublisher
}
type Failure struct {
	Status    int
	ErrorCode string
	Problems  []Problem
}

func (e *Failure) Error() string        { return e.ErrorCode }
func Fail(status int, msg string) error { return &Failure{Status: status, ErrorCode: msg} }
func HandleFailure(w http.ResponseWriter, err error) bool {
	var failure *Failure
	if !errors.As(err, &failure) {
		return false
	}
	WriteError(w, err)
	return true
}
func HandleError(w http.ResponseWriter, err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && knownAttachmentConstraint(pgErr.ConstraintName) {
		WriteError(w, err)
		return true
	}
	var f *Failure
	if errors.As(err, &f) {
		WriteError(w, err)
		return true
	}
	return false
}
func WriteError(w http.ResponseWriter, err error) {
	var f *Failure
	if errors.As(err, &f) {

		write(w, f.Status, map[string]any{"error": FailureMessage(f.ErrorCode), "code": f.ErrorCode, "problems": f.Problems})
		return
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" && knownAttachmentConstraint(pe.ConstraintName) {
		write(w, 409, map[string]string{"error": "This reference is already attached.", "code": "workflow_already_attached"})
		return
	}
	slog.Error("workflow storage operation failed", "error", err)
	write(w, 500, map[string]string{"error": "Could not save the workflow. Retry later.", "code": "workflow_storage_error"})
}
func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func uid(s string) pgtype.UUID {
	v, err := util.ParseUUID(s)
	if err != nil {
		return pgtype.UUID{}
	}
	return v
}
func str(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return util.UUIDToString(id)
}
func Register(r chi.Router, q *db.Queries, tx Beginner, publish ReferenceChangePublisher) {
	a := &API{Q: q, TX: tx, Publish: publish}
	r.Route("/api/seeyon/workflows", func(r chi.Router) {
		r.Post("/issue-facts", a.IssueFacts)
		r.Post("/node-status-contexts", a.NodeStatusContexts)
		r.Get("/library", a.Library)
		r.Get("/completion-proposal", a.CompletionProposal)
		r.Get("/config", a.Config)
		r.Patch("/config", a.Config)
		for _, kind := range []string{"templates", "references"} {
			r.Route("/"+kind, func(r chi.Router) {
				r.Get("/", a.Documents)
				r.Post("/", a.Documents)
				r.Route("/{workflowID}", func(r chi.Router) {
					r.Get("/", a.Document)
					r.Patch("/", a.Document)
					r.Delete("/", a.Document)
					for _, op := range []string{"publish", "unpublish", "restore", "apply", "bind", "detach"} {
						r.Post("/"+op, a.Document)
					}
					r.Get("/revisions", a.Document)
					r.Get("/panel-chat", a.PanelChat)
				})
			})
		}
	})
}
func scope(r *http.Request) (pgtype.UUID, pgtype.UUID) {
	return uid(middleware.WorkspaceIDFromContext(r.Context())), uid(r.Header.Get("X-User-ID"))
}
func machine(r *http.Request) bool { return r.Header.Get("X-Actor-Source") != "" }
func (a *API) Config(w http.ResponseWriter, r *http.Request) {
	ws, _ := scope(r)
	if r.Method == "PATCH" {
		m, ok := middleware.MemberFromContext(r.Context())
		if machine(r) || !ok || !workspaceAdministrator(m) {
			WriteError(w, Fail(403, "workspace_admin_required"))
			return
		}
		var b struct {
			Enabled bool `json:"enabled"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&b) != nil {
			WriteError(w, Fail(400, "invalid_body"))
			return
		}
		if err := a.Q.SeeyonSetWorkflowEnabled(r.Context(), db.SeeyonSetWorkflowEnabledParams{WorkspaceID: ws, Enabled: b.Enabled}); err != nil {
			WriteError(w, err)
			return
		}
	}
	enabled, err := a.Q.SeeyonWorkflowEnabled(r.Context(), ws)
	if err != nil {
		WriteError(w, err)
		return
	}
	write(w, 200, map[string]bool{"enabled": enabled, "supports_standalone_issue": true, "supports_status_intent": true, "supports_node_only_rework": true, "supports_workflow_library": true, "supports_workflow_decisions": true})
}
func enabled(ctx context.Context, q *db.Queries, ws pgtype.UUID) error {
	v, e := q.SeeyonWorkflowEnabled(ctx, ws)
	if e != nil {
		return e
	}
	if !v {
		return Fail(403, "workflow_disabled")
	}
	return nil
}
func kind(r *http.Request) string {
	if strings.Contains(r.URL.Path, "/templates") {
		return "template"
	}
	return "reference"
}
func response(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument) (map[string]any, error) {
	b, _ := json.Marshal(d)
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	g, e := DecodeGraph(d.Graph)
	if e != nil {
		return nil, e
	}
	g, e = projectManagedIssueLinks(ctx, q, d, g)
	if e != nil {
		return nil, e
	}
	v["graph"] = g
	v["active_graph"] = nil
	v["active_name"] = nil
	if d.ActiveRevision.Valid {
		rev, e := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
		if e != nil {
			return nil, e
		}
		ag, e := DecodeGraph(rev.Graph)
		if e != nil {
			return nil, e
		}
		ag, e = projectManagedIssueLinks(ctx, q, d, ag)
		if e != nil {
			return nil, e
		}
		v["active_graph"] = ag
		v["active_name"] = rev.Name
		v["active_plan_hash"] = SemanticPlanHash(d.ProjectID, ag)
		facts, err := IssueFacts(ctx, q, d.WorkspaceID, ag)
		if err != nil {
			return nil, err
		}
		v["issue_facts"] = facts
		if d.Kind == "reference" && d.ChatSessionID.Valid && d.Name == rev.Name && reflect.DeepEqual(g, ag) {
			ready, err := q.SeeyonWorkflowProposalReady(ctx, db.SeeyonWorkflowProposalReadyParams{ChatSessionID: d.ChatSessionID, DocumentID: d.ID, PlanHash: pgtype.Text{String: SemanticPlanHash(d.ProjectID, ag), Valid: true}})
			if err != nil {
				return nil, err
			}
			v["proposal_ready"] = ready
		}
	}
	return v, nil
}
func (a *API) allowed(ctx context.Context, q *db.Queries, r *http.Request, d db.SeeyonWorkflowDocument) bool {
	_, user := scope(r)
	if checkMemberReference(ctx, q, d, user) != nil {
		return false
	}
	if machine(r) {
		if r.Header.Get("X-Actor-Source") != "task_token" {
			return false
		}
		if d.Kind == "template" {
			// Ordinary chats operate on the member's own templates. A template
			// panel delegates the member's edit of the selected shared draft.
			switch {
			case r.Method == http.MethodGet, r.Method == http.MethodPatch, r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/publish"):
				creator, err := mikaCreator(ctx, q, r, d.WorkspaceID)
				if err != nil {
					return false
				}
				if creator.PanelTemplateID.Valid {
					return creator.PanelTemplateID == d.ID && !d.DeletedAt.Valid
				}
				return creator.UserID == d.OwnerID
			}
			return false
		}
		return d.Kind == "reference" && taskMayUse(ctx, q, uid(r.Header.Get("X-Task-ID")), d)
	}
	if d.Kind == "template" {
		return true
	}
	if d.IssueID.Valid {
		issue, e := q.GetIssue(ctx, d.IssueID)
		return e == nil && issue.WorkspaceID == d.WorkspaceID
	}
	if d.OwnerID == user {
		return true
	}
	if r.Method != http.MethodGet {
		return false
	}
	execution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: d.WorkspaceID, DocumentID: d.ID})
	if err == nil {
		if execution.ConfirmedBy == user {
			return true
		}
		if member, ok := middleware.MemberFromContext(ctx); ok && workspaceAdministrator(member) {
			return true
		}
	}
	return false
}

// Document visibility and active task context determine collaboration rights;
// a child discussion does not need to impersonate the parent coordinator.
func taskMayEditReference(ctx context.Context, q *db.Queries, taskID pgtype.UUID, d db.SeeyonWorkflowDocument) bool {
	return taskMayCoordinateExecution(ctx, q, taskID, d)
}
func checkBinding(ctx context.Context, q *db.Queries, ws, user, chat, issue pgtype.UUID) error {
	if chat.Valid {
		if _, err := q.SeeyonLockWorkflowChat(ctx, db.SeeyonLockWorkflowChatParams{ID: chat, WorkspaceID: ws, CreatorID: user}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return Fail(404, "chat_not_found")
			}
			return err
		}
	}
	if issue.Valid {
		if _, err := q.SeeyonLockWorkflowIssue(ctx, db.SeeyonLockWorkflowIssueParams{ID: issue, WorkspaceID: ws}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return Fail(404, "issue_not_found")
			}
			return err
		}
	}
	return nil
}

func (a *API) Documents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ws, user := scope(r)
	k := kind(r)
	if r.Method == "GET" {
		if k == "template" && r.URL.Query().Get("published") == "true" {
			if machine(r) {
				if r.Header.Get("X-Actor-Source") != "task_token" {
					WriteError(w, Fail(403, "workflow_task_context_required"))
					return
				}
				if _, err := mikaCreator(ctx, a.Q, r, ws); err != nil {
					WriteError(w, err)
					return
				}
			}
			choices, err := a.Q.SeeyonPublishedTemplateChoices(ctx, ws)
			if err != nil {
				WriteError(w, err)
				return
			}
			write(w, http.StatusOK, choices)
			return
		}
		var docs []db.SeeyonWorkflowDocument
		var e error
		if k == "reference" {
			chat, issue := r.URL.Query().Get("chat_session_id"), r.URL.Query().Get("issue_id")
			if chat != "" && issue == "" && a.servePanelReference(w, r, uid(chat), user, true) {
				return
			}
			if (chat != "" && !uid(chat).Valid) || (issue != "" && !uid(issue).Valid) {
				WriteError(w, Fail(400, "invalid_binding_id"))
				return
			}
			if r.URL.Query().Get("inherit") == "true" && issue != "" && chat == "" {
				docs, e = a.Q.SeeyonFindWorkflowIssueContext(ctx, db.SeeyonFindWorkflowIssueContextParams{WorkspaceID: ws, IssueID: uid(issue)})
			} else {
				docs, e = a.Q.SeeyonListWorkflowReferences(ctx, db.SeeyonListWorkflowReferencesParams{WorkspaceID: ws, OwnerID: user, ChatSessionID: uid(chat), IssueID: uid(issue), Deleted: r.URL.Query().Get("deleted") == "true"})
			}
		} else {
			docs, e = a.Q.SeeyonListWorkflows(ctx, db.SeeyonListWorkflowsParams{WorkspaceID: ws, Kind: k, Deleted: r.URL.Query().Get("deleted") == "true"})
		}

		if e != nil {
			WriteError(w, e)
			return
		}
		out := []map[string]any{}
		for _, d := range docs {
			if !a.allowed(ctx, a.Q, r, d) {
				continue
			}
			chat, issue := r.URL.Query().Get("chat_session_id"), r.URL.Query().Get("issue_id")
			if chat != "" && str(d.ChatSessionID) != chat || issue != "" && str(d.IssueID) != issue && r.URL.Query().Get("inherit") != "true" {
				continue
			}
			if k == "reference" && chat == "" && issue == "" && (d.OwnerID != user || d.ChatSessionID.Valid || d.IssueID.Valid) {
				continue
			}
			v, e := response(ctx, a.Q, d)
			if e != nil {
				WriteError(w, e)
				return
			}
			out = append(out, v)
		}
		write(w, 200, out)
		return
	}
	if machine(r) && r.Header.Get("X-Actor-Source") != "task_token" {
		WriteError(w, Fail(403, "human_required"))
		return
	}
	if err := enabled(ctx, a.Q, ws); err != nil {
		WriteError(w, err)
		return
	}
	var b createDocumentRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&b) != nil {
		WriteError(w, Fail(400, "invalid_body"))
		return
	}
	var creator db.SeeyonWorkflowMikaCreatorRow
	if machine(r) {
		var err error
		creator, err = b.bindMikaDraft(ctx, a.Q, r, ws, k)
		if err != nil {
			WriteError(w, err)
			return
		}
		user = creator.UserID
		if creator.PanelTemplateID.Valid {
			a.servePanelTemplate(w, r, ws, creator.PanelTemplateID)
			return
		}
	}
	if k == "reference" && b.Chat != "" && a.servePanelReference(w, r, uid(b.Chat), user, false) {
		return
	}
	if machine(r) && k == "reference" && b.Chat != "" && b.Project == "" {
		WriteError(w, Fail(422, "workflow_project_required"))
		return
	}
	g := EmptyGraph()
	if b.Graph != nil {
		g = *b.Graph
	}
	tx, err := a.TX.Begin(ctx)
	if err != nil {
		WriteError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	q := a.Q.WithTx(tx)
	if _, err := q.SeeyonWorkflowLockWorkspace(ctx, ws); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = Fail(404, "workspace_not_found")
		}
		WriteError(w, err)
		return
	}
	var sourceRevision pgtype.Int4
	if b.TemplateID != "" {
		d, e := q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{ID: uid(b.TemplateID), WorkspaceID: ws})
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			WriteError(w, e)
			return
		}
		if e != nil || d.Kind != "template" || !d.Published || d.DeletedAt.Valid || !d.ActiveRevision.Valid {
			WriteError(w, Fail(404, "published_template_not_found"))
			return
		}
		revision := d.ActiveRevision.Int32
		if b.TemplateRevision != nil {
			revision = *b.TemplateRevision
		}
		rev, e := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: revision})
		if e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				e = Fail(404, "published_template_not_found")
			}
			WriteError(w, e)
			return
		}
		// A legacy caller may send an edited graph from an unknown revision.
		if b.TemplateRevision != nil || b.Graph == nil {
			sourceRevision = pgtype.Int4{Int32: revision, Valid: true}
		}
		if b.Graph == nil {
			g, e = DecodeGraph(rev.Graph)
			if e != nil {
				WriteError(w, e)
				return
			}
		}
		if b.Name == "" {
			b.Name = rev.Name
		}
		if k == "reference" {
			// Raw template copies require fresh assignee choices. An explicit graph
			// contains the user's edits after loading; preserve those choices.
			for i := range g.Nodes {
				if b.Graph == nil {
					g.Nodes[i].Assignee = nil
				}
				g.Nodes[i].IssueID = ""
			}
		}
	}
	if strings.TrimSpace(b.Name) == "" || len(b.Name) > 200 {
		WriteError(w, Fail(422, "workflow_name_required"))
		return
	}
	if p := Validate(g, false); len(p) > 0 {
		WriteError(w, &Failure{422, "workflow_invalid", p})
		return
	}
	if (b.Chat != "" && !uid(b.Chat).Valid) || (b.Issue != "" && !uid(b.Issue).Valid) {
		WriteError(w, Fail(400, "invalid_binding_id"))
		return
	}
	if k == "template" && b.Project != "" {
		WriteError(w, Fail(422, "workflow_template_project_forbidden"))
		return
	}
	if k == "template" && (b.Chat != "" || b.Issue != "") {
		WriteError(w, Fail(400, "template_cannot_bind"))
		return
	}

	if k == "reference" {
		if err := lockReferenceIssueRows(ctx, q, ws, g, uid(b.Issue), pgtype.UUID{}); err != nil {
			WriteError(w, err)
			return
		}
	}
	if e := checkBinding(ctx, q, ws, user, uid(b.Chat), uid(b.Issue)); e != nil {
		WriteError(w, e)
		return
	}
	if k == "reference" {
		if err := ValidateIssueLinks(ctx, q, ws, uid(b.Issue), g); err != nil {
			WriteError(w, err)
			return
		}
	}
	project := uid(b.Project)
	if b.Project != "" && !project.Valid {
		WriteError(w, Fail(400, "invalid_project_id"))
		return
	}
	locked := false
	if k == "reference" && uid(b.Issue).Valid {
		bound := db.SeeyonWorkflowDocument{WorkspaceID: ws, ProjectID: project}
		if err := bindProject(ctx, q, &bound, uid(b.Issue)); err != nil {
			WriteError(w, err)
			return
		}
		project, locked = bound.ProjectID, bound.ProjectLocked
		if !project.Valid {
			WriteError(w, Fail(422, "workflow_project_required"))
			return
		}
	}
	if err := validateProject(ctx, q, ws, project); err != nil {
		WriteError(w, err)
		return
	}
	if machine(r) {
		g = LayoutIfOverlapping(g)
		receipt, err := b.mikaDraftReceipt(ctx, q, r, ws, project, k, creator, g, sourceRevision)
		if err != nil {
			WriteError(w, err)
			return
		}
		if receipt != nil {
			write(w, 200, receipt)
			return
		}
	}
	raw, _ := json.Marshal(g)
	if e := checkMemberReference(ctx, q, db.SeeyonWorkflowDocument{Kind: k, WorkspaceID: ws, ProjectID: project, IssueID: uid(b.Issue), Graph: raw}, user); e != nil {
		WriteError(w, e)
		return
	}
	var d db.SeeyonWorkflowDocument
	var e error
	if k == "template" && !machine(r) && b.TemplateID == "" && uid(b.PanelDraftKey).Valid {
		d, e = ensurePanelTemplate(ctx, q, ws, user, b.PanelDraftKey, b.Name, raw)
	} else {
		d, e = q.SeeyonCreateWorkflow(ctx, db.SeeyonCreateWorkflowParams{WorkspaceID: ws, Kind: k, OwnerID: user, Name: b.Name, Graph: raw, ChatSessionID: uid(b.Chat), IssueID: uid(b.Issue), SourceTemplateID: uid(b.TemplateID), SourceTemplateRevision: sourceRevision, ProjectID: project, ProjectLocked: locked, ProjectRequired: k == "reference"})
	}
	if e != nil {
		WriteError(w, e)
		return
	}
	v, e := response(ctx, q, d)
	if e != nil {
		WriteError(w, e)
		return
	}
	if e = tx.Commit(ctx); e != nil {
		WriteError(w, e)
		return
	}
	a.publishReferenceChange(ctx, d, pgtype.UUID{})
	write(w, 201, v)
}
func save(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument) (db.SeeyonWorkflowDocument, error) {
	return q.SeeyonUpdateWorkflow(ctx, db.SeeyonUpdateWorkflowParams{ID: d.ID, WorkspaceID: d.WorkspaceID, Name: d.Name, Graph: d.Graph, ActiveRevision: d.ActiveRevision, Published: d.Published, ChatSessionID: d.ChatSessionID, IssueID: d.IssueID, DeletedAt: d.DeletedAt, ProjectID: d.ProjectID, ProjectLocked: d.ProjectLocked})
}
func ValidateAccess(ctx context.Context, q *db.Queries, ws, user pgtype.UUID, g Graph) error {
	return validateAccess(ctx, q, ws, user, g, true)
}

func validateAccess(ctx context.Context, q *db.Queries, ws, user pgtype.UUID, g Graph, requireAssignee bool) error {
	p := validateGraph(g, true, requireAssignee)
	for _, n := range g.Nodes {
		if n.Assignee != nil && n.Assignee.ID != "" {
			id := uid(n.Assignee.ID)
			ok := false
			if id.Valid {
				var e error
				ok, e = q.SeeyonWorkflowAssigneeVisible(ctx, db.SeeyonWorkflowAssigneeVisibleParams{Kind: n.Assignee.Type, WorkspaceID: ws, AssigneeID: id, UserID: user})
				if e != nil {
					return e
				}
			}
			if !ok {
				p = append(p, Problem{NodeID: n.ID, Field: "assignee", Code: "assignee_unavailable", Message: "负责人不存在或无权使用，请重新选择"})
			}
		}
		if n.IssueID != "" {
			i, e := q.GetIssue(ctx, uid(n.IssueID))
			if e != nil && !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
			if e != nil || i.WorkspaceID != ws {
				return Fail(404, "workflow_issue_unavailable")
			}
		}
	}
	if len(p) > 0 {
		return &Failure{422, "workflow_invalid", p}
	}
	return nil
}
func (a *API) Document(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ws, user := scope(r)
	id := uid(chi.URLParam(r, "workflowID"))
	if !id.Valid {
		WriteError(w, Fail(400, "invalid_workflow_id"))
		return
	}
	d, e := a.Q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: id, WorkspaceID: ws})
	if e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			e = Fail(404, "workflow_not_found")
		}
		WriteError(w, e)
		return
	}
	if d.Kind != kind(r) || !a.allowed(ctx, a.Q, r, d) {
		WriteError(w, Fail(404, "workflow_not_found"))
		return
	}
	// Task credentials execute for the human originator, not the runtime owner.
	if r.Header.Get("X-Actor-Source") == "task_token" {
		task, err := a.Q.GetAgentTask(ctx, uid(r.Header.Get("X-Task-ID")))
		if err != nil {
			WriteError(w, err)
			return
		}
		if task.OriginatorUserID.Valid {
			user = task.OriginatorUserID
		} else if task.InitiatorUserID.Valid {
			user = task.InitiatorUserID
		} else if r.Method != "GET" {
			WriteError(w, Fail(403, "workflow_originator_required"))
			return
		}
		ctx = WithOperationActor(ctx, "agent", task.AgentID, task.ID)
	}
	op := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	if r.Method == "GET" {
		if op == "revisions" {
			revs, e := a.Q.SeeyonListWorkflowRevisions(ctx, id)
			if e != nil {
				WriteError(w, e)
				return
			}
			out := []map[string]any{}
			for _, rev := range revs {
				raw, _ := json.Marshal(rev)
				var v map[string]any
				_ = json.Unmarshal(raw, &v)
				g, e := DecodeGraph(rev.Graph)
				if e != nil {
					WriteError(w, e)
					return
				}
				v["graph"] = g
				out = append(out, v)
			}
			write(w, 200, out)
			return
		}
		v, e := response(ctx, a.Q, d)
		if e != nil {
			WriteError(w, e)
			return
		}
		write(w, 200, v)
		return
	}
	if err := enabled(ctx, a.Q, ws); err != nil {
		WriteError(w, err)
		return
	}
	if machine(r) && (r.Method == "DELETE" || op == "detach" || op == "restore") {
		WriteError(w, Fail(403, "human_required"))
		return
	}
	if d.Kind == "reference" && r.Header.Get("X-Actor-Source") == "task_token" && !taskMayEditReference(ctx, a.Q, uid(r.Header.Get("X-Task-ID")), d) {
		WriteError(w, Fail(403, "workflow_task_context_required"))
		return
	}
	var b struct {
		Version int32   `json:"version"`
		Project *string `json:"project_id"`
		Name    *string `json:"name"`
		Graph   *Graph  `json:"graph"`
		Summary string  `json:"summary"`
		Chat    string  `json:"chat_session_id"`
		Issue   string  `json:"issue_id"`
	}
	if r.Method == "DELETE" {
		n, _ := strconv.Atoi(r.URL.Query().Get("version"))
		b.Version = int32(n)
	} else if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&b) != nil {
		WriteError(w, Fail(400, "invalid_body"))
		return
	}
	tx, e := a.TX.Begin(ctx)
	if e != nil {
		WriteError(w, e)
		return
	}
	defer tx.Rollback(ctx)
	q := a.Q.WithTx(tx)
	// seeyon: only new associations need Issue locks before the document lock.
	// Existing associations are serialized by the document version and deletion repair.
	if d.Kind == "reference" {
		graph := EmptyGraph()
		if b.Graph != nil && (r.Method == http.MethodPatch || op == "apply" || op == "publish") {
			current, err := DecodeGraph(d.Graph)
			if err != nil {
				WriteError(w, err)
				return
			}
			graph = newReferenceLinks(current, *b.Graph)
		}
		target := pgtype.UUID{}
		if op == "bind" && uid(b.Issue) != d.IssueID {
			target = uid(b.Issue)
		}
		if err := lockReferenceIssueRows(ctx, q, ws, graph, pgtype.UUID{}, target); err != nil {
			WriteError(w, err)
			return
		}
		if target.Valid {
			if err := checkBinding(ctx, q, ws, user, pgtype.UUID{}, target); err != nil {
				WriteError(w, err)
				return
			}
		}
	}
	d, e = q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{ID: id, WorkspaceID: ws})
	if e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			e = Fail(404, "workflow_not_found")
		}
		WriteError(w, e)
		return
	}
	if !a.allowed(ctx, q, r, d) {
		WriteError(w, Fail(404, "workflow_not_found"))
		return
	}
	if d.Version != b.Version {
		WriteError(w, Fail(409, "workflow_version_conflict"))
		return
	}
	previousParent := d.IssueID
	var proposalForReply string
	if d.DeletedAt.Valid && op != "restore" {
		WriteError(w, Fail(409, "workflow_deleted"))
		return
	}
	if d.Kind == "reference" && (r.Method == "DELETE" || op == "detach") {
		execution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: d.ID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, err)
			return
		}
		if err == nil && execution.State != "completed" {
			WriteError(w, Fail(409, "workflow_managed_reference_bound"))
			return
		}
	}
	switch {
	case r.Method == "PATCH":
		if b.Project != nil {
			project := uid(*b.Project)
			if *b.Project != "" && !project.Valid {
				WriteError(w, Fail(400, "invalid_project_id"))
				return
			}
			if d.ProjectLocked && d.ProjectID != project {
				WriteError(w, Fail(409, "workflow_project_locked"))
				return
			}
			if machine(r) && d.ProjectID != project {
				WriteError(w, Fail(403, "human_required"))
				return
			}
			if err := validateProject(ctx, q, ws, project); err != nil {
				WriteError(w, err)
				return
			}
			if d.ProjectID != project {
				if d.Kind == "template" && project.Valid {
					WriteError(w, Fail(422, "workflow_template_project_forbidden"))
					return
				}
				if _, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: d.ID}); err == nil {
					WriteError(w, Fail(409, "workflow_project_locked"))
					return
				} else if !errors.Is(err, pgx.ErrNoRows) {
					WriteError(w, err)
					return
				}
				d.Published = false
				d.ActiveRevision = pgtype.Int4{}
			}
			d.ProjectID = project
		}
		if b.Name != nil {
			if strings.TrimSpace(*b.Name) == "" || len(*b.Name) > 200 {
				WriteError(w, Fail(422, "workflow_name_required"))
				return
			}
			d.Name = *b.Name
		}
		if b.Graph != nil {
			if p := Validate(*b.Graph, false); len(p) > 0 {
				WriteError(w, &Failure{422, "workflow_invalid", p})
				return
			}
			if d.Kind == "reference" {
				if err := ValidateManagedGraphBindings(ctx, q, ws, d.ID, *b.Graph); err != nil {
					WriteError(w, err)
					return
				}
				if err := ValidateIssueLinks(ctx, q, ws, d.IssueID, *b.Graph); err != nil {
					WriteError(w, err)
					return
				}
			} else if d.Kind == "template" && machine(r) {
				current, err := DecodeGraph(d.Graph)
				if err != nil {
					WriteError(w, err)
					return
				}
				// References copied into a template must not import instance
				// tasks. Keep only links already saved on the same template node.
				links := make(map[string]string, len(current.Nodes))
				for _, node := range current.Nodes {
					links[node.ID] = node.IssueID
				}
				for i, node := range b.Graph.Nodes {
					b.Graph.Nodes[i].IssueID = links[node.ID]
				}
				*b.Graph = LayoutIfOverlapping(*b.Graph)
			}
			d.Graph, _ = json.Marshal(b.Graph)
		}
	case r.Method == "DELETE":
		if machine(r) {
			WriteError(w, Fail(403, "human_required"))
			return
		}
		d.DeletedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
		d.Published = false
	case op == "restore":
		if machine(r) {
			WriteError(w, Fail(403, "human_required"))
			return
		}
		d.DeletedAt = pgtype.Timestamptz{}
	case op == "unpublish":
		if d.Kind != "template" {
			WriteError(w, Fail(400, "template_required"))
			return
		}
		d.Published = false
	case op == "publish" || op == "apply":
		if d.Kind == "reference" && d.ProjectRequired && !d.ProjectID.Valid {
			WriteError(w, Fail(422, "workflow_project_required"))
			return
		}
		if (op == "publish") != (d.Kind == "template") {
			WriteError(w, Fail(400, "invalid_workflow_transition"))
			return
		}
		g, err := DecodeGraph(d.Graph)
		if err != nil {
			WriteError(w, err)
			return
		}
		if err = validateAccess(ctx, q, ws, user, g, d.Kind != "template"); err != nil {
			WriteError(w, err)
			return
		}
		if d.Kind == "reference" {
			if err := ValidateManagedGraphBindings(ctx, q, ws, d.ID, g); err != nil {
				WriteError(w, err)
				return
			}
			if err := ValidateIssueLinks(ctx, q, ws, d.IssueID, g); err != nil {
				WriteError(w, err)
				return
			}
		}
		// seeyon: agent-added nodes must not obscure neighboring nodes.
		g = LayoutIfOverlapping(g)
		d.Graph, err = json.Marshal(g)
		if err != nil {
			WriteError(w, err)
			return
		}
		rev := d.Version + 1
		_, err = q.SeeyonCreateWorkflowRevision(ctx, db.SeeyonCreateWorkflowRevisionParams{DocumentID: d.ID, Revision: rev, Name: d.Name, Graph: d.Graph, Text: Render(str(d.ID), d.Name, rev, g), Summary: b.Summary, CreatedBy: user})
		if err != nil {
			WriteError(w, err)
			return
		}
		d.ActiveRevision = pgtype.Int4{Int32: rev, Valid: true}
		d.Published = d.Kind == "template"
		if d.Kind == "reference" {
			proposalForReply, err = recordAppliedProposal(ctx, q, r, d, g, rev)
			if err != nil {
				WriteError(w, err)
				return
			}
		}
	case op == "bind":
		if d.Kind != "reference" || !uid(b.Issue).Valid {
			WriteError(w, Fail(400, "issue_id_required"))
			return
		}
		target := uid(b.Issue)
		if d.IssueID.Valid && d.IssueID != target {
			WriteError(w, Fail(409, "workflow_already_bound"))
			return
		}
		if e := checkBinding(ctx, q, ws, user, pgtype.UUID{}, target); e != nil {
			WriteError(w, e)
			return
		}
		if machine(r) {
			i, e := q.GetIssue(ctx, target)
			if e != nil || i.CreatorType != "agent" || str(i.CreatorID) != r.Header.Get("X-Agent-ID") || str(i.OriginID) != r.Header.Get("X-Task-ID") {
				WriteError(w, Fail(403, "issue_must_be_created_by_this_agent"))
				return
			}
		}
		g, err := DecodeGraph(d.Graph)
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := ValidateIssueLinks(ctx, q, ws, target, g); err != nil {
			WriteError(w, err)
			return
		}
		if err := bindProject(ctx, q, &d, target); err != nil {
			WriteError(w, err)
			return
		}
		if d.ProjectRequired && !d.ProjectID.Valid {
			WriteError(w, Fail(422, "workflow_project_required"))
			return
		}
		d.IssueID = target
	case op == "detach":
		if machine(r) {
			WriteError(w, Fail(403, "human_required"))
			return
		}
		if b.Chat != "" && str(d.ChatSessionID) == b.Chat {
			d.ChatSessionID = pgtype.UUID{}
		} else if b.Issue != "" && str(d.IssueID) == b.Issue {
			d.IssueID = pgtype.UUID{}
		} else {
			WriteError(w, Fail(400, "binding_required"))
			return
		}
	default:
		WriteError(w, Fail(400, "invalid_workflow_transition"))
		return
	}
	if e := checkMemberReference(ctx, q, d, user); e != nil {
		WriteError(w, e)
		return
	}
	d, e = save(ctx, q, d)
	if e != nil {
		WriteError(w, e)
		return
	}
	if op == "apply" && d.Kind == "reference" {
		if e = QueueAppliedPlanUpdate(WithTaskSelection(ctx, r.Header.Get("X-Task-ID")), q, d); e != nil {
			WriteError(w, e)
			return
		}
	}
	v, e := response(ctx, q, d)
	if e != nil {
		WriteError(w, e)
		return
	}
	if op == "apply" && d.OrchestrationRequired {
		execution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: d.ID})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			v["execution_state"] = "unconfirmed"
		case err != nil:
			WriteError(w, err)
			return
		default:
			v["execution_state"] = execution.State
		}
	}
	if e = tx.Commit(ctx); e != nil {
		WriteError(w, e)
		return
	}
	if proposalForReply != "" {
		v["proposal_for_chat_reply"] = proposalForReply
	}
	a.publishReferenceChange(ctx, d, previousParent)
	write(w, 200, v)
}

func knownAttachmentConstraint(name string) bool {
	return name == "seeyon_workflow_chat_idx" || name == "seeyon_workflow_issue_idx"
}

// projectManagedIssueLinks derives associations without creating draft revisions.
func projectManagedIssueLinks(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, g Graph) (Graph, error) {
	nodes, err := q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: d.WorkspaceID, DocumentID: d.ID})
	if err != nil {
		return g, err
	}
	if len(nodes) == 0 {
		return g, nil
	}
	byID := map[string]db.SeeyonWorkflowNode{}
	for _, n := range nodes {
		byID[n.NodeID] = n
	}
	for i := range g.Nodes {
		if n, ok := byID[g.Nodes[i].ID]; ok {
			g.Nodes[i].IssueID = str(n.IssueID)
		}
	}
	return g, nil
}
func (a *API) IssueFacts(w http.ResponseWriter, r *http.Request) {
	if machine(r) {
		WriteError(w, Fail(403, "human_required"))
		return
	}
	ws, user := scope(r)
	if _, err := a.Q.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{WorkspaceID: ws, UserID: user}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, Fail(404, "workspace_not_found"))
		} else {
			WriteError(w, err)
		}
		return
	}
	var body struct {
		IDs []string `json:"issue_ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil || len(body.IDs) > 200 {
		WriteError(w, Fail(400, "invalid_body"))
		return
	}
	ids := []pgtype.UUID{}
	for _, raw := range body.IDs {
		id := uid(raw)
		if !id.Valid {
			WriteError(w, Fail(400, "invalid_issue_id"))
			return
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		write(w, 200, []db.SeeyonWorkflowIssueFactsRow{})
		return
	}
	facts, err := a.Q.SeeyonWorkflowExecutionFacts(r.Context(), db.SeeyonWorkflowExecutionFactsParams{WorkspaceID: ws, IssueIds: ids})
	if err != nil {
		WriteError(w, err)
		return
	}
	hidden, err := hiddenProjects(r.Context(), a.Q, ws, user)
	if err != nil {
		WriteError(w, err)
		return
	}
	out := []map[string]any{}
	for _, fact := range facts {
		if !hidden.CanSeeProject(fact.ProjectID) {
			continue
		}
		out = append(out, map[string]any{"id": str(fact.ID), "number": fact.Number, "identifier": fact.Identifier, "title": fact.Title, "status": fact.Status, "status_category": fact.Category, "assignee_type": fact.AssigneeType, "assignee_id": fact.AssigneeID, "revision": fact.Revision})
	}
	write(w, 200, out)
}

// FailureMessage keeps errors readable for clients that do not translate codes.
func FailureMessage(code string) string {
	switch code {
	case "workflow_managed_creation_required":
		return "Use workflow execution for planned nodes. For a separately requested ordinary task in chat, use multica issue create --standalone."
	case "workflow_template_name_conflict":
		return "A template with this name already exists. Choose a new name to save another draft."
	case "workflow_inherited_reference":
		return "This issue already inherits a workflow. Use workflow list --issue <issue> --inherit to inspect it."
	case "workflow_rerun_source_changed":
		return "This run belongs to an earlier workflow attempt. Open the workflow to request rework, or retry a run from the current round. Existing history is preserved."
	case "workflow_proposal_not_ready":
		return "The current plan is not ready for chat confirmation. Review and confirm it in the workflow canvas, or ask Mika to show the current plan first."
	case "workflow_resource_busy":
		return "This task is being updated or deleted. Refresh and retry."
	case "workflow_disabled":
		return "Workflow editing is disabled in this workspace."
	case "human_required":
		return "An authorized human must perform this action."
	case "workflow_released_issue_delete_requires_done":
		return "Complete this taken-over task and wait for all its runs to finish before deleting it."
	case "workflow_parent_execution_incomplete":
		return "Complete the workflow before deleting its parent task."
	case "workflow_managed_issue_delete_forbidden":
		return "This task is managed by the workflow. Take it over or change the plan before deleting it."
	case "workflow_stale_round", "workflow_stale_dispatch", "workflow_execution_version_conflict":
		return "This workflow attempt has changed. Read the latest workflow before retrying."
	}
	text := strings.ReplaceAll(code, "_", " ")
	if text == "" {
		return "The workflow action could not be completed."
	}
	return strings.ToUpper(text[:1]) + text[1:] + "."
}

func (a *API) publishReferenceChange(ctx context.Context, d db.SeeyonWorkflowDocument, previous pgtype.UUID) {
	if a.Publish == nil || d.Kind != "reference" {
		return
	}
	ids := []pgtype.UUID{}
	if previous.Valid {
		ids = append(ids, previous)
	}
	if d.IssueID.Valid && d.IssueID != previous {
		ids = append(ids, d.IssueID)
	}
	if len(ids) > 0 {
		publishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		a.Publish(publishCtx, d.WorkspaceID, ids)
	}
}

func lockReferenceIssueRows(ctx context.Context, q *db.Queries, ws pgtype.UUID, g Graph, parent, target pgtype.UUID) error {
	seen := map[pgtype.UUID]bool{}
	if parent.Valid {
		seen[parent] = true
	}
	if target.Valid {
		seen[target] = true
	}
	for _, node := range g.Nodes {
		if id := uid(node.IssueID); id.Valid {
			seen[id] = true
		}
	}
	ids := make([]pgtype.UUID, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return str(ids[i]) < str(ids[j]) })
	for _, id := range ids {
		if _, err := q.SeeyonLockWorkflowIssueForReferenceWrite(ctx, db.SeeyonLockWorkflowIssueForReferenceWriteParams{WorkspaceID: ws, ID: id}); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
				return Fail(409, "workflow_resource_busy")
			}
			if errors.Is(err, pgx.ErrNoRows) {
				return Fail(404, "workflow_issue_unavailable")
			}
			return err
		}
	}
	return nil
}

func newReferenceLinks(current, next Graph) Graph {
	existing := map[string]bool{}
	for _, node := range current.Nodes {
		if node.IssueID != "" {
			existing[node.IssueID] = true
		}
	}
	links := EmptyGraph()
	for _, node := range next.Nodes {
		if node.IssueID != "" && !existing[node.IssueID] {
			links.Nodes = append(links.Nodes, node)
		}
	}
	return links
}

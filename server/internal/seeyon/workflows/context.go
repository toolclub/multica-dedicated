package workflows

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type selectionKey struct{}
type taskSelectionKey struct{}

func WithTaskSelection(ctx context.Context, taskID string) context.Context {
	if taskID == "" {
		return ctx
	}
	return context.WithValue(ctx, taskSelectionKey{}, taskID)
}
func taskMayUse(ctx context.Context, q *db.Queries, taskID pgtype.UUID, d db.SeeyonWorkflowDocument) bool {
	t, e := q.GetAgentTask(ctx, taskID)
	if e != nil || t.WorkspaceID != d.WorkspaceID {
		return false
	}
	if (t.ChatSessionID.Valid && t.ChatSessionID == d.ChatSessionID) || (t.IssueID.Valid && t.IssueID == d.IssueID) {
		return true
	}
	snap, e := q.SeeyonGetWorkflowTaskSnapshot(ctx, taskID)
	return e == nil && snap.DocumentID == d.ID && snap.WorkspaceID == d.WorkspaceID
}

type selection struct {
	ID       string
	Revision int32
	User     string
}

func HasSelection(ctx context.Context) bool {
	s, ok := ctx.Value(selectionKey{}).(selection)
	return ok && s.ID != ""
}

// LockSelectedWorkspace precedes native chat locks when a send can confirm a
// workflow. It shares the workspace deletion fence without changing other chats.
func LockSelectedWorkspace(ctx context.Context, q *db.Queries, ws pgtype.UUID) error {
	if !HasSelection(ctx) {
		return nil
	}
	_, err := q.SeeyonWorkflowLockWorkspace(ctx, ws)
	return err
}
func SelectionUser(ctx context.Context, fallback pgtype.UUID) pgtype.UUID {
	s, ok := ctx.Value(selectionKey{}).(selection)
	if ok && uid(s.User).Valid {
		return uid(s.User)
	}
	return fallback
}
func WithSelection(ctx context.Context, id string, revision int32, user string) context.Context {
	return context.WithValue(ctx, selectionKey{}, selection{id, revision, user})
}

// CreateQuickCreateTask preserves the ordinary enqueue path when no reference
// is selected, and captures selected references in the caller's transaction.
func CreateQuickCreateTask(ctx context.Context, q *db.Queries, runInTx func(context.Context, func(*db.Queries) error) error, params db.CreateQuickCreateTaskParams, ws, user pgtype.UUID) (db.AgentTaskQueue, error) {
	if !HasSelection(ctx) {
		return q.CreateQuickCreateTask(ctx, params)
	}
	var task db.AgentTaskQueue
	err := runInTx(ctx, func(qtx *db.Queries) error {
		var err error
		task, err = qtx.CreateQuickCreateTask(ctx, params)
		if err != nil {
			return err
		}
		return Capture(ctx, qtx, ws, user, pgtype.UUID{}, pgtype.UUID{}, task.ID)
	})
	return task, err
}

// Capture runs inside the caller's existing message/task/issue transaction.
func Capture(ctx context.Context, q *db.Queries, ws, user, chat, issue, task pgtype.UUID) error {
	s, ok := ctx.Value(selectionKey{}).(selection)
	if !ok || s.ID == "" {
		return nil
	}
	if !uid(s.ID).Valid {
		return Fail(400, "invalid_workflow_id")
	}
	featureOff := false
	if err := enabled(ctx, q, ws); err != nil {
		featureOff = true
		var failure *Failure
		if !errors.As(err, &failure) || failure.ErrorCode != "workflow_disabled" {
			return err
		}
		if _, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: uid(s.ID)}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return Fail(403, "workflow_disabled")
			}
			return err
		}
	}
	if _, err := q.SeeyonWorkflowLockWorkspace(ctx, ws); err != nil {
		return err
	}
	d, e := q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{ID: uid(s.ID), WorkspaceID: ws})
	if e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			return Fail(404, "workflow_not_found")
		}
		return e
	}
	if sourceTask, ok := ctx.Value(taskSelectionKey{}).(string); ok && !taskMayUse(ctx, q, uid(sourceTask), d) {
		return Fail(404, "workflow_not_found")
	}
	if sourceTask, ok := ctx.Value(taskSelectionKey{}).(string); ok {
		t, err := q.GetAgentTask(ctx, uid(sourceTask))
		if err != nil {
			return err
		}
		if t.OriginatorUserID.Valid {
			user = t.OriginatorUserID
		} else if t.InitiatorUserID.Valid {
			user = t.InitiatorUserID
		} else {
			return Fail(403, "workflow_originator_required")
		}
	}
	if err := checkMemberReference(ctx, q, d, user); err != nil {
		return err
	}
	if panel, ok := ctx.Value(panelKey{}).(db.SeeyonWorkflowPanelChat); ok {
		_, err := capturePanel(ctx, q, panel, d, chat, task)
		return err
	}
	if d.Kind != "reference" || d.DeletedAt.Valid || (d.OwnerID != user && (chat.Valid || !d.IssueID.Valid)) {
		return Fail(404, "workflow_not_found")
	}
	newBinding := (chat.Valid && d.ChatSessionID != chat) || (issue.Valid && d.IssueID != issue)
	if featureOff && newBinding {
		if chat.Valid {
			return Fail(403, "workflow_disabled")
		}
		if err := allowDisabledParentBinding(ctx, q, d, user, issue); err != nil {
			return err
		}
	}

	if d.ChatSessionID.Valid && chat.Valid && d.ChatSessionID != chat {
		return Fail(409, "workflow_already_bound")
	}
	if d.IssueID.Valid && issue.Valid && d.IssueID != issue {
		return Fail(409, "workflow_already_bound")
	}
	if d.ProjectRequired && !d.ProjectID.Valid {
		return Fail(422, "workflow_project_required")
	}
	if !d.ActiveRevision.Valid || d.ActiveRevision.Int32 != s.Revision {
		return Fail(409, "workflow_revision_conflict")
	}
	rev, e := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: s.Revision})
	if e != nil {
		return e
	}
	g, e := DecodeGraph(d.Graph)
	if e != nil {
		return e
	}
	if featureOff {
		g, e = DecodeGraph(rev.Graph)
		if e != nil {
			return e
		}
	}
	if e = ValidateAccess(ctx, q, ws, user, g); e != nil {
		return e
	}
	parent := d.IssueID
	if issue.Valid {
		parent = issue
	}
	if e = ValidateIssueLinks(ctx, q, ws, parent, g); e != nil {
		return e
	}
	draft, _ := DecodeGraph(d.Graph)
	active, _ := DecodeGraph(rev.Graph)
	if !featureOff && (!reflect.DeepEqual(draft, active) || d.Name != rev.Name) {
		return Fail(409, "workflow_draft_not_applied")
	}
	if err := captureRequirementStart(ctx, q, &d, chat, task); err != nil {
		return err
	}
	if (chat.Valid && d.ChatSessionID != chat) || (issue.Valid && d.IssueID != issue) {
		if chat.Valid {
			d.ChatSessionID = chat
		}
		if issue.Valid {
			if err := bindProject(ctx, q, &d, issue); err != nil {
				return err
			}
			d.IssueID = issue
		}
		if _, e = save(ctx, q, d); e != nil {
			return e
		}
	}
	if task.Valid {
		if _, e = capturePlanSnapshot(ctx, q, task, d, rev); e != nil {
			return e
		}
		if !featureOff {
			if e := captureConversationConfirmation(ctx, q, d, user, chat, task); e != nil {
				return e
			}
		}
		return nil
	}
	return nil
}

// TaskContext freezes the reference at first dispatch so retries are repeatable.
func TaskContext(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (string, error) {
	snap, ok, err := resolveTaskSnapshot(ctx, q, task)
	if err != nil || !ok {
		return "", err
	}
	return contextForTask(ctx, q, task, snap)
}

func resolveTaskSnapshot(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (db.SeeyonWorkflowTaskSnapshot, bool, error) {
	snap, e := q.SeeyonGetWorkflowTaskSnapshot(ctx, task.ID)
	if e == nil {
		return snap, snap.DocumentID.Valid, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return db.SeeyonWorkflowTaskSnapshot{}, false, e
	}
	var ws pgtype.UUID
	if task.ChatSessionID.Valid {
		c, e := q.GetChatSession(ctx, task.ChatSessionID)
		if e != nil {
			return db.SeeyonWorkflowTaskSnapshot{}, false, e
		}
		ws = c.WorkspaceID
		// Retry tasks can be created without passing through native message send.
		if task.ChatInputTaskID.Valid && task.ChatInputTaskID != task.ID {
			panel, err := q.SeeyonGetWorkflowPanelChat(ctx, db.SeeyonGetWorkflowPanelChatParams{WorkspaceID: ws, ChatSessionID: c.ID})
			if err == nil && !panel.IssueID.Valid {
				// A template conversation has no execution revision to inherit.
				return snap, false, nil
			}
			if err == nil {
				d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: panel.DocumentID})
				if err != nil {
					return snap, false, err
				}
				original, err := q.SeeyonGetWorkflowTaskSnapshot(ctx, task.ChatInputTaskID)
				if err == nil && original.DocumentID == d.ID && original.WorkspaceID == ws {
					d.ActiveRevision = pgtype.Int4{Int32: original.Revision, Valid: true}
				}
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return snap, false, err
				}
				snap, err := capturePanel(ctx, q, panel, d, c.ID, task.ID)
				return snap, err == nil, err
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return snap, false, err
			}
		}
	} else if task.IssueID.Valid {
		i, e := q.GetIssue(ctx, task.IssueID)
		if e != nil {
			return db.SeeyonWorkflowTaskSnapshot{}, false, e
		}
		ws = i.WorkspaceID
	} else {
		return db.SeeyonWorkflowTaskSnapshot{}, false, nil
	}
	on, e := q.SeeyonWorkflowTaskContextEnabled(ctx, db.SeeyonWorkflowTaskContextEnabledParams{WorkspaceID: ws, IssueID: task.IssueID, ChatSessionID: task.ChatSessionID})
	if e != nil {
		return db.SeeyonWorkflowTaskSnapshot{}, false, e
	}
	if !on {
		return db.SeeyonWorkflowTaskSnapshot{}, false, nil
	}
	var docs []db.SeeyonWorkflowDocument
	if task.ChatSessionID.Valid {
		docs, e = q.SeeyonFindWorkflowContext(ctx, db.SeeyonFindWorkflowContextParams{WorkspaceID: ws, ChatSessionID: task.ChatSessionID})
	} else {
		// Squad delegation can create several levels of descendants. Inherit
		// the nearest coordinating reference without granting write access.
		docs, e = q.SeeyonFindWorkflowIssueContext(ctx, db.SeeyonFindWorkflowIssueContextParams{WorkspaceID: ws, IssueID: task.IssueID})
	}
	if e != nil {
		return db.SeeyonWorkflowTaskSnapshot{}, false, e
	}
	if len(docs) == 0 || !docs[0].ActiveRevision.Valid {
		// Absence is also immutable: a redelivered turn must not adopt a plan
		// first attached after that turn already started.
		empty, err := q.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{TaskID: task.ID, WorkspaceID: ws})
		if err != nil {
			return db.SeeyonWorkflowTaskSnapshot{}, false, err
		}
		return empty, empty.DocumentID.Valid, nil
	}
	d := docs[0]
	rev, e := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
	if e != nil {
		return db.SeeyonWorkflowTaskSnapshot{}, false, e
	}
	snap, e = capturePlanSnapshot(ctx, q, task.ID, d, rev)
	if e != nil {
		return db.SeeyonWorkflowTaskSnapshot{}, false, fmt.Errorf("capture workflow: %w", e)
	}
	return snap, snap.DocumentID.Valid, nil
}

// SnapshotRefs returns attachment metadata without an N+1 read per chat message.
func SnapshotRefs(ctx context.Context, q *db.Queries, tasks []pgtype.UUID) (map[string]db.SeeyonWorkflowTaskSnapshot, error) {
	out := map[string]db.SeeyonWorkflowTaskSnapshot{}
	if len(tasks) == 0 {
		return out, nil
	}
	rows, e := q.SeeyonWorkflowSnapshotsByTasks(ctx, tasks)
	if e != nil {
		return nil, e
	}
	for _, row := range rows {
		if row.DocumentID.Valid {
			out[str(row.TaskID)] = row
		}
	}
	return out, nil
}

func contextForTask(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, snapshot db.SeeyonWorkflowTaskSnapshot) (string, error) {
	if !snapshot.DocumentID.Valid {
		return "", nil
	}
	d, err := q.SeeyonGetWorkflowSnapshotDocument(ctx, task.ID)
	if err != nil {
		return "", err
	}
	if err := checkRunReference(ctx, q, d, task); err != nil {
		return "", err
	}
	if !snapshot.FactsText.Valid {
		facts, err := liveContext(ctx, q, d)
		if err != nil {
			return "", err
		}
		if text, managed, err := managedTaskContext(ctx, q, d, task, snapshot, taskMayParticipate(ctx, q, task.ID, d), facts); err != nil {
			return "", err
		} else if managed {
			supplemental, err := supplementalWorkflowRun(ctx, q, task.ID)
			if err != nil {
				return "", err
			}
			if supplemental {
				text += "\n<workflow_supplemental_work>\nThis is discussion or supplemental collaboration on a workflow node, not its planned delivery run. These delivery-state rules replace the normal worker instructions above: ordinary discussion must preserve the planned node Issue's current status, assignee and acceptance; do not report your conversation's progress by changing that Issue. When the user explicitly asks Mika to update the node's progress or mark reviewed work done, normal Issue status commands are supported and the server records that completion; do not confuse a requested status change with merely finishing this discussion. You may answer questions, record decisions and deliver additional artifacts within ordinary permissions. A waiting/ready/blocked node remains gated: discuss preparation only, do not start planned implementation or delegate execution before its prerequisites are released. Active nodes may delegate scoped supplemental child work; those children retain their own native progress. Record concrete changes, decisions and artifact links on the original Issue so later team runs can read them. Your completion/failure/cancellation does not constitute node delivery, acceptance, rework or downstream release. If explicitly asked to change a plan or accept a reviewed delivery, use the authorized dedicated workflow action with current revision/round facts; Mika may also carry out an explicitly requested Issue status change. Never infer approval from a successful model process.\n</workflow_supplemental_work>\n"
			}
			facts = "<workflow_managed_snapshot>\n" + text + "\n</workflow_managed_snapshot>"
		}
		// First dispatch wins, including when two readers race. Redelivery must
		// keep the same observed facts; a new task captures a new observation.
		snapshot, err = q.SeeyonCaptureWorkflowFacts(ctx, db.SeeyonCaptureWorkflowFactsParams{TaskID: task.ID, FactsText: facts})
		if err != nil {
			return "", err
		}
	}
	facts := snapshot.FactsText.String
	requirement := requirementStartContext(snapshot.RequirementStart)
	if payload, ok := decodeV2Snapshot(facts); ok {
		return renderLegacyFromV2Payload(requirement, payload), nil
	}
	if strings.HasPrefix(facts, "<workflow_managed_snapshot>") {
		r := dispatchReceipts{remaining: coordinatorPreviewBytes}
		return requirement + r.legacy(facts, snapshot), nil
	}
	return requirement + composeReferenceContext(snapshot, taskMayParticipate(ctx, q, task.ID, d), facts), nil
}

func allowDisabledParentBinding(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, user, issue pgtype.UUID) error {
	op, trusted := ctx.Value(managedOperationKey{}).(managedOperation)
	if !trusted || op.kind != OperationCreateParent || op.document != d.ID || op.node != "" || op.generation < 1 || !issue.Valid {
		return Fail(403, "workflow_disabled")
	}
	execution, err := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: d.WorkspaceID, DocumentID: d.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Fail(409, "workflow_execution_not_confirmed")
	}
	if err != nil {
		return err
	}
	if execution.Generation != op.generation {
		return Fail(409, "workflow_stale_dispatch")
	}
	if execution.State == ExecutionCompleted {
		return Fail(409, "workflow_execution_completed")
	}
	if execution.ConfirmedBy != user {
		return Fail(403, "workflow_originator_required")
	}
	return nil
}

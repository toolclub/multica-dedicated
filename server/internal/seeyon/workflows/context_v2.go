package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	v2SnapshotPrefix = "<workflow_v2_snapshot>\n"
	v2SnapshotSuffix = "\n</workflow_v2_snapshot>"
)

type v2StateEnvelope struct {
	Revision      int32                            `json:"revision"`
	ProjectID     string                           `json:"project_id,omitempty"`
	ProjectName   string                           `json:"project_name,omitempty"`
	ProjectLocked bool                             `json:"project_locked,omitempty"`
	Execution     *ExecutionStatus                 `json:"execution,omitempty"`
	LiveFacts     []db.SeeyonWorkflowIssueFactsRow `json:"live_issue_facts,omitempty"`
}

// TaskContextV2 freezes and returns a compact role-trimmed workflow payload for
// daemons advertising seeyon-workflow-context-v2. Static platform rules move to
// the on-demand `seeyon-workflow` skill and bulky plan/state/discussion blobs
// are materialized by the daemon into task-local sidecar files.
func TaskContextV2(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (*workflowcontext.Payload, error) {
	snapshot, ok, err := resolveTaskSnapshot(ctx, q, task)
	if err != nil || !ok {
		return nil, err
	}
	d, err := q.SeeyonGetWorkflowSnapshotDocument(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	if err := checkRunReference(ctx, q, d, task); err != nil {
		return nil, err
	}
	if !snapshot.FactsText.Valid {
		payload, err := buildTaskPayloadV2(ctx, q, d, task, snapshot)
		if err != nil {
			return nil, err
		}
		encoded, err := encodeV2Snapshot(payload)
		if err != nil {
			return nil, err
		}
		snapshot, err = q.SeeyonCaptureWorkflowFacts(ctx, db.SeeyonCaptureWorkflowFactsParams{
			TaskID:    task.ID,
			FactsText: encoded,
		})
		if err != nil {
			return nil, err
		}
	}
	requirement := requirementStartContext(snapshot.RequirementStart)
	if payload, ok := decodeV2Snapshot(snapshot.FactsText.String); ok {
		payload.Summary = withRequirementStartSummary(payload.Summary, requirement)
		return compactReceiptPreview(&payload), nil
	}
	// Fallback when a task was first frozen by a legacy daemon and redelivered to a v2 daemon.
	payload, err := legacySnapshotToV2Payload(ctx, q, d, task, snapshot, requirement)
	if err != nil {
		return nil, err
	}
	return compactReceiptPreview(payload), nil
}

func buildTaskPayloadV2(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, task db.AgentTaskQueue, snapshot db.SeeyonWorkflowTaskSnapshot) (workflowcontext.Payload, error) {
	live, hasLive, err := loadLiveFacts(ctx, q, d)
	if err != nil {
		return workflowcontext.Payload{}, err
	}
	projectSummary := "unbound"
	if hasLive {
		projectSummary = fmt.Sprintf("%s / %q (locked: %t)", live.ProjectID, live.ProjectName, live.ProjectLocked)
	}
	canEdit := taskMayParticipate(ctx, q, task.ID, d)

	execution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: d.WorkspaceID, DocumentID: d.ID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return workflowcontext.Payload{}, err
	}
	managed := d.OrchestrationRequired || err == nil
	if !managed {
		return buildLegacyPayloadV2(d, snapshot, live, hasLive, projectSummary, canEdit)
	}
	return buildManagedPayloadV2(ctx, q, d, task, snapshot, execution, live, hasLive, projectSummary, canEdit)
}

func buildLegacyPayloadV2(d db.SeeyonWorkflowDocument, snapshot db.SeeyonWorkflowTaskSnapshot, live liveFactsSnapshot, hasLive bool, projectSummary string, canEdit bool) (workflowcontext.Payload, error) {
	role := "worker"
	if canEdit {
		role = "coordinator"
	}
	var stateJSON string
	if hasLive {
		env := v2StateEnvelope{
			Revision:      live.Revision,
			ProjectID:     live.ProjectID,
			ProjectName:   live.ProjectName,
			ProjectLocked: live.ProjectLocked,
			LiveFacts:     live.IssueFacts,
		}
		raw, err := json.Marshal(env)
		if err != nil {
			return workflowcontext.Payload{}, err
		}
		stateJSON = string(raw)
	}
	summary := formatLegacySummaryV2(d.Name, str(d.ID), snapshot.Revision, role, projectSummary, live.IssueFacts, hasLive)
	return workflowcontext.Payload{
		WorkflowID:     str(d.ID),
		Role:           role,
		Managed:        false,
		Revision:       snapshot.Revision,
		ProjectSummary: projectSummary,
		Summary:        summary,
		PlanMarkdown:   snapshot.Text,
		StateJSON:      stateJSON,
	}, nil
}

func formatLegacySummaryV2(name, workflowID string, revision int32, role, projectSummary string, issueFacts []db.SeeyonWorkflowIssueFactsRow, hasLive bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Workflow: %s (%s) | revision: %d | role: %s (reference) | project: %s\n", name, workflowID, revision, role, emptyOrValue(projectSummary, "unbound"))
	if role == "coordinator" {
		b.WriteString("Living reference document (saving/editing does not authorize execution). Present a concrete proposal and Mermaid flowchart before first dispatch, and pass `--workflow-node <node-id>` when creating planned child Issues.\n")
		if hasLive && len(issueFacts) > 0 {
			var preview coordinatorPreview
			for _, f := range issueFacts {
				if preview.count == coordinatorPreviewRows {
					break
				}
				preview.add(fmt.Sprintf("- #%d %q (%s): status=%s assignee=%s:%s\n", f.Number, f.Title, str(f.ID), f.Status, f.AssigneeType.String, str(f.AssigneeID)))
			}
			preview.writeTo(&b, "Linked Issues", len(issueFacts))
		}
	} else {
		b.WriteString("Inherited read-only workflow reference. Perform only your assigned scope; report actual files/links, tested version, and results on your Issue, set its review state, and mention the parent coordinator resolved from the real parent Issue.\n")
	}
	return strings.TrimSpace(b.String())
}

func buildManagedPayloadV2(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, task db.AgentTaskQueue, snapshot db.SeeyonWorkflowTaskSnapshot, execution db.SeeyonWorkflowExecution, live liveFactsSnapshot, hasLive bool, projectSummary string, canEdit bool) (workflowcontext.Payload, error) {
	role := "worker"
	if canEdit {
		coordinator, err := taskCoordinatesWorkflow(ctx, q, d, snapshot.TaskID)
		if err != nil {
			return workflowcontext.Payload{}, err
		}
		if coordinator {
			role = "coordinator"
		}
	}
	status, err := (&Orchestrator{Q: q}).status(ctx, d.WorkspaceID, d.ID, false)
	if err != nil {
		return workflowcontext.Payload{}, err
	}
	var handoff string
	var reworkNotes string
	if execution.DocumentID.Valid {
		binding, err := q.SeeyonGetWorkflowRun(ctx, snapshot.TaskID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return workflowcontext.Payload{}, err
		}
		if err == nil && binding.DocumentID == d.ID && binding.WorkspaceID == d.WorkspaceID {
			handoff, err = deliveryBrief(ctx, q, task, binding, d, execution, &status)
			if err != nil {
				return workflowcontext.Payload{}, err
			}
			if !compactIssueBriefEnabled(execution.Graph) {
				base, _ := splitWorkflowReworkContext(execution.RequestContext)
				currentNotes := strings.TrimPrefix(dispatchWorkflowRequestContext(execution.RequestContext, binding.NodeID, binding.Round), base)
				if currentNotes != "" {
					reworkNotes = "\n<workflow_current_rework>\n" + currentNotes + "\n</workflow_current_rework>\n"
				}
			}
		}
	}
	supplemental, err := supplementalWorkflowRun(ctx, q, task.ID)
	if err != nil {
		return workflowcontext.Payload{}, err
	}
	linked := Graph{}
	for _, node := range status.Nodes {
		linked.Nodes = append(linked.Nodes, Node{IssueID: node.IssueID})
	}
	discussionJSON, err := recentWorkflowDiscussionJSON(ctx, q, d, linked)
	if err != nil {
		return workflowcontext.Payload{}, err
	}
	stateEnvelope := v2StateEnvelope{
		Revision:  snapshot.Revision,
		Execution: &status,
	}
	if hasLive {
		stateEnvelope.Revision = live.Revision
		stateEnvelope.ProjectID = live.ProjectID
		stateEnvelope.ProjectName = live.ProjectName
		stateEnvelope.ProjectLocked = live.ProjectLocked
		stateEnvelope.LiveFacts = live.IssueFacts
	}
	stateRaw, err := json.Marshal(stateEnvelope)
	if err != nil {
		return workflowcontext.Payload{}, err
	}

	needsRecovery := status.AuthorizationRequired || len(status.WaitingRuns) > 0
	summary := panelContext(task, d) + FormatManagedSummaryV2(d.Name, str(d.ID), snapshot.Revision, role, projectSummary, &status, handoff, reworkNotes, supplemental)

	return workflowcontext.Payload{
		WorkflowID:     str(d.ID),
		Role:           role,
		Managed:        true,
		NeedsRecovery:  needsRecovery,
		Revision:       snapshot.Revision,
		ProjectSummary: projectSummary,
		Summary:        summary,
		PlanMarkdown:   snapshot.Text,
		StateJSON:      string(stateRaw),
		DiscussionJSON: discussionJSON,
	}, nil
}

const (
	coordinatorPreviewRows  = 4
	coordinatorPreviewBytes = 640
	coordinatorBlockerBytes = 192
)

// Keep each identifier and its observations together. Full rows, including
// ones too large to preview, remain in the frozen state sidecar.
type coordinatorPreview struct {
	rows  strings.Builder
	count int
}

func (p *coordinatorPreview) add(line string) {
	if p.count < coordinatorPreviewRows && p.rows.Len()+len(line) <= coordinatorPreviewBytes {
		p.rows.WriteString(line)
		p.count++
	}
}

func (p *coordinatorPreview) writeTo(b *strings.Builder, label string, total int) {
	fmt.Fprintf(b, "%s (%d):\n", label, total)
	b.WriteString(p.rows.String())
	if p.count < total {
		fmt.Fprintf(b, "%d more in the workflow state snapshot.\n", total-p.count)
	}
}

func nodePreviewPriority(n ExecutionNode) int {
	switch n.State {
	case NodeReview, NodeBlocked:
		return 0
	case NodeReady, NodeRunning:
		return 1
	default:
		return 2
	}
}

// FormatManagedSummaryV2 renders the same frozen observations for a new
// dispatch and for a legacy snapshot reclaimed by a v2 runtime.
func FormatManagedSummaryV2(name, workflowID string, revision int32, role, projectSummary string, status *ExecutionStatus, handoff, reworkNotes string, supplemental bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Workflow: %s (%s) | revision: %d | role: %s (managed) | project: %s\n", name, workflowID, revision, role, emptyOrValue(projectSummary, "unbound"))

	if role == "coordinator" {
		if status != nil {
			fmt.Fprintf(&b, "Execution: state=%s version=%d generation=%d plan_hash=%s plan_changed=%t", status.State, status.Version, status.Generation, status.PlanHash, status.PlanChanged)
			if status.PlanUpdatePending {
				fmt.Fprintf(&b, " plan_update_pending=true(rev=%d)", status.PendingRevision)
			}
			switch {
			case len(status.Blocker) > coordinatorBlockerBytes:
				b.WriteString(" blocker=see execution.blocker in the workflow state snapshot")
			case status.Blocker != "":
				fmt.Fprintf(&b, " blocker=%s", status.Blocker)
			}
			b.WriteString("\n")
			if status.AuthorizationRequired {
				b.WriteString("ALERT: execution.authorization_required=true (an active workspace member must authorize future dispatch; read `references/recovery.md`).\n")
			}
			if len(status.WaitingRuns) > 0 {
				fmt.Fprintf(&b, "ALERT: %d waiting_runs pending stop receipt (inspect `state.json` and read `references/recovery.md`).\n", len(status.WaitingRuns))
			}
			if len(status.Nodes) > 0 {
				nodes := slices.Clone(status.Nodes)
				slices.SortStableFunc(nodes, func(a, b ExecutionNode) int { return nodePreviewPriority(a) - nodePreviewPriority(b) })
				var preview coordinatorPreview
				for _, n := range nodes {
					if preview.count == coordinatorPreviewRows {
						break
					}
					var line strings.Builder
					fmt.Fprintf(&line, "- %s: state=%s round=%d issue=%s", n.NodeID, n.State, n.Round, emptyOrValue(n.IssueID, "none"))
					if len(n.AllowedActions) > 0 {
						fmt.Fprintf(&line, " allowed=%s", strings.Join(n.AllowedActions, ","))
					}
					if n.Reason != "" && line.Len()+len(" reason=")+len(n.Reason)+1 <= coordinatorPreviewBytes {
						fmt.Fprintf(&line, " reason=%s", n.Reason)
					}
					preview.add(line.String() + "\n")
				}
				preview.writeTo(&b, "Nodes", len(nodes))
			}
		}
		if strings.TrimSpace(handoff) != "" {
			b.WriteString(strings.TrimSpace(handoff))
			b.WriteString("\n")
		}
		if strings.TrimSpace(reworkNotes) != "" {
			b.WriteString(strings.TrimSpace(reworkNotes))
			b.WriteString("\n")
		}
		b.WriteString("Read `multica workflow execution get " + workflowID + " --output json` before mutating. Keep raw UUIDs out of member-facing prose; use `[KEY-1](mention://issue/<uuid>)` for Issue links.\n")
	} else {
		if strings.TrimSpace(handoff) != "" {
			b.WriteString(strings.TrimSpace(handoff))
			b.WriteString("\n")
		}
		if strings.TrimSpace(reworkNotes) != "" {
			b.WriteString(strings.TrimSpace(reworkNotes))
			b.WriteString("\n")
		}
		b.WriteString("Work on your assigned Issue and current request. On delivery, report actual files/links, tested version, and results on your Issue, submit for review with ordinary Issue commands, and notify the parent coordinator resolved from the real parent Issue. Do not approve your own work or mark unfinished work done.\n")
	}

	if supplemental {
		b.WriteString("\n<workflow_supplemental_work>\nThis is discussion or supplemental collaboration on a workflow node, not its planned delivery run. Preserve the planned node Issue's current status, assignee, and acceptance during ordinary discussion; waiting/ready/blocked nodes remain gated; your completion does not constitute node delivery, acceptance, rework, or downstream release. When explicitly asked by the user to coordinate or update status, use the authorized workflow or Mika Issue action with current revision/round facts.\n</workflow_supplemental_work>\n")
	}
	return strings.TrimSpace(b.String())
}

func encodeV2Snapshot(p workflowcontext.Payload) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return v2SnapshotPrefix + string(raw) + v2SnapshotSuffix, nil
}

func decodeV2Snapshot(raw string) (workflowcontext.Payload, bool) {
	body, ok := strings.CutPrefix(raw, v2SnapshotPrefix)
	if !ok {
		return workflowcontext.Payload{}, false
	}
	body, ok = strings.CutSuffix(body, v2SnapshotSuffix)
	if !ok {
		return workflowcontext.Payload{}, false
	}
	var p workflowcontext.Payload
	if err := json.Unmarshal([]byte(body), &p); err != nil || p.WorkflowID == "" {
		return workflowcontext.Payload{}, false
	}
	return p, true
}

// renderLegacyFromV2Payload reconstructs the full legacy inline workflow
// context from a frozen v2 snapshot when a task is redelivered to a daemon that
// does not advertise seeyon-workflow-context-v2. Every frozen component
// (handoff, rework notes, live issue facts, recent discussion, coordination
// observation, and supplemental guard) is restored from the same snapshot.
func renderLegacyFromV2Payload(requirement string, p workflowcontext.Payload) string {
	compactReceiptPreview(&p)
	handoff := extractTaggedBlock(p.Summary, "workflow_delivery_handoff")
	rework := extractTaggedBlock(p.Summary, "workflow_current_rework")
	supplemental := extractTaggedBlock(p.Summary, "workflow_supplemental_work")

	var env v2StateEnvelope
	hasEnv := p.StateJSON != "" && json.Unmarshal([]byte(p.StateJSON), &env) == nil

	var currentFacts string
	if hasEnv {
		snap := liveFactsSnapshot{
			Revision:      env.Revision,
			ProjectID:     env.ProjectID,
			ProjectName:   env.ProjectName,
			ProjectLocked: env.ProjectLocked,
			IssueFacts:    env.LiveFacts,
		}
		if formatted, err := formatWorkflowCurrentFacts(snap); err == nil {
			currentFacts = formatted
		}
	}

	var rules strings.Builder
	rules.WriteString("\n<workflow_platform_rules role=\"")
	rules.WriteString(p.Role)
	rules.WriteString("\">\n")
	switch {
	case p.Managed && p.Role == "coordinator":
		rules.WriteString(managedCoordinatorCapability)
	case p.Managed:
		rules.WriteString(managedWorkerCapability)
	case p.Role == "coordinator":
		rules.WriteString(capability)
	default:
		rules.WriteString(workerCapability)
	}
	if p.NeedsRecovery {
		rules.WriteString(managedRecoveryCapability)
	}
	rules.WriteString(projectCapability)
	rules.WriteString("\n</workflow_platform_rules>\n")

	if !p.Managed {
		return requirement + p.PlanMarkdown + rules.String() + currentFacts
	}

	var body strings.Builder
	if handoff != "" {
		body.WriteString("\n")
		body.WriteString(handoff)
		body.WriteString("\n")
	}
	if strings.Contains(p.Summary, receiptHint(p.WorkflowID)) {
		body.WriteString(receiptHint(p.WorkflowID))
	}
	body.WriteString(p.PlanMarkdown)
	body.WriteString(rules.String())
	body.WriteString(currentFacts)
	if rework != "" {
		body.WriteString("\n")
		body.WriteString(rework)
		body.WriteString("\n")
	}
	if discussion := formatWorkflowRecentDiscussion(p.DiscussionJSON); discussion != "" {
		body.WriteString(discussion)
	}
	if hasEnv && env.Execution != nil {
		if rawExec, err := json.Marshal(env.Execution); err == nil {
			body.WriteString("\n<workflow_coordination_observation>\n")
			body.WriteString(string(rawExec))
			body.WriteString("\n</workflow_coordination_observation>\n")
		}
	} else if p.StateJSON != "" {
		body.WriteString("\n<workflow_coordination_observation>\n")
		body.WriteString(p.StateJSON)
		body.WriteString("\n</workflow_coordination_observation>\n")
	}
	if supplemental != "" {
		body.WriteString("\n")
		body.WriteString(supplemental)
		body.WriteString("\n")
	}
	return requirement + "<workflow_managed_snapshot>\n" + body.String() + "\n</workflow_managed_snapshot>"
}

// legacySnapshotToV2Payload reconstructs a clean, structured v2 Payload from a
// frozen legacy snapshot without reading mutable live state, preserving
// handoffs, rework notes, supplemental rules, structured state.json, and
// discussion.json across v1 -> v2 redelivery.
func legacySnapshotToV2Payload(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, task db.AgentTaskQueue, snapshot db.SeeyonWorkflowTaskSnapshot, requirement string) (*workflowcontext.Payload, error) {
	raw := snapshot.FactsText.String
	managed := strings.HasPrefix(raw, "<workflow_managed_snapshot>") || d.OrchestrationRequired

	// The v1 managed writer embeds the entire member-authored plan between
	// the delivery handoff and the platform rules. A copied earlier snapshot
	// in that plan is data, even when it contains valid role and facts tags.
	handoffText := raw
	if managed && snapshot.Text != "" {
		const rulesPrefix = "\n<workflow_platform_rules role="
		if before, after, ok := strings.Cut(raw, snapshot.Text+rulesPrefix); ok {
			handoffText = before
			raw = rulesPrefix + after
		}
	}
	role := parseLegacyRulesRole(raw)
	if role == "" {
		role = "worker"
		if taskMayParticipate(ctx, q, task.ID, d) {
			if managed {
				if coord, err := taskCoordinatesWorkflow(ctx, q, d, snapshot.TaskID); err == nil && coord {
					role = "coordinator"
				}
			} else {
				role = "coordinator"
			}
		}
	}

	handoff := extractTaggedBlock(handoffText, "workflow_delivery_handoff")
	rework := extractTaggedBlock(raw, "workflow_current_rework")
	supplemental := extractTaggedBlock(raw, "workflow_supplemental_work") != ""
	discussionJSON := extractTaggedJSON(raw, "workflow_recent_discussion", '{')

	liveSnap, hasLive, err := parseLegacyCurrentFacts(raw, snapshot.Revision)
	if err != nil {
		return nil, err
	}
	projectSummary := "unbound"
	if hasLive {
		projectSummary = fmt.Sprintf("%s / %q (locked: %t)", liveSnap.ProjectID, liveSnap.ProjectName, liveSnap.ProjectLocked)
	}

	var statusPtr *ExecutionStatus
	if execRaw := extractTaggedJSON(raw, "workflow_coordination_observation", '{'); execRaw != "" {
		var parsed ExecutionStatus
		if json.Unmarshal([]byte(execRaw), &parsed) == nil {
			statusPtr = &parsed
		}
	}

	var stateJSON string
	if hasLive || statusPtr != nil {
		env := v2StateEnvelope{
			Revision:  snapshot.Revision,
			Execution: statusPtr,
		}
		if hasLive {
			env.Revision = liveSnap.Revision
			env.ProjectID = liveSnap.ProjectID
			env.ProjectName = liveSnap.ProjectName
			env.ProjectLocked = liveSnap.ProjectLocked
			env.LiveFacts = liveSnap.IssueFacts
		}
		if encoded, err := json.Marshal(env); err == nil {
			stateJSON = string(encoded)
		}
	}

	needsRecovery := (statusPtr != nil && (statusPtr.AuthorizationRequired || len(statusPtr.WaitingRuns) > 0)) ||
		strings.Contains(raw, "--confirmed-stop")

	var summary string
	if managed {
		summary = FormatManagedSummaryV2(d.Name, str(d.ID), snapshot.Revision, role, projectSummary, statusPtr, handoff, rework, supplemental)
	} else {
		summary = formatLegacySummaryV2(d.Name, str(d.ID), snapshot.Revision, role, projectSummary, liveSnap.IssueFacts, hasLive)
	}
	summary = withRequirementStartSummary(summary, requirement)

	return &workflowcontext.Payload{
		WorkflowID:     str(d.ID),
		Role:           role,
		Managed:        managed,
		NeedsRecovery:  needsRecovery,
		Revision:       snapshot.Revision,
		ProjectSummary: projectSummary,
		Summary:        summary,
		PlanMarkdown:   snapshot.Text,
		StateJSON:      stateJSON,
		DiscussionJSON: discussionJSON,
	}, nil
}

func extractTaggedBlock(raw, tag string) string {
	openTag := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	start := strings.Index(raw, openTag)
	if start < 0 {
		return ""
	}
	end := strings.Index(raw[start:], closeTag)
	if end < 0 {
		return ""
	}
	return raw[start : start+end+len(closeTag)]
}

func extractTaggedInner(raw, tag string) string {
	openTag := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	block := extractTaggedBlock(raw, tag)
	if block == "" {
		return ""
	}
	inner := strings.TrimPrefix(block, openTag)
	inner = strings.TrimSuffix(inner, closeTag)
	return strings.TrimSpace(inner)
}

func extractTaggedJSON(raw, tag string, openByte byte) string {
	inner := extractTaggedInner(raw, tag)
	if inner == "" {
		return ""
	}
	idx := strings.IndexByte(inner, openByte)
	if idx < 0 {
		return ""
	}
	candidate := strings.TrimSpace(inner[idx:])
	if !json.Valid([]byte(candidate)) {
		return ""
	}
	return candidate
}

func parseLegacyRulesRole(raw string) string {
	_, role, _ := strings.Cut(raw, `<workflow_platform_rules role="`)
	switch {
	case strings.HasPrefix(role, `coordinator">`):
		return "coordinator"
	case strings.HasPrefix(role, `worker">`):
		return "worker"
	default:
		return ""
	}
}

func parseLegacyCurrentFacts(raw string, fallbackRevision int32) (liveFactsSnapshot, bool, error) {
	// Legacy section boundaries are lines. Quoted project names may legitimately
	// contain strings resembling closing tags, brackets, and lock annotations.
	_, rest, ok := strings.Cut(raw, "<workflow_current_facts>\nCurrent applied revision: ")
	if !ok {
		return liveFactsSnapshot{}, false, nil
	}
	inner, _, ok := strings.Cut(rest, "\n</workflow_current_facts>")
	if !ok {
		return liveFactsSnapshot{}, false, errors.New("unterminated workflow Issue observations in legacy snapshot")
	}
	snap := liveFactsSnapshot{Revision: fallbackRevision, ProjectName: "unbound"}
	firstLine, _, _ := strings.Cut(inner, "\n")
	if revStr, afterRev, ok := strings.Cut(firstLine, ". Project: "); ok {
		if rev, err := strconv.Atoi(strings.TrimSpace(revStr)); err == nil {
			snap.Revision = int32(rev)
		}
		if projID, afterID, ok := strings.Cut(afterRev, " / "); ok {
			snap.ProjectID = strings.TrimSpace(projID)
			if i := strings.LastIndex(afterID, " (locked: "); i >= 0 {
				namePart, lockedPart := afterID[:i], afterID[i+len(" (locked: "):]
				if unquoted, err := strconv.Unquote(strings.TrimSpace(namePart)); err == nil {
					snap.ProjectName = unquoted
				} else {
					snap.ProjectName = strings.TrimSpace(namePart)
				}
				snap.ProjectLocked = strings.HasPrefix(lockedPart, "true")
			}
		}
	}
	// The encoder writes the JSON array on its own line after the header.
	arrayStart := strings.Index(inner, "\n[")
	if arrayStart < 0 {
		return liveFactsSnapshot{}, false, errors.New("missing workflow Issue observations in legacy snapshot")
	}
	if err := json.Unmarshal([]byte(inner[arrayStart+1:]), &snap.IssueFacts); err != nil {
		return liveFactsSnapshot{}, false, fmt.Errorf("decode workflow Issue observations in legacy snapshot: %w", err)
	}
	return snap, true, nil
}

func emptyOrValue(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

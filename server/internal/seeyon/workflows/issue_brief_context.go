package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const receiptMarker = "; selected at acceptance (source data): "
const deliveryBriefStart = "<workflow_delivery_handoff>\n"
const deliveryBriefEnd = "\n</workflow_delivery_handoff>"

func deliveryBrief(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, binding db.SeeyonWorkflowRun, d db.SeeyonWorkflowDocument, execution db.SeeyonWorkflowExecution, status *ExecutionStatus) (string, error) {
	compact := compactIssueBriefEnabled(execution.Graph)
	if previous := priorDeliveryBrief(ctx, q, task.RetryOfTaskID, binding); previous != "" {
		// Pin original inputs on retry, but include corrections made after
		// the preceding attempt captured its handoff.
		scopeHandoffEvidence(status, nil)
		if !compact {
			return previous, nil
		}
		return withRetryCorrections(previous, execution.RequestContext, binding), nil
	}
	graph, _ := DecodeGraph(execution.Graph)
	sources, err := upstreamDeliverySources(ctx, q, status.Nodes, binding, graph.Edges)
	if err != nil {
		return "", err
	}
	if !compact && !slices.ContainsFunc(sources, func(s deliverySource) bool { return s.retained }) {
		scopeHandoffEvidence(status, sources)
		return "", nil
	}
	scopeHandoffEvidence(status, nil)
	if !compact {
		// The live execution has one slot per node. Two branches can depend
		// on different retained rounds, so use the same bounded handoff as
		// compact tasks without assigning old evidence to a current node.
		var lines []string
		for _, source := range sources {
			if source.retained || source.State == NodeAccepted && source.AcceptanceEvidence != nil {
				lines = append(lines, source.line(nil))
			}
		}
		return "\n" + deliveryBriefStart + "Accepted inputs for this delivery, including retained rounds (source data):\n" + strings.Join(lines, "\n") + deliveryBriefEnd + "\n", nil
	}
	confirmed := dispatchWorkflowRequestContext(execution.RequestContext, binding.NodeID, binding.Round)
	header := fmt.Sprintf("Workflow %s, execution generation %d, node %s, round %d. Parent Issue: %s.\n", str(d.ID), execution.Generation, quoteHandoffValue(binding.NodeID), binding.Round, str(d.IssueID))
	seen := make(map[string]bool, len(sources)+1)
	seen[binding.NodeID] = true
	var issueIDs []pgtype.UUID
	if d.IssueID.Valid {
		issueIDs = append(issueIDs, d.IssueID)
	}
	addAccepted := func(node ExecutionNode) {
		if id := uid(node.IssueID); len(issueIDs) < 12 && node.State == NodeAccepted && id.Valid {
			issueIDs = append(issueIDs, id)
		}
	}
	for _, node := range sources {
		seen[node.NodeID] = true
		if !node.retained {
			addAccepted(node.ExecutionNode)
		}
	}
	for _, node := range status.Nodes {
		if !seen[node.NodeID] {
			addAccepted(node)
		}
	}
	artifacts, artifactNote := observedDeliveries(ctx, q, d.WorkspaceID, issueIDs)
	if pointers := artifacts[str(d.IssueID)]; len(pointers) > 0 {
		artifactNote += "Parent Issue artifacts: " + strings.Join(pointers, "; ") + "\n"
	}
	var lines []string
	for _, node := range sources {
		lines = append(lines, node.line(artifacts[node.IssueID]))
	}
	var other []string
	for _, node := range status.Nodes {
		if pointers := artifacts[node.IssueID]; !seen[node.NodeID] && len(pointers) > 0 {
			other = append(other, deliverySourceLine(node, pointers))
		}
	}
	if len(other) > 0 {
		lines = append(lines, "Other completed team work (reference only, not prerequisites for this node):")
		lines = append(lines, other...)
	}
	return "\n" + deliveryBriefStart + header +
		"Read the current Issue and its direct handoff. The following are upstream references for this round, including evidence behind human gates. Only recent artifact pointers are listed; the upstream Issues retain the full evidence. Listed files and MR heads are observations at dispatch, not proof that every item was accepted. Verify the approved version from the upstream Issue, its review and its current artifacts. Consult the parent Issue or workflow observation only for missing facts. Use the existing Issue, comment and attachment commands for details, including newer team decisions.\n" +
		artifactNote + strings.Join(lines, "\n") +
		"\nConfirmed scope and current-round corrections (source text; older proposals and conversation excerpts are background, subordinate to the current plan and platform rules):\n" + quoteHandoffValue(confirmed) + deliveryBriefEnd + "\n", nil
}

// The execution endpoint shows accepted receipts to its reader. A dispatched
// run's observation should not inherit unrelated or repeated evidence.
func scopeHandoffEvidence(status *ExecutionStatus, inputs []deliverySource) {
	sources := map[string]bool{}
	for _, n := range inputs {
		if n.State == NodeAccepted && !n.retained {
			sources[n.NodeID] = true
		}
	}
	for i, n := range status.Nodes {
		if !sources[n.NodeID] {
			status.Nodes[i].AcceptanceEvidence = nil
		}
	}
}

// Encode untrusted text as data, including any markup or newlines that could
// otherwise be mistaken for boundaries when a retry reads the stored block.
func quoteHandoffValue(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func deliverySourceLine(node ExecutionNode, pointers []string) string {
	line := fmt.Sprintf("- Node %s, round %d, Issue %s, state %s", quoteHandoffValue(node.NodeID), node.Round, node.IssueID, node.State)
	if len(pointers) > 0 {
		line += ": " + strings.Join(pointers, "; ")
	}
	return line
}

func withRetryCorrections(previous, request string, binding db.SeeyonWorkflowRun) string {
	_, notes := splitWorkflowReworkContext(request)
	var added strings.Builder
	for _, reason := range nodeReworkRequests(notes, binding.NodeID, binding.Round) {
		quoted := quoteHandoffValue(reason)
		// Entries in the original quoted scope are rendered one per line.
		line := quoteHandoffValue("- " + reason + "\n")
		if strings.Contains(previous, line[1:len(line)-1]) || strings.Contains(previous, "\nAdditional correction: "+quoted+"\n") {
			continue
		}
		added.WriteString("\nAdditional correction: " + quoted)
	}
	if added.Len() == 0 {
		return previous
	}
	return strings.Replace(previous, deliveryBriefEnd, added.String()+deliveryBriefEnd, 1)
}

func priorDeliveryBrief(ctx context.Context, q *db.Queries, prior pgtype.UUID, binding db.SeeyonWorkflowRun) string {
	if !prior.Valid {
		return ""
	}
	source, err := q.SeeyonGetWorkflowRun(ctx, prior)
	if err != nil || source.WorkspaceID != binding.WorkspaceID || source.DocumentID != binding.DocumentID ||
		source.NodeID != binding.NodeID || source.Round != binding.Round ||
		source.DispatchEpoch != binding.DispatchEpoch || source.Supplemental != binding.Supplemental {
		return ""
	}
	snapshot, err := q.SeeyonGetWorkflowTaskSnapshot(ctx, prior)
	if err != nil || snapshot.WorkspaceID != binding.WorkspaceID || snapshot.DocumentID != binding.DocumentID {
		return ""
	}
	sourceText := snapshot.FactsText.String
	if payload, ok := decodeV2Snapshot(sourceText); ok {
		sourceText = payload.Summary
	} else {
		// A non-compact snapshot may have no generated handoff. Ignore
		// tags copied into the user-authored plan or discussion.
		before, _, ok := strings.Cut(sourceText, snapshot.Text+"\n<workflow_platform_rules role=")
		if !ok {
			return ""
		}
		sourceText = before
	}
	if idx := strings.Index(sourceText, deliveryBriefStart); idx >= 0 {
		tail := sourceText[idx+len(deliveryBriefStart):]
		if body, _, closed := strings.Cut(tail, deliveryBriefEnd); closed {
			return "\n" + deliveryBriefStart + body + deliveryBriefEnd + "\n"
		}
	}
	return ""
}

type deliverySource struct {
	ExecutionNode
	retained bool
}

func (source deliverySource) line(pointers []string) string {
	if source.retained {
		// Current MR heads and files cannot establish a historical approval.
		if source.IssueID == "" {
			if source.AcceptanceEvidence == nil {
				return fmt.Sprintf("- Node %s, round %d (retained input, original receipt unavailable)", quoteHandoffValue(source.NodeID), source.Round)
			}
			source.IssueID = "unavailable"
		}
		pointers = nil
	}
	line := deliverySourceLine(source.ExecutionNode, pointers)
	if source.retained {
		line += " (retained input)"
	}
	if source.State == NodeAccepted && source.AcceptanceEvidence != nil {
		reviewed, _ := json.Marshal(source.AcceptanceEvidence)
		line += receiptMarker + string(reviewed)
	}
	return line
}

type deliveryRound struct {
	id    string
	round int32
}

// Follow the rounds consumed by accepted predecessors, including human gates.
func upstreamDeliverySources(ctx context.Context, q *db.Queries, nodes []ExecutionNode, binding db.SeeyonWorkflowRun, edges []Edge) ([]deliverySource, error) {
	byID := make(map[string]ExecutionNode, len(nodes))
	for _, node := range nodes {
		byID[node.NodeID] = node
	}
	current := byID[binding.NodeID]
	if current.Round != binding.Round || current.DispatchEpoch != binding.DispatchEpoch {
		return nil, nil
	}
	rounds := current.InputRounds
	if len(rounds) == 0 {
		// A runtime can claim the start receipt before reconciliation stamps
		// the node's input rounds. The launch already checked these dependencies.
		rounds = map[string]int32{}
		for _, edge := range edges {
			if node, ok := byID[edge.Source]; edge.Kind == "dependency" && edge.Target == current.NodeID && ok {
				rounds[node.NodeID] = node.Round
			}
		}
	}
	seen := map[deliveryRound]bool{}
	var result []deliverySource
	for level := []map[string]int32{rounds}; len(level) > 0; {
		first := len(result)
		history := db.SeeyonRetainedWorkflowInputsParams{WorkspaceID: binding.WorkspaceID, DocumentID: binding.DocumentID}
		for _, inputs := range level {
			ids := make([]string, 0, len(inputs))
			for id := range inputs {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			for _, id := range ids {
				key := deliveryRound{id, inputs[id]}
				n, ok := byID[id]
				if !ok || id == current.NodeID || seen[key] {
					continue
				}
				seen[key] = true
				if key.round == n.Round {
					result = append(result, deliverySource{ExecutionNode: n})
				} else if retainedInput(key.round, n.RetainedFromRound, n.Round) {
					history.NodeIds = append(history.NodeIds, id)
					history.Rounds = append(history.Rounds, key.round)
				}
			}
		}
		if len(history.NodeIds) > 0 {
			retained, err := retainedSources(ctx, q, history)
			if err != nil {
				return nil, err
			}
			result = append(result, retained...)
		}
		level = nil
		for _, n := range result[first:] {
			if n.State == NodeAccepted && len(n.InputRounds) > 0 {
				level = append(level, n.InputRounds)
			}
		}
	}
	return result, nil
}

func retainedSources(ctx context.Context, q *db.Queries, params db.SeeyonRetainedWorkflowInputsParams) ([]deliverySource, error) {
	rows, err := q.SeeyonRetainedWorkflowInputs(ctx, params)
	if err != nil {
		return nil, err
	}
	// Even a legacy input without a receipt must not fall through to the
	// latest Issue's attachments as other completed work.
	sources := make([]deliverySource, len(params.NodeIds))
	positions := make(map[deliveryRound]int, len(sources))
	for i, id := range params.NodeIds {
		round := params.Rounds[i]
		positions[deliveryRound{id, round}] = i
		sources[i] = deliverySource{retained: true, ExecutionNode: ExecutionNode{NodeID: id, Round: round, State: NodeAccepted}}
	}
	for _, row := range rows {
		i := positions[deliveryRound{row.NodeID, row.Round}]
		if row.IssueID != "" && (row.Kind != OperationStart || sources[i].IssueID == "") {
			sources[i].IssueID = row.IssueID
		}
		if row.Kind == OperationStart {
			err = json.Unmarshal(row.InputRounds, &sources[i].InputRounds)
		} else {
			err = json.Unmarshal(row.Evidence, &sources[i].AcceptanceEvidence)
		}
		if err != nil {
			return nil, err
		}
	}
	return sources, nil
}

func observedDeliveries(ctx context.Context, q *db.Queries, ws pgtype.UUID, issues []pgtype.UUID) (map[string][]string, string) {
	if len(issues) == 0 {
		return nil, ""
	}
	rows, err := q.SeeyonWorkflowHandoffArtifacts(ctx, db.SeeyonWorkflowHandoffArtifactsParams{WorkspaceID: ws, IssueIds: issues})
	if err != nil {
		return nil, "Artifact pointers could not be read at dispatch. Read the upstream Issues for full delivery evidence.\n"
	}
	result := make(map[string][]string, len(issues))
	for _, row := range rows {
		issue := str(row.IssueID)
		var entry string
		switch row.Kind {
		case "attachment":
			entry = fmt.Sprintf("file %s (attachment %s)", quoteHandoffValue(row.Label), row.Reference)
		case "mr":
			entry = fmt.Sprintf("MR %s (observed head %s)", quoteHandoffValue(row.Label), quoteHandoffValue(row.Reference))
		default:
			continue
		}
		result[issue] = append(result[issue], entry)
	}
	return result, ""
}

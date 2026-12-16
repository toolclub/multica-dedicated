package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The frozen dispatch stays complete. Only the view delivered to the provider
// is projected. This also bounds providers which stream state.json as text.
type dispatchReceipts struct {
	remaining  int
	want       string
	found      *AcceptanceEvidence
	referenced bool
}

func (r *dispatchReceipts) key(e *AcceptanceEvidence) string {
	raw, _ := json.Marshal(e)
	sum := sha256.Sum256(raw)
	key := hex.EncodeToString(sum[:])
	if key == r.want {
		r.found = e
	}
	r.referenced = true
	return key
}

func (r *dispatchReceipts) handoff(block string) string {
	if !strings.Contains(block, receiptMarker) {
		return block
	}
	lines := strings.Split(block, "\n")
	type sourceReceipt struct {
		line, offset int
		evidence     AcceptanceEvidence
	}
	var sources []sourceReceipt
	for i, line := range lines {
		if !strings.HasPrefix(line, "- Node ") {
			continue
		}
		// Node names and filenames are JSON-quoted. Only the generated
		// receipt has unescaped object keys after the marker.
		at := strings.LastIndex(line, receiptMarker+`{"`)
		if at < 0 {
			continue
		}
		var evidence AcceptanceEvidence
		if json.Unmarshal([]byte(line[at+len(receiptMarker):]), &evidence) != nil {
			continue
		}
		if r.want != "" {
			// Keys issued before previews were introduced must still resolve.
			r.key(&evidence)
			continue
		}
		sources = append(sources, sourceReceipt{i, at, evidence})
	}
	// Spend the shared budget on pinned heads before long prose, without
	// reordering the source lines or changing their dispatch identities.
	slices.SortStableFunc(sources, func(a, b sourceReceipt) int {
		return evidencePriority(&a.evidence) - evidencePriority(&b.evidence)
	})
	for i, source := range sources {
		preview, complete := selectedEvidencePreview(&source.evidence, r.share(len(sources)-i))
		r.remaining -= len(preview)
		line := lines[source.line][:source.offset] + preview
		if !complete {
			line += "; acceptance_receipt=" + r.key(&source.evidence)
		}
		lines[source.line] = line
	}
	return strings.Join(lines, "\n")
}

// Reserve space for other branches. When a large fan-in cannot fit one
// complete identifier per input, prefer complete facts for the first inputs.
func (r *dispatchReceipts) share(pending int) int {
	if pending <= 1 {
		return r.remaining
	}
	const perBranch = 144 // room for an MR reference and a full commit SHA
	return min(r.remaining, max(perBranch, r.remaining-perBranch*(pending-1)))
}

func (r *dispatchReceipts) execution(status *ExecutionStatus, summarize bool) string {
	if status == nil {
		return ""
	}
	var b strings.Builder
	var nodes []*ExecutionNode
	for i := range status.Nodes {
		if status.Nodes[i].AcceptanceEvidence != nil {
			nodes = append(nodes, &status.Nodes[i])
		}
	}
	slices.SortStableFunc(nodes, func(a, b *ExecutionNode) int {
		return evidencePriority(a.AcceptanceEvidence) - evidencePriority(b.AcceptanceEvidence)
	})
	for i, n := range nodes {
		n.AcceptanceReceipt = r.key(n.AcceptanceEvidence)
		if summarize && r.want == "" {
			source := fmt.Sprintf("\n- Node %s, round %d", quoteHandoffValue(n.NodeID), n.Round)
			preview, _ := selectedEvidencePreview(n.AcceptanceEvidence, r.share(len(nodes)-i)-len(source))
			if preview != "" {
				b.WriteString(source + preview)
				r.remaining -= len(source) + len(preview)
			}
		}
		n.AcceptanceEvidence = nil
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n" + deliveryBriefStart + "Frozen acceptance evidence (source data):" + b.String() + deliveryBriefEnd + "\n"
}

func receiptHint(id string) string {
	return fmt.Sprintf("\nA receipt key marks evidence available on demand. Before acting on incomplete criteria or an omitted revision, read the full receipt using `multica workflow execution receipt %s --key <acceptance_receipt>` (older CLI: authenticated GET /api/seeyon/workflows/references/%s/execution?receipt=<acceptance_receipt>).\n", id, id)
}

func (r *dispatchReceipts) project(p *workflowcontext.Payload) {
	if !p.Managed {
		return
	}
	block := extractTaggedBlock(p.Summary, "workflow_delivery_handoff")
	if block != "" {
		p.Summary = strings.Replace(p.Summary, block, r.handoff(block), 1)
	}
	if strings.Contains(p.StateJSON, `"acceptance_evidence"`) {
		var env v2StateEnvelope
		if json.Unmarshal([]byte(p.StateJSON), &env) == nil && env.Execution != nil {
			p.Summary += r.execution(env.Execution, block == "")
			if raw, err := json.Marshal(env); err == nil {
				p.StateJSON = string(raw)
			}
		}
	}
	if r.referenced {
		p.Summary += receiptHint(p.WorkflowID)
	}
}

func compactReceiptPreview(p *workflowcontext.Payload) *workflowcontext.Payload {
	r := dispatchReceipts{remaining: coordinatorPreviewBytes}
	r.project(p)
	return p
}

func (r *dispatchReceipts) legacy(raw string, snapshot db.SeeyonWorkflowTaskSnapshot) string {
	if !strings.HasPrefix(raw, "<workflow_managed_snapshot>") {
		return raw
	}
	// The plan and quoted discussion are authored content. Process only
	// the generated handoff before the plan and observation after it.
	const rules = "\n<workflow_platform_rules role="
	before, after, ok := strings.Cut(raw, snapshot.Text+rules)
	if !ok {
		return raw
	}
	block := extractTaggedBlock(before, "workflow_delivery_handoff")
	if block != "" {
		before = strings.Replace(before, block, r.handoff(block), 1)
	}
	// The observation is written last (a supplemental instruction can follow).
	const start = "<workflow_coordination_observation>\n"
	if at := strings.LastIndex(after, start); at >= 0 {
		if state, rest, ok := strings.Cut(after[at+len(start):], "\n</workflow_coordination_observation>"); ok && strings.Contains(state, `"acceptance_evidence"`) {
			var status ExecutionStatus
			if json.Unmarshal([]byte(state), &status) == nil {
				before += r.execution(&status, block == "")
				if encoded, err := json.Marshal(status); err == nil {
					after = after[:at] + start + string(encoded) + "\n</workflow_coordination_observation>" + rest
				}
			}
		}
	}
	if !r.referenced {
		return raw
	}
	return before + snapshot.Text + rules + after + receiptHint(str(snapshot.DocumentID))
}

// Read exactly the data this task was given, including after rework or
// reassignment. Never substitute the live execution for a missing snapshot.
func frozenDispatchReceipt(ctx context.Context, q *db.Queries, ws, doc, task pgtype.UUID, key string) (*AcceptanceEvidence, error) {
	s, err := q.SeeyonGetWorkflowTaskSnapshot(ctx, task)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (s.WorkspaceID != ws || s.DocumentID != doc || !s.FactsText.Valid)) {
		return nil, Fail(404, "workflow_not_found")
	}
	if err != nil {
		return nil, err
	}
	r := dispatchReceipts{remaining: coordinatorPreviewBytes, want: key}
	if p, ok := decodeV2Snapshot(s.FactsText.String); ok {
		r.project(&p)
	} else {
		r.legacy(s.FactsText.String, s)
	}
	if r.found == nil {
		return nil, Fail(404, "workflow_not_found")
	}
	return r.found, nil
}

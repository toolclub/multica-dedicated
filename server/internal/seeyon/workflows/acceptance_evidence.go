package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type AcceptanceEvidence struct {
	Note          string               `json:"note,omitempty"`
	Attachments   []EvidenceAttachment `json:"attachments,omitempty"`
	MergeRequests []EvidenceMR         `json:"merge_requests,omitempty"`
}
type EvidenceAttachment struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
}
type EvidenceMR struct {
	URL     string `json:"url"`
	HeadSHA string `json:"head_sha,omitempty"`
}

// Resolve the selection on the server. Client labels are presentation data;
// the existing Issue association is the source of workspace and task ownership.
func selectedAcceptanceEvidence(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNode, selection *AcceptanceEvidence) (*AcceptanceEvidence, error) {
	if selection == nil {
		return nil, nil
	}
	out := &AcceptanceEvidence{Note: strings.TrimSpace(selection.Note)}
	if out.Note == "" && len(selection.Attachments)+len(selection.MergeRequests) == 0 {
		return nil, nil
	}
	if utf8.RuneCountInString(out.Note) > 2000 || len(selection.Attachments) > 16 || len(selection.MergeRequests) > 16 {
		return nil, Fail(400, "invalid_body")
	}
	if len(selection.Attachments) > 0 {
		ids := make([]pgtype.UUID, 0, len(selection.Attachments))
		seen := map[pgtype.UUID]bool{}
		for _, a := range selection.Attachments {
			id := uid(a.ID)
			if !id.Valid {
				return nil, Fail(400, "invalid_body")
			}
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
		rows, err := q.SeeyonWorkflowEvidenceAttachments(ctx, db.SeeyonWorkflowEvidenceAttachmentsParams{WorkspaceID: n.WorkspaceID, IssueID: n.IssueID, Ids: ids})
		if err != nil {
			return nil, err
		}
		names := map[pgtype.UUID]string{}
		for _, r := range rows {
			names[r.ID] = r.Filename
		}
		for _, id := range ids {
			name, ok := names[id]
			if !ok {
				return nil, Fail(409, "workflow_acceptance_stale")
			}
			out.Attachments = append(out.Attachments, EvidenceAttachment{ID: str(id), Label: name})
		}
	}
	if len(selection.MergeRequests) > 0 {
		urls := make([]string, 0, len(selection.MergeRequests))
		for _, m := range selection.MergeRequests {
			urls = append(urls, strings.TrimSpace(m.URL))
		}
		rows, err := q.SeeyonWorkflowEvidenceMergeRequests(ctx, db.SeeyonWorkflowEvidenceMergeRequestsParams{WorkspaceID: n.WorkspaceID, IssueID: n.IssueID, Urls: urls})
		if err != nil {
			return nil, err
		}
		for _, m := range selection.MergeRequests {
			url := strings.TrimSpace(m.URL)
			var matches []string
			for _, r := range rows {
				if r.HtmlUrl == url && url != "" && (m.HeadSHA == "" || m.HeadSHA == r.HeadSha) {
					matches = append(matches, r.HeadSha)
				}
			}
			if len(matches) == 0 {
				return nil, Fail(409, "workflow_acceptance_stale")
			}
			var head string
			if len(matches) == 1 {
				head = matches[0]
			}
			out.MergeRequests = append(out.MergeRequests, EvidenceMR{URL: url, HeadSHA: head})
		}
	}
	return out, nil
}

func recordStatusAcceptanceEvidence(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNode, planHash string, selection *AcceptanceEvidence) error {
	evidence, err := selectedAcceptanceEvidence(ctx, q, n, selection)
	if err != nil {
		return err
	}
	payload := map[string]any{"issue_id": str(n.IssueID), "issue_revision": n.AcceptedIssueRevision}
	if evidence != nil {
		payload["acceptance_evidence"] = evidence
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return q.SeeyonRecordManualAcceptanceEvidence(ctx, db.SeeyonRecordManualAcceptanceEvidenceParams{
		WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch, PlanHash: planHash, Payload: raw,
		OperationKey: fmt.Sprintf("accept_evidence:%s:%d:%d", n.NodeID, n.Round, n.DispatchEpoch),
	})
}

func currentAcceptanceEvidence(ctx context.Context, q *db.Queries, ws, id pgtype.UUID) (map[string]*AcceptanceEvidence, error) {
	rows, err := q.SeeyonCurrentAcceptanceEvidence(ctx, db.SeeyonCurrentAcceptanceEvidenceParams{WorkspaceID: ws, DocumentID: id})
	if err != nil {
		return nil, err
	}
	result := make(map[string]*AcceptanceEvidence, len(rows))
	for _, r := range rows {
		var e AcceptanceEvidence
		if err := json.Unmarshal(r.Evidence, &e); err != nil {
			return nil, err
		}
		result[r.NodeID] = &e
	}
	return result, nil
}

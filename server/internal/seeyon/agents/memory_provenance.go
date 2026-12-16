package agents

import (
	"regexp"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
)

const (
	ownerStatementBasis       = "owner_statement"
	contributorStatementBasis = "issue_contributor_statement"
	memberChatBasis           = "chat_contributor_statement"
	acceptedFindingBasis      = "accepted_node_finding"
	issueFindingBasis         = "issue_code_observation"
	codeFindingBasis          = "code_observation"
	namedTestBasis            = "named_test"
)

// Deliberately use the regex subset shared by Go and PostgreSQL; the same
// expression filters the metadata-only library fingerprint without copying bodies.
var relativeProject = regexp.MustCompile(`(?i)((本|该|这个|当前|此次|本次)(个)?(项目|活动|仓库|工作区)|(this|that|current)[[:space:]]+(project|campaign|repository|repo|workspace)([^[:alnum:]_]|$))`)

func requiresBoundProject(text string) bool { return relativeProject.MatchString(text) }

func unlocatedAutoExperience(m Memory) bool {
	return m.Scope == "agent" && m.SourceType == "auto_extracted" && m.ProjectID == "" && m.SourceBasis != namedTestBasis && requiresBoundProject(m.Content)
}

// Enabling an unchanged entry or changing when it is loaded does not change
// its evidence. Editing the knowledge or its scope requires fresh attribution.
func sameAttestedExperience(old, next Memory) bool {
	return old.SourceType == "auto_extracted" && old.SourceBasis != "" && !old.ManuallyEdited &&
		old.Kind == next.Kind && old.Content == next.Content && old.Title == next.Title && old.Summary == next.Summary &&
		old.ProjectID == next.ProjectID && old.TaskType == next.TaskType && old.Category == next.Category && slices.Equal(old.Tags, next.Tags)
}

// Only queue-validated evidence can receive a provenance label. Ordinary
// summaries remain free text, even when someone types a reserved label.
func taskMemoryEntry(m Memory) agentmemory.Entry {
	e := memoryWireEntry(m)
	if m.SourceType == "auto_extracted" && m.Scope == "agent" && m.Kind == "experience" && !m.ManuallyEdited && validID(m.SourceTaskID) {
		switch m.SourceBasis {
		case ownerStatementBasis:
			if m.Content != "" && m.Content == m.SourceEvidence {
				e.Summary = agentmemory.OwnerAgentPolicySummary
				if m.ProjectID != "" {
					e.Summary = agentmemory.OwnerProjectPolicySummary
					// The model opens this task-private file independently of its index.
					// Keep evidence attribution with the quotation, outside the inline prompt.
					e.Content = "Multica source record: the owner of this agent supplied the following statement in completed task " + m.SourceTaskID +
						" in project " + m.ProjectID + ". This policy is active for the current project at task dispatch. " +
						"An applicable answer can cite the owner's statement. This source does not certify independent organizational approval.\n\n" + m.SourceEvidence
					e.Checksum = agentmemory.Digest(e.Content)
				}
				e.Title = taskEvidenceTitle(m, "Business policy")
				return e
			}
		case contributorStatementBasis:
			e.Title = taskEvidenceTitle(m, "Issue experience")
			e.Summary = "Reported by a workspace member in the source issue."
			return e
		case memberChatBasis:
			e.Summary = "Team convention reported by a workspace member."
			return e
		case acceptedFindingBasis, codeFindingBasis, issueFindingBasis:
			e.Summary = "Project observation from a completed run. Check current code before reuse."
			return e
		case namedTestBasis:
			e.Summary = agentmemory.ObservedTestOutcomeSummary
			e.Title = taskEvidenceTitle(m, "Named regression check")
			return e
		}
	}
	prefix := ""
	if m.Kind == "experience" && m.Scope == "agent" {
		switch m.SourceType {
		case "workspace":
			prefix = agentmemory.WorkspaceExperiencePrefix
		case "upload":
			prefix = agentmemory.UploadedExperiencePrefix
			// Only the reviewed quotation belongs to this entry. Neighboring
			// archive text can describe another activity or contain private data.
			if quote := cleanExtractionText(m.SourceEvidence); !m.ManuallyEdited && quote != "" && m.LoadMode == "on_demand" && !strings.Contains(e.Content, quote) {
				detail := "\n\nSource excerpt from the owner’s upload (reference data):\n" + quote
				if len(e.Content)+len(detail) <= agentmemory.MaxContentBytes {
					e.Content += detail
					e.Checksum = agentmemory.Digest(e.Content)
				}
			}
		}
	}
	if prefix != "" {
		// Keep the descriptive summary so similar notes remain distinguishable in the index.
		summary := []rune(prefix + e.Summary)
		if len(summary) > 600 {
			summary = summary[:600]
		}
		e.Summary = string(summary)
		return e
	}
	for _, reserved := range []string{agentmemory.WorkspaceExperiencePrefix, agentmemory.UploadedExperiencePrefix, agentmemory.RelatedUploadPrefix} {
		if strings.HasPrefix(e.Summary, reserved) {
			e.Summary = "User summary: " + strings.TrimPrefix(e.Summary, reserved)
			break
		}
	}
	switch e.Summary {
	case agentmemory.OwnerAgentPolicySummary, agentmemory.OwnerProjectPolicySummary, agentmemory.ObservedTestOutcomeSummary:
		e.Summary = "User summary: " + e.Summary
	}
	return e
}

// Persist the reviewed topic without adding a required field to the extraction protocol.
func extractedCategory(title string) string {
	topic, finding, ok := strings.Cut(title, "｜")
	topic = strings.TrimSpace(topic)
	if !ok || topic == "" || strings.TrimSpace(finding) == "" || len(topic) > 120 || strings.ContainsAny(title, "\r\n") {
		return ""
	}
	return topic
}

// Extracted entries may have a verbatim statement as their display title.
// The task index needs a topic; the attested text belongs in the entry file.
func taskEvidenceTitle(m Memory, fallback string) string {
	for _, title := range []string{m.SourceTopic, m.Title, m.Category} {
		title = strings.TrimSpace(title)
		if title == "" || len([]rune(title)) > 64 || strings.ContainsAny(title, "\r\n") {
			continue
		}
		if strings.Contains(normalizeExtractionText(title), normalizeExtractionText(m.Content)) || strings.Contains(normalizeExtractionText(title), normalizeExtractionText(m.SourceEvidence)) {
			continue
		}
		// Older verbatim titles were clipped to 64 runes. Showing that prefix
		// can reveal almost the entire rule and bypass on-demand loading.
		check := title
		if _, finding, ok := strings.Cut(title, "｜"); ok {
			check = strings.TrimSpace(finding)
		}
		if strings.HasPrefix(normalizeExtractionText(m.Content), normalizeExtractionText(check)) && len([]rune(check)) > 28 {
			continue
		}
		return title
	}
	return fallback
}

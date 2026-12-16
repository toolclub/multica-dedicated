package daemon

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type extractionPassage struct {
	ID   int    `json:"id"`
	From string `json:"from"`
	Text string `json:"text"`
}

type extractionEvidenceSet struct {
	Passages []extractionPassage `json:"passages"`
	Tests    json.RawMessage     `json:"verified_test_cases,omitempty"`
}

// Literal substrings are retained locally; the first model returns only a
// reference. Keep semicolon-linked clauses (e.g. the alternative routing
// destination) together and preserve punctuation and decimal values.
func numberExtractionEvidence(raw string) (extractionEvidenceSet, error) {
	var source struct {
		Owner            string          `json:"owner_input"`
		OwnerSupplements []string        `json:"owner_supplements"`
		Findings         []string        `json:"project_observations,omitempty"`
		Final            string          `json:"assistant_final_unverified"`
		Tests            json.RawMessage `json:"verified_test_cases"`
	}
	if json.Unmarshal([]byte(raw), &source) != nil {
		return extractionEvidenceSet{}, errExtractionModel
	}
	set := extractionEvidenceSet{Tests: source.Tests}
	appendPassage := func(from, line string) {
		text := strings.TrimSpace(line)
		if from == "assistant_final_unverified" && slices.Contains(source.Findings, text) {
			from = "project_observation"
		}
		if text != "" {
			set.Passages = append(set.Passages, extractionPassage{ID: len(set.Passages) + 1, From: from, Text: text})
		}
	}
	appendSource := func(from, text string) {
		if from == "owner_input" {
			if block, ok := agentmemory.OwnerEvidenceBlock(text); ok {
				// Preserve the full context seen by the independent verifier, but
				// only the complete business block is eligible for saving.
				before, after, _ := strings.Cut(text, block)
				appendPassage("owner_context", before)
				appendPassage(from, block)
				appendPassage("owner_context", after)
				return
			}
		}
		for _, passage := range agentmemory.ExtractionSentences(text) {
			appendPassage(from, passage)
		}
	}
	appendSource("owner_input", source.Owner)
	for _, message := range source.OwnerSupplements {
		appendSource("owner_input", message)
	}
	appendSource("assistant_final_unverified", source.Final)
	return set, nil
}

func resolveExtractionEvidence(set extractionEvidenceSet, answer string) ([]protocol.MemoryExtractionCandidate, error) {
	// Deliberately accept no review flag or quote supplied by the extractor.
	var parsed struct {
		Candidates *[]struct {
			Title   string `json:"title"`
			Summary string `json:"summary"`
			Content string `json:"content"`
			ID      int    `json:"evidence_id"`
		} `json:"candidates"`
	}
	if json.Unmarshal([]byte(answer), &parsed) != nil || parsed.Candidates == nil || len(*parsed.Candidates) > 3 {
		return nil, errExtractionModel
	}
	out := make([]protocol.MemoryExtractionCandidate, 0, len(*parsed.Candidates))
	for _, c := range *parsed.Candidates {
		if c.ID < 1 || c.ID > len(set.Passages) {
			continue
		}
		passage := set.Passages[c.ID-1]
		if passage.From == "owner_context" {
			continue
		}
		if len(passage.Text) < 8 || len(passage.Text) > 1600 || strings.TrimSpace(c.Title) == "" || utf8.RuneCountInString(c.Title) > 160 || strings.TrimSpace(c.Content) == "" {
			continue
		}
		content := c.Content
		if passage.From == "owner_input" {
			// An accepted policy must keep the actual thresholds, units, routing
			// literals and exceptions. Its model-written title and summary are still
			// subject to the independent verifier.
			content = passage.Text
		}
		out = append(out, protocol.MemoryExtractionCandidate{Title: c.Title, Summary: c.Summary, Content: content, Evidence: passage.Text})
	}
	return out, nil
}

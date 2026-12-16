package workflows

import (
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Report identifiers mentioned in notes as source text. Only the structured
// merge request selection establishes that a particular MR head was accepted.
var noteCommit = regexp.MustCompile(`\b(?:[[:xdigit:]]{64}|[[:xdigit:]]{40})\b`)

func evidencePriority(e *AcceptanceEvidence) int {
	for _, mr := range e.MergeRequests {
		if mr.HeadSHA != "" {
			return 0
		}
	}
	if len(e.Attachments) > 0 || len(e.MergeRequests) > 0 {
		return 1
	}
	return 2
}

// A repository-qualified short reference preserves the identity of a selected
// MR when its full URL would crowd out the exact revision.
func compactMRLabel(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	for _, kind := range []struct{ marker, sign string }{{"/-/merge_requests/", "!"}, {"/pull/", "#"}} {
		repo, id, ok := strings.Cut(strings.TrimRight(u.Path, "/"), kind.marker)
		if ok {
			if _, err := strconv.ParseUint(id, 10, 64); err == nil && repo != "" {
				return path.Base(repo) + kind.sign + id
			}
		}
	}
	return ""
}

// selectedEvidencePreview never cuts a commit, attachment ID or MR URL in half.
// The cue and quoted excerpts share a byte budget across all accepted inputs.
func selectedEvidencePreview(e *AcceptanceEvidence, budget int) (string, bool) {
	if budget <= 0 {
		return "", false
	}
	raw, _ := json.Marshal(e)
	if len(receiptMarker)+len(raw) <= budget {
		return receiptMarker + string(raw), true
	}
	var b strings.Builder
	add := func(text string, reserve int) bool {
		if b.Len()+len(text)+reserve > budget {
			return false
		}
		b.WriteString(text)
		return true
	}
	var noteSpace int
	if e.Note != "" {
		noteSpace = min(96, budget/4)
	}
	for _, mr := range e.MergeRequests {
		item := "; selected MR " + quoteHandoffValue(mr.URL)
		if mr.HeadSHA != "" {
			item += " head " + quoteHandoffValue(mr.HeadSHA)
			if !add(item, noteSpace) {
				if label := compactMRLabel(mr.URL); label != "" && add("; selected MR "+quoteHandoffValue(label)+" head "+quoteHandoffValue(mr.HeadSHA), 0) {
					continue
				}
				add("; selected MR head "+quoteHandoffValue(mr.HeadSHA), 0)
			}
		}
	}
	for _, mr := range e.MergeRequests {
		if mr.HeadSHA == "" {
			add("; selected MR "+quoteHandoffValue(mr.URL), noteSpace)
		}
	}
	for _, a := range e.Attachments {
		if !add("; selected attachment "+quoteHandoffValue(a.ID), noteSpace) {
			break
		}
	}
	if e.Note != "" && !add("; note "+quoteHandoffValue(e.Note), 0) {
		for _, sha := range noteCommit.FindAllString(e.Note, -1) {
			if !strings.Contains(b.String(), sha) {
				add("; note mentions "+sha, 0)
			}
		}
		// Prefer complete, explicitly labelled constraint lines when present.
		// They are quoted as written; the preview never interprets an approval.
		for _, line := range strings.Split(e.Note, "\n") {
			line = strings.TrimSpace(line)
			label, _, ok := strings.Cut(strings.Replace(line, "：", ":", 1), ":")
			if ok {
				switch strings.ToLower(strings.TrimLeft(label, "- *#")) {
				case "constraint", "constraints", "约束", "限制", "验收条件":
					add("; note excerpt "+quoteHandoffValue(line), 0)
				}
			}
		}
		// Quote both ends separately. Never concatenate text across an omission.
		const label = "; partial note "
		room := budget - b.Len() - len(label) - len(" … ") - 4
		for n := min(room/2, (len(e.Note)-1)/2); n > 0; n = n * 3 / 4 {
			lo, hi := n, len(e.Note)-n
			for lo > 0 && !utf8.RuneStart(e.Note[lo]) {
				lo--
			}
			for hi < len(e.Note) && !utf8.RuneStart(e.Note[hi]) {
				hi++
			}
			if lo > 0 && hi < len(e.Note) && add(label+quoteHandoffValue(e.Note[:lo])+" … "+quoteHandoffValue(e.Note[hi:]), 0) {
				break
			}
		}
	}
	return b.String(), false
}

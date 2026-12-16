package daemon

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	"github.com/multica-ai/multica/server/internal/seeyon/privatescan"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const maxSourceRechecks = 2

type sourceRecheckReceipt struct {
	Submitted, Accepted int
	Confirmed           bool
}

var recheckInventory = regexp.MustCompile(`(?i)目录|索引|配置|凭据|身份映射|\b(contents|index|references|readme|configuration|settings|credentials)\b`)
var recheckNavigation = regexp.MustCompile(`(?i)详见|参阅|参见|参考目录|查阅索引|\b(?:see also|see (?:the|our) index|refer to (?:the|a) (?:index|guide|document))\b|\.(?:md|txt|ya?ml|json)(?:\s|$)`)
var recheckCondition = regexp.MustCompile(`(?i)时|后|此前|如果|若|否则|只有|需要|默认|应当|\b(if|when|after|before|unless|until|otherwise|requires?)\b`)

// Only consider a substantive, uniquely headed leaf already cited IN FULL in
// the first independent review. Quotes from two activities never form a card.
func sourceOnlyCandidates(name, source string, reviewed []archiveCitation, approved map[string]bool, limit int) []archiveCitation {
	sections, _ := archiveSections(source, archiveOutline{})
	if limit <= 0 || len(source) > 2*minReviewBytes || !safeArchiveText(source) || len(sections) < 2 || len(sections) > 12 {
		return nil
	}
	kept := make(map[string]bool)
	seen := make(map[string][]archiveCitation)
	for _, d := range reviewed {
		if d.Candidate.SourcePath != name || d.Heading == "" {
			continue
		}
		if approved[d.Candidate.Evidence] {
			kept[d.Heading] = true
		}
		seen[d.Heading] = append(seen[d.Heading], d)
	}
	if len(kept) == 0 {
		return nil
	}
	var extra []archiveCitation
	for _, s := range sections {
		if len(extra) == limit {
			break
		}
		if kept[s.Heading] || len(seen[s.Heading]) == 0 || !strings.Contains(s.Heading, " / ") || recheckInventory.MatchString(s.Heading) || privateReference.MatchString(s.Heading) || privatescan.CleanExtractionText(s.Heading) == "" {
			continue
		}
		unique := true
		for _, peer := range sections {
			if peer.ID != s.ID && (peer.Heading == s.Heading || strings.HasPrefix(peer.Heading, s.Heading+" / ")) {
				unique = false
				break
			}
		}
		if !unique {
			continue
		}
		text := strings.TrimSpace(source[s.start:s.end])
		if len(text) > 1600 || utf8.RuneCountInString(text) < 24 || !strings.ContainsAny(text, ",，；;：:") || !strings.ContainsAny(text, "。.!?！？") || !recheckCondition.MatchString(text) {
			continue
		}
		if privatescan.CleanExtractionText(text) == "" || privateReference.MatchString(text) || recheckNavigation.MatchString(text) || strings.ContainsAny(text, "{}[]=|`<>\\") || strings.Contains(text, "~~~") {
			continue
		}
		if strings.Index(source, text) != strings.LastIndex(source, text) {
			continue
		}
		hadExact, alreadyLiteral := false, false
		for _, d := range seen[s.Heading] {
			if d.Candidate.Evidence == text {
				hadExact = true
				alreadyLiteral = alreadyLiteral || strings.Contains(d.Candidate.Content, text)
			}
		}
		if !hadExact || alreadyLiteral {
			continue
		}
		split := strings.LastIndex(s.Heading, " / ")
		leaf := s.Heading[split+3:]
		title := scopedReferenceTitle(s.Heading[:split], leaf)
		c := protocol.MemoryExtractionCandidate{SourcePath: name, Title: title, Summary: s.Heading, Content: text, Evidence: text}
		if !strings.ContainsFunc(leaf, unicode.IsLetter) || !validUploadCandidate(c) {
			continue
		}
		extra = append(extra, archiveCitation{Candidate: c, Context: text, Heading: s.Heading})
	}
	return extra
}

// A best-effort source-only check cannot replace or discard previously
// verified results. Cancellation of the parent still aborts the whole job.
func (p extractionModel) recheckSourceSections(ctx context.Context, model string, z *uploadarchive.Archive, groups [][]archiveCitation, verified []protocol.MemoryExtractionCandidate, room int) ([]protocol.MemoryExtractionCandidate, error) {
	var receipt sourceRecheckReceipt
	defer func() {
		if p.observeSourceRecheck != nil && receipt.Submitted > 0 {
			p.observeSourceRecheck(receipt)
		}
	}()
	approved := map[string]map[string]bool{}
	for _, c := range verified {
		if approved[c.SourcePath] == nil {
			approved[c.SourcePath] = map[string]bool{}
		}
		approved[c.SourcePath][c.Evidence] = true
	}
	docs := map[string][]archiveCitation{}
	for _, batch := range groups {
		for _, d := range batch {
			path := d.Candidate.SourcePath
			if approved[path] != nil {
				docs[path] = append(docs[path], d)
			}
		}
	}
	cap := min(room, maxSourceRechecks)
	var supplemental []archiveCitation
	for _, path := range z.Paths() {
		remaining := cap - len(supplemental)
		if remaining == 0 {
			break
		}
		if len(docs[path]) <= len(approved[path]) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, eof, err := z.ReadWindow(ctx, path, 0, 2*minReviewBytes+1)
		if err != nil || !eof || len(raw) > 2*minReviewBytes {
			continue
		}
		supplemental = append(supplemental, sourceOnlyCandidates(path, string(raw), docs[path], approved[path], remaining)...)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(supplemental) == 0 {
		return nil, nil
	}
	for i := range supplemental {
		supplemental[i].Index = i + 1
	}
	budget := time.Minute
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)-5*time.Second)
	}
	if budget <= 0 {
		return nil, nil
	}
	verify, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	receipt.Submitted = len(supplemental)
	result, err := p.reviewArchiveDecision(verify, model, supplemental, 1)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, nil
	}
	receipt.Confirmed = true
	receipt.Accepted = len(result)
	return result, nil
}

package agents

import (
	"fmt"
	"sort"
	"strings"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type detailCitation struct {
	path, quote string
}

func detailQuoteKey(c protocol.MemoryExtractionCandidate) string {
	quote := strings.TrimSpace(c.Evidence)
	if c.SourceRange != nil {
		return fmt.Sprintf("%d:%d\x00%s", c.SourceRange.Start, c.SourceRange.End, quote)
	}
	return quote
}

// A full review of byte-identical source is additive. Existing rows are
// authoritative for overlapping quotations unless several narrower findings
// have independently located, non-overlapping passages in one old broad quote.
func detailReviewAdditions(origins []uploadOrigin, locations map[string]map[string]uploadarchive.Location, candidates []protocol.MemoryExtractionCandidate, parents map[string]bool) map[detailCitation]bool {
	add := make(map[detailCitation]bool)
	groups := make(map[string][]detailCitation)
	covered := make(map[detailCitation]bool)
	seen := make(map[detailCitation]bool)
	for _, candidate := range candidates {
		rawQuote := strings.TrimSpace(candidate.Evidence)
		key := detailCitation{candidate.SourcePath, detailQuoteKey(candidate)}
		if seen[key] {
			continue
		}
		seen[key] = true
		l, found := locations[key.path][key.quote]
		if !found || l.Ambiguous {
			continue
		}
		hasParent := false
		quoteHash := Digest([]byte(rawQuote))
		unit := ""
		if l.Unit != "" {
			unit = Digest([]byte(l.Unit))
		}
		for _, o := range origins {
			if o.m.SourcePath != key.path {
				continue
			}
			protected := o.deleted || o.m.ManuallyEdited || o.m.Status == "disabled" || o.m.Status == "pending"
			// Tombstones retain hashes, not the original quote. If there is
			// no precise known unit, protect its section (or its legacy file).
			sameUnit := o.anchor.Section == l.Heading && (o.anchor.Quote == quoteHash || (unit != "" && o.anchor.Unit == unit))
			if protected && sameUnit {
				covered[key] = true
				continue
			}
			if o.deleted && !o.sourcePresent && (o.anchor.Section == l.Heading || o.anchor.Section == "") {
				if o.protectedUnit.End == 0 || o.protectedUnit.Start < l.End && l.Start < o.protectedUnit.End {
					covered[key] = true
					continue
				}
			}
			if !o.sourcePresent || o.current.Start >= l.End || l.Start >= o.current.End {
				continue
			}
			if protected || o.current.Ambiguous || o.current.Heading != l.Heading ||
				l.Start < o.current.Start || l.End > o.current.End || (l.Start == o.current.Start && l.End == o.current.End) {
				covered[key] = true
				continue
			}
			hasParent = true
			groups[o.m.ID] = append(groups[o.m.ID], key)
		}
		if !hasParent && !covered[key] {
			add[key] = true
		}
	}
	for parent, group := range groups {
		at := func(k detailCitation) uploadarchive.Location { return locations[k.path][k.quote] }
		sort.Slice(group, func(i, j int) bool {
			a, b := at(group[i]), at(group[j])
			if a.Start != b.Start {
				return a.Start < b.Start
			}
			return a.End > b.End
		})
		var disjoint []detailCitation
		for _, k := range group {
			if len(disjoint) == 0 || at(disjoint[len(disjoint)-1]).End <= at(k).Start {
				disjoint = append(disjoint, k)
			}
		}
		if len(disjoint) > 1 {
			for _, k := range disjoint {
				if !covered[k] {
					add[k] = true
					parents[parent] = true
				}
			}
		}
	}
	return add
}

// A changed source can invalidate an old overview while supporting a precise
// revision to one of its split findings. Keep the original editable card and
// its citation for inspection. Retire it from automatic delivery only if the
// same, uniquely located source sentence proves the complete replacement.
type splitQuoteRevision struct {
	path, section, priorUnit, before, after, currentUnit string
}

func revisedSplitSource(o uploadOrigin, changes []splitQuoteRevision) string {
	if !o.anchor.SplitParent || o.sourcePresent || o.anchor.Ambiguous || o.m.SourceEvidence == "" {
		return ""
	}
	revised := o.m.SourceEvidence
	units := make(map[string]bool)
	for _, c := range changes {
		if c.path != o.m.SourcePath || c.section != o.anchor.Section || c.priorUnit == "" || c.priorUnit != o.anchor.Unit || strings.Count(revised, c.before) != 1 {
			continue
		}
		revised = strings.Replace(revised, c.before, c.after, 1)
		units[c.currentUnit] = true
	}
	if revised == o.m.SourceEvidence {
		return ""
	}
	for unit := range units {
		if !strings.Contains(unit, revised) {
			continue
		}
		oldUnit := unit
		for _, c := range changes {
			if c.path == o.m.SourcePath && c.section == o.anchor.Section && c.priorUnit == o.anchor.Unit && c.currentUnit == unit && strings.Count(oldUnit, c.after) == 1 {
				oldUnit = strings.Replace(oldUnit, c.after, c.before, 1)
			}
		}
		if Digest([]byte(oldUnit)) == o.anchor.Unit {
			return unit
		}
	}
	return ""
}

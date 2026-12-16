package daemon

import (
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The model reviews bounded groups of adjacent source lines. Offsets remain
// local to this window; no heading or citation is carried across changed gaps.
type archiveSection struct {
	ID        int    `json:"id"`
	FirstLine int    `json:"first_line"`
	LastLine  int    `json:"last_line"`
	Heading   string `json:"heading,omitempty"`
	start     int
	end       int
}

type archiveOutline struct {
	headings     [6]string
	fence        string
	tableHeader  string
	tableDivider string
	previousRow  string
}

func (o *archiveOutline) line(line string) (heading bool) {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
		fence := strings.Repeat(line[:1], len(line)-len(strings.TrimLeft(line, line[:1])))
		if o.fence == "" {
			o.fence = fence
		} else if strings.HasPrefix(fence, o.fence) && strings.TrimSpace(line[len(fence):]) == "" {
			o.fence = ""
		}
		return false
	}
	if o.fence != "" {
		return false
	}
	if strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") {
		if strings.Trim(line, "| :-\t") == "" {
			o.tableHeader, o.tableDivider = o.previousRow, line
		}
		o.previousRow = line
	} else {
		o.tableHeader, o.tableDivider, o.previousRow = "", "", ""
	}
	level := len(line) - len(strings.TrimLeft(line, "#"))
	if level < 1 || level > len(o.headings) || len(line) <= level || !strings.ContainsAny(line[level:level+1], " \t") {
		return false
	}
	title := strings.TrimSpace(line[level:])
	if len(title) > 240 {
		title = ""
	}
	o.headings[level-1] = title
	clear(o.headings[level:])
	return true
}

func (o archiveOutline) scope() string {
	var out []string
	for _, h := range o.headings {
		if h != "" {
			out = append(out, h)
		}
	}
	return strings.Join(out, " / ")
}

// Keep a table row or list item intact and ask about dense tables in small
// groups. A heading without any body does not need its own model decision.
func archiveSections(text string, outline archiveOutline) ([]archiveSection, archiveOutline) {
	var sections []archiveSection
	var current archiveSection
	offset, n := 0, 0
	flush := func() {
		if current.LastLine > 0 {
			current.ID = len(sections) + 1
			sections = append(sections, current)
			current = archiveSection{}
		}
	}
	for line := range strings.SplitAfterSeq(text, "\n") {
		n++
		start := offset
		offset += len(line)
		if outline.line(line) {
			flush()
			continue
		}
		if strings.TrimSpace(line) == "" {
			// Separate substantial retrospective paragraphs even when an author
			// omitted headings; a short lead-in stays with the next paragraph.
			if current.end-current.start >= 96 && outline.fence == "" {
				flush()
			}
			continue
		}
		if current.LastLine > 0 && offset-current.start > 850 {
			flush()
		}
		if current.LastLine == 0 {
			current = archiveSection{FirstLine: n, start: start, Heading: outline.scope()}
		}
		current.LastLine, current.end = n, offset
	}
	flush()
	return sections, outline
}

func (w archiveWindow) evidenceSection(quote string) (int, string) {
	return w.evidenceSectionExcluding(quote, nil)
}

func (w archiveWindow) evidenceSectionExcluding(quote string, excluded []protocol.MemoryArchiveRange) (int, string) {
	if quote == "" {
		return 0, ""
	}
	combined := w.PriorContext + w.Text
	priorLen := len(w.PriorContext)
	var id int
	var heading string
	matched := false
	for search := 0; search <= len(combined)-len(quote); {
		rel := strings.Index(combined[search:], quote)
		if rel < 0 {
			break
		}
		idx := search + rel
		search = idx + 1
		pos := idx - priorLen
		if pos+len(quote) <= 0 || pos >= len(w.Text) {
			continue
		}
		absStart := w.Offset + int64(pos)
		absEnd := absStart + int64(len(quote))
		if len(w.Changes) > 0 && !overlapsUploadChange(absStart, absEnd, w.Changes) {
			continue
		}
		if len(excluded) > 0 && overlapsUploadChange(absStart, absEnd, excluded) {
			continue
		}
		for _, s := range w.Sections {
			if pos < s.end && pos+len(quote) > s.start {
				if matched && heading != s.Heading {
					heading = ""
				} else if !matched {
					heading = s.Heading
				}
				id = s.ID
				matched = true
				break
			}
		}
	}
	return id, heading
}

func (w archiveWindow) sectionAtRange(r protocol.MemoryArchiveRange) (int, string) {
	start := int(r.Start - w.Offset)
	end := int(r.End - w.Offset)
	for _, s := range w.Sections {
		if start < s.end && end > s.start {
			return s.ID, s.Heading
		}
	}
	return 0, ""
}

func (w archiveWindow) uniqueQuoteRange(quote string) *protocol.MemoryArchiveRange {
	if quote == "" {
		return nil
	}
	combined := w.PriorContext + w.Text
	priorLen := len(w.PriorContext)
	var matched protocol.MemoryArchiveRange
	count := 0
	for search := 0; search <= len(combined)-len(quote); {
		rel := strings.Index(combined[search:], quote)
		if rel < 0 {
			break
		}
		idx := search + rel
		search = idx + 1
		pos := idx - priorLen
		if pos+len(quote) <= 0 || pos >= len(w.Text) {
			continue
		}
		absStart := w.Offset + int64(pos)
		absEnd := absStart + int64(len(quote))
		if len(w.Changes) > 0 && !overlapsUploadChange(absStart, absEnd, w.Changes) {
			continue
		}
		matched = protocol.MemoryArchiveRange{Start: absStart, End: absEnd}
		count++
		if count > 1 {
			return nil
		}
	}
	if count == 1 {
		return &matched
	}
	return nil
}

func (w archiveWindow) needsAccounting() bool {
	if len(w.Sections) < 2 || len(w.Changes) > 0 {
		return false
	}
	for _, s := range w.Sections {
		if s.Heading != "" || s.LastLine > s.FirstLine {
			return true
		}
	}
	return false
}

// The independent reviewer sees only the material on the citation's side of
// neighboring headings, even when the raw byte-radius excerpt spans activities.
func archiveCitationContext(fragment, quote string) string {
	start := strings.Index(fragment, quote)
	if start < 0 {
		return ""
	}
	left, right, offset := 0, len(fragment), 0
	var outline archiveOutline
	for line := range strings.SplitAfterSeq(fragment, "\n") {
		if outline.line(line) {
			switch {
			case offset <= start:
				left = offset
			case offset < start+len(quote):
				return ""
			default:
				right = offset
				return fragment[left:right]
			}
		}
		offset += len(line)
	}
	return fragment[left:right]
}

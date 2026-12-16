package daemon

import (
	"regexp"
	"strconv"
	"strings"
)

// Line numbers belong to this tool input, never to prior_context or another
// file. The provider-supplied path is only compared; it is never opened.
var citationLines = regexp.MustCompile(`^,[ \t]*lines?[ \t]+([1-9][0-9]{0,6})[ \t]*-[ \t]*([1-9][0-9]{0,6})$`)

func (w archiveWindow) lineCitation(ref string) string {
	lines := strings.SplitAfter(w.Text, "\n")
	first, last := 0, 0
	if value, ok := strings.CutPrefix(ref, "原文："); ok {
		quote := strings.TrimSpace(value)
		if quote == "" {
			return ""
		}
		// Some providers label a verbatim source line. Accept only the entire
		// line; never align paraphrases, partial quotations or punctuation.
		for i, line := range lines {
			if strings.TrimSpace(line) == quote {
				first, last = i+1, i+1
				break
			}
		}
		if first == 0 {
			return ""
		}
	} else {
		target, ok := strings.CutPrefix(ref, "source_path:")
		if !ok || w.Path == "" {
			return ""
		}
		tail, ok := strings.CutPrefix(strings.TrimLeft(target, " \t"), w.Path)
		if !ok {
			return ""
		}
		m := citationLines.FindStringSubmatch(tail)
		if m == nil {
			return ""
		}
		first, _ = strconv.Atoi(m[1])
		last, _ = strconv.Atoi(m[2])
	}
	if first > last || last > len(lines) || first == 1 && w.Offset != 0 && !w.firstLineWhole || last == len(lines) && !w.lastLineWhole {
		return ""
	}
	for _, section := range w.Sections {
		if section.FirstLine > first || last > section.LastLine {
			continue
		}
		span := lines[first-1 : last]
		for _, line := range span {
			if strings.TrimSpace(line) == "" {
				return ""
			} // includes rows hidden by the structured projection
		}
		raw := strings.Join(span, "")
		quote := strings.TrimSpace(raw)
		source := w.PriorContext + w.Text
		if quote == "" || strings.Index(source, quote) != strings.LastIndex(source, quote) {
			return ""
		}
		if len(w.Changes) > 0 {
			pos := w.Offset + int64(strings.Index(raw, quote))
			for _, line := range lines[:first-1] {
				pos += int64(len(line))
			}
			for _, r := range w.Changes {
				if pos < r.End && pos+int64(len(quote)) > r.Start {
					return quote
				}
			}
			return ""
		}
		return quote
	}
	return ""
}

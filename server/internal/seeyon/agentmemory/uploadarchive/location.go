package uploadarchive

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"sort"
	"strings"
)

// Location describes the source around a citation, never a model-supplied key.
// Ambiguous citations cannot identify a single occurrence in this document.
type Location struct {
	Heading     string
	Unit        string
	ExplicitKey string
	Start, End  int64
	Ambiguous   bool
	SingleUnit  bool
}

type sourceLine struct {
	start, end           int64
	heading, explicitKey string
	text                 string
}

func (a *Archive) Locate(ctx context.Context, name string, quotes []string, ranges []ByteRange, visit func(Location)) (map[string]Location, error) {
	all, err := a.LocateAll(ctx, name, quotes, ranges, visit)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Location, len(all))
	for quote, list := range all {
		if len(list) == 1 {
			out[quote] = list[0]
		} else if len(list) > 1 {
			first := list[0]
			first.Ambiguous = true
			first.SingleUnit = false
			out[quote] = first
		}
	}
	return out, nil
}

const maxTrackedLocations = 64

func (a *Archive) LocateAll(ctx context.Context, name string, quotes []string, ranges []ByteRange, visit func(Location)) (map[string][]Location, error) {
	f := a.files[name]
	if f == nil {
		return nil, ErrMissing
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	buf := bufio.NewReaderSize(newBoundedReader(ctx, r, maxEntryUncompressedBytes), scanBytes)
	out := map[string][]Location{}
	unique := map[string]bool{}
	longest := 0
	for _, q := range quotes {
		if q == "" || len(q) > maxEvidenceBytes {
			return nil, ErrEvidence
		}
		unique[q] = true
		longest = max(longest, len(q))
	}
	var headings [6]string
	var lines []sourceLine
	var tail []byte
	var offset int64
	var heading, explicitKey string
	continuation := false
	// Only a unique source-authored section with one content line may name
	// an otherwise rewritten rule. On very large outlines retain exact citation
	// matching but stop certifying additional section identities.
	type sectionCount struct{ headings, lines int }
	sections := make(map[string]sectionCount)
	const maxIndexedSections = 8192
	for {
		fragment, e := buf.ReadSlice('\n')
		if e != nil && e != io.EOF && e != bufio.ErrBufferFull {
			return nil, e
		}
		if len(fragment) == 0 {
			break
		}
		complete := !continuation && e != bufio.ErrBufferFull
		line := sourceLine{start: offset, end: offset + int64(len(fragment)), heading: heading, explicitKey: explicitKey}
		if complete {
			text := strings.TrimSpace(string(fragment))
			if level, title := headingLine(text); level != 0 {
				headings[level-1] = title
				for i := level; i < len(headings); i++ {
					headings[i] = ""
				}
				hash := sha256.Sum256([]byte(strings.Join(headings[:], "\x00")))
				heading = hex.EncodeToString(hash[:])
				explicitKey = ""
				if old, tracked := sections[heading]; tracked || len(sections) < maxIndexedSections {
					old.headings++
					sections[heading] = old
				}
			} else if count, ok := sections[heading]; ok && text != "" {
				count.lines++
				sections[heading] = count
			}
			// This identity is opt-in metadata authored in the source document.
			// Ordinary labels and generated titles do not establish rule identity.
			for _, prefix := range []string{"Rule-ID:", "Experience-ID:", "经验编号：", "规则编号："} {
				if after, ok := strings.CutPrefix(text, prefix); ok {
					key := strings.TrimSpace(after)
					if len(key) > 0 && len(key) <= 100 && !strings.ContainsAny(key, " \t") {
						explicitKey = key
					}
					break
				}
			}
			line.heading, line.explicitKey = heading, explicitKey
			if len(fragment) <= 8192 {
				line.text = string(fragment)
			}
		}
		if !complete {
			if count, ok := sections[heading]; ok {
				count.lines += 2
				sections[heading] = count
			}
		}
		if visit != nil && line.text != "" {
			visit(Location{Heading: line.heading, ExplicitKey: line.explicitKey, Unit: strings.TrimSpace(line.text), Start: line.start, End: line.end})
		}
		lines = append(lines, line)
		window := append(tail, fragment...)
		base := offset - int64(len(tail))
		for quote := range unique {
			matches := out[quote]
			if len(matches) == 1 && matches[0].Ambiguous {
				continue
			}
			for pos := 0; pos < len(window); {
				n := bytes.Index(window[pos:], []byte(quote))
				if n < 0 {
					break
				}
				start := base + int64(pos+n)
				end := start + int64(len(quote))
				pos += n + 1
				if end <= offset || !locationOverlaps(start, end, ranges) {
					continue
				}
				if len(matches) >= maxTrackedLocations {
					first := matches[0]
					first.Ambiguous = true
					first.SingleUnit = false
					out[quote] = []Location{first}
					break
				}
				loc := Location{Start: start, End: end}
				var unit strings.Builder
				good := true
				for _, l := range lines {
					if l.end <= start || l.start >= end {
						continue
					}
					if l.start <= start {
						loc.Heading = l.heading
						loc.ExplicitKey = l.explicitKey
					}
					if l.text == "" || loc.Heading != l.heading || unit.Len()+len(l.text) > 8192 {
						good = false
						break
					}
					unit.WriteString(l.text)
				}
				if good {
					loc.Unit = strings.TrimSpace(unit.String())
				}
				matches = append(matches, loc)
				out[quote] = matches
			}
		}
		offset = line.end
		keep := min(longest-1, len(window))
		if keep > 0 {
			tail = append([]byte(nil), window[len(window)-keep:]...)
		} else {
			tail = nil
		}
		for len(lines) > 0 && lines[0].end <= offset-int64(keep) {
			lines = lines[1:]
		}
		continuation = e == bufio.ErrBufferFull
		if e == io.EOF {
			break
		}
	}
	for quote, list := range out {
		for i, l := range list {
			n := sections[l.Heading]
			level, _ := headingLine(l.Unit)
			l.SingleUnit = !l.Ambiguous && n.headings == 1 && n.lines == 1 && level == 0 && l.Unit != "" && !strings.Contains(l.Unit, "\n")
			list[i] = l
		}
		out[quote] = list
	}
	return out, nil
}

// MatchLocationInSpan resolves occurrences contained within span.
func MatchLocationInSpan(list []Location, span ByteRange) (Location, bool) {
	var matched Location
	count := 0
	for _, l := range list {
		if l.Ambiguous {
			return l, true
		}
		if l.Start >= span.Start && l.End <= span.End {
			if count == 0 {
				matched = l
			}
			count++
		}
	}
	if count == 0 {
		return Location{}, false
	}
	if count > 1 {
		matched.Ambiguous = true
		matched.SingleUnit = false
	}
	return matched, true
}

// MatchLocationInSection resolves occurrences belonging to section.
func MatchLocationInSection(list []Location, section string) (Location, bool) {
	var matched Location
	count := 0
	for _, l := range list {
		if l.Ambiguous {
			return l, true
		}
		if l.Heading == section {
			if count == 0 {
				matched = l
			}
			count++
		}
	}
	if count == 0 {
		return Location{}, false
	}
	if count > 1 {
		matched.Ambiguous = true
		matched.SingleUnit = false
	}
	return matched, true
}

func headingLine(text string) (int, string) {
	n := len(text) - len(strings.TrimLeft(text, "#"))
	if n < 1 || n > 6 || n >= len(text) || (text[n] != ' ' && text[n] != '\t') {
		return 0, ""
	}
	return n, strings.TrimSpace(text[n:])
}

func locationOverlaps(start, end int64, ranges []ByteRange) bool {
	if len(ranges) == 0 {
		return true
	}
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].End > start })
	return i < len(ranges) && ranges[i].Start < end
}

package uploadarchive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"
)

// FileStamp contains only hashes and offsets. The compressed fingerprint
// remains comparable if an optional text index was not produced on one side.
type FileStamp struct {
	Digest     string      `json:"hash"`
	TextDigest string      `json:"text_hash,omitempty"`
	Lines      []LineStamp `json:"lines,omitempty"`
}

func (f FileStamp) Equal(other FileStamp) bool {
	return f.Digest == other.Digest || (f.TextDigest != "" && f.TextDigest == other.TextDigest)
}

type LineStamp struct {
	Hash string `json:"h"`
	End  int64  `json:"e"`
}

type Manifest map[string]FileStamp

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (a *Archive) Manifest(ctx context.Context) (Manifest, error) {
	stamps := make(Manifest, len(a.paths))
	// Resolution budgets bound manifest size/work, never upload admission.
	remaining, lines := uint64(4<<20), 8192
	for _, name := range a.paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f := a.files[name]
		r, err := f.OpenRaw()
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		fmt.Fprintf(h, "%d/%d/%d/", f.Method, f.UncompressedSize64, f.CRC32)
		if _, err = io.Copy(h, contextReader{ctx, r}); err != nil {
			return nil, err
		}
		stamp := FileStamp{Digest: hex.EncodeToString(h.Sum(nil))}
		if f.UncompressedSize64 <= 128<<10 && f.UncompressedSize64 <= remaining {
			remaining -= f.UncompressedSize64
			raw, err := f.Open()
			if err != nil {
				stamps[name] = stamp
				continue
			}
			b, err := io.ReadAll(io.LimitReader(contextReader{ctx, raw}, int64(f.UncompressedSize64)+1))
			raw.Close()
			// A corrupt or unreadable member must not block the runtime from
			// reviewing other sources. Its compressed digest still identifies it.
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil && uint64(len(b)) == f.UncompressedSize64 {
				stamp.TextDigest = hashBytes(b)
				n := bytes.Count(b, []byte{'\n'}) + 1
				if len(b) > 0 && n <= 2048 && n <= lines {
					lines -= n
					stamp.Lines = sourceLines(b)
				}
			}
		}
		stamps[name] = stamp
	}
	return stamps, nil
}

// Heading scope is part of a line's identity: renaming an activity must
// invalidate its paragraphs even when the wording under the heading is identical.
func sourceLines(body []byte) []LineStamp {
	var out []LineStamp
	var end int64
	var headings [6]string
	scope := ""
	for len(body) > 0 {
		i := bytes.IndexByte(body, '\n')
		if i < 0 {
			i = len(body)
		} else {
			i++
		}
		line := body[:i]
		level := 0
		for level < len(line) && level < 6 && line[level] == '#' {
			level++
		}
		if level > 0 && level < len(line) && (line[level] == ' ' || line[level] == '\t') {
			headings[level-1] = hashBytes(bytes.TrimSpace(line))
			clear(headings[level:])
			scope = strings.Join(headings[:level], "/")
		}
		h := sha256.New()
		io.WriteString(h, scope)
		h.Write([]byte{0})
		h.Write(line)
		end += int64(i)
		out = append(out, LineStamp{hex.EncodeToString(h.Sum(nil)), end})
		body = body[i:]
	}
	return out
}

func (a *Archive) PathKey() string {
	h := sha256.New()
	for _, p := range a.paths {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(p)))
		h.Write(n[:])
		io.WriteString(h, p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Renames with changed contents need a common rooted source tree plus
// independently unchanged documents. Flat generic packages stay separate.
func (current Manifest) SameTree(previous Manifest) bool {
	if len(current) != len(previous) || len(current) == 0 {
		return false
	}
	common := map[string]bool{}
	root := ""
	rooted := true
	equal := 0
	for path, stamp := range current {
		prev, ok := previous[path]
		if !ok {
			return false
		}
		first, _, sub := strings.Cut(path, "/")
		if !sub || root != "" && root != first {
			rooted = false
		}
		root = first
		if stamp.Equal(prev) {
			equal++
			common[stamp.Digest] = true
		}
	}
	return equal == len(current) || (rooted && len(common) >= 2 && equal*2 > len(current))
}

// Use unique common lines as stable boundaries, in their original order.
// Within each gap a common prefix and suffix also identify repeated lines.
func (next FileStamp) ChangedRanges(old FileStamp) []ByteRange {
	if len(next.Lines) == 0 || len(old.Lines) == 0 {
		return nil
	}
	type point struct{ n, o int }
	positions := func(lines []LineStamp) map[string]int {
		m := make(map[string]int, len(lines))
		for i, l := range lines {
			if _, found := m[l.Hash]; found {
				m[l.Hash] = -1
			} else {
				m[l.Hash] = i
			}
		}
		return m
	}
	oi, ni := positions(old.Lines), positions(next.Lines)
	// Longest increasing subsequence of unique matches avoids treating
	// reordered source fragments as interchangeable positions.
	var candidates []point
	var tails, parents []int
	for n, l := range next.Lines {
		o, found := oi[l.Hash]
		if !found || o < 0 || ni[l.Hash] < 0 {
			continue
		}
		k := sort.Search(len(tails), func(i int) bool { return candidates[tails[i]].o >= o })
		parent := -1
		if k > 0 {
			parent = tails[k-1]
		}
		parents = append(parents, parent)
		candidates = append(candidates, point{n, o})
		idx := len(candidates) - 1
		if k == len(tails) {
			tails = append(tails, idx)
		} else {
			tails[k] = idx
		}
	}
	anchors := make([]point, len(tails), len(tails)+1)
	if len(tails) > 0 {
		i := tails[len(tails)-1]
		for j := len(anchors) - 1; j >= 0; j-- {
			anchors[j] = candidates[i]
			i = parents[i]
		}
	}
	anchors = append(anchors, point{len(next.Lines), len(old.Lines)})
	var result []ByteRange
	n, o := 0, 0
	for _, a := range anchors {
		stopN, stopO := a.n, a.o
		for n < stopN && o < stopO && next.Lines[n].Hash == old.Lines[o].Hash {
			n++
			o++
		}
		for n < stopN && o < stopO && next.Lines[stopN-1].Hash == old.Lines[stopO-1].Hash {
			stopN--
			stopO--
		}
		if n != stopN || o != stopO {
			if n == stopN { // Deleted lines have no byte range of their own.
				if stopN < len(next.Lines) {
					stopN++
				} else {
					n--
				}
			}
			var start int64
			if n > 0 {
				start = next.Lines[n-1].End
			}
			end := next.Lines[stopN-1].End
			if len(result) > 0 && result[len(result)-1].End >= start {
				result[len(result)-1].End = max(result[len(result)-1].End, end)
			} else {
				result = append(result, ByteRange{Start: start, End: end})
			}
		}
		n, o = a.n+1, a.o+1
	}
	return result
}

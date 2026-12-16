// Package uploadarchive exposes an uploaded retrospective as an immutable,
// read-only ZIP. An entry name is an archive identifier, never a host path.
package uploadarchive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/seeyon/privatescan"
	"github.com/multica-ai/multica/server/pkg/redact"
)

const (
	MaxUploadBytes              = 1 << 20
	MaxArchiveEntries           = 1024
	MaxEntryUncompressedBytes   = 16 << 20
	MaxArchiveUncompressedBytes = 32 << 20
	MaxWindowBytes              = 64 << 10
	maxEvidenceBytes            = 1600
	contextBytes                = 1024
	scanBytes                   = 32 << 10
)

var maxEntryUncompressedBytes int64 = MaxEntryUncompressedBytes

var (
	ErrInvalid         = errors.New("invalid experience archive")
	ErrTooLarge        = errors.New("experience archive exceeds upload limit")
	ErrTooManyEntries  = fmt.Errorf("%w: too many entries", ErrTooLarge)
	ErrEntryTooLarge   = fmt.Errorf("%w: entry uncompressed size exceeded", ErrTooLarge)
	ErrArchiveTooLarge = fmt.Errorf("%w: archive uncompressed size exceeded", ErrTooLarge)
	ErrMissing         = errors.New("archive source not found")
	ErrNotText         = errors.New("source is not UTF-8 text")
	ErrPrivate         = errors.New("source contains credentials")
	ErrWindow          = errors.New("invalid archive read window")
	ErrEvidence        = errors.New("source does not support the quotation")
)

type Archive struct {
	files map[string]*zip.File
	paths []string
}

// Open checks directory metadata only. The caller must keep raw immutable for
// the lifetime of the archive. No entry is inflated to accept an upload.
func Open(raw []byte) (*Archive, error) {
	if len(raw) > MaxUploadBytes {
		return nil, ErrTooLarge
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, ErrInvalid
	}
	if len(z.File) > MaxArchiveEntries {
		return nil, ErrTooManyEntries
	}
	a := &Archive{files: make(map[string]*zip.File)}
	names := make(map[string]bool)
	type span struct{ start, end int64 }
	var spans []span
	var totalUncompressed uint64
	for _, f := range z.File {
		name := strings.TrimSuffix(f.Name, "/")
		if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 || names[name] || f.Flags&1 != 0 {
			return nil, ErrInvalid
		}
		if sensitive(name) {
			return nil, ErrInvalid
		}
		names[name] = true
		if typ := f.Mode().Type(); typ != 0 && typ != fs.ModeDir {
			return nil, ErrInvalid
		}
		if f.Mode().IsDir() {
			if f.UncompressedSize64 != 0 {
				return nil, ErrInvalid
			}
			continue
		}
		if f.Method != zip.Store && f.Method != zip.Deflate {
			return nil, ErrInvalid
		}
		if f.UncompressedSize64 > uint64(maxEntryUncompressedBytes) {
			return nil, ErrEntryTooLarge
		}
		if totalUncompressed > MaxArchiveUncompressedBytes-f.UncompressedSize64 {
			return nil, ErrArchiveTooLarge
		}
		totalUncompressed += f.UncompressedSize64
		start, e := f.DataOffset()
		if e != nil || start < 0 || start > int64(len(raw)) || f.CompressedSize64 > uint64(int64(len(raw))-start) {
			return nil, ErrInvalid
		}
		if f.CompressedSize64 > 0 {
			spans = append(spans, span{start, start + int64(f.CompressedSize64)})
		}
		a.files[name] = f
		a.paths = append(a.paths, name)
	}
	if len(a.paths) == 0 {
		return nil, ErrInvalid
	}
	// Multiple names must not amplify a single compressed byte range.
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	for i := 1; i < len(spans); i++ {
		if spans[i].start < spans[i-1].end {
			return nil, ErrInvalid
		}
	}
	sort.Strings(a.paths)
	for _, name := range a.paths {
		prefix := name + "/"
		i := sort.SearchStrings(a.paths, prefix)
		if i < len(a.paths) && strings.HasPrefix(a.paths[i], prefix) {
			return nil, ErrInvalid
		}
	}
	return a, nil
}

// Paths includes nested folders and every regular entry regardless of extension.
func (a *Archive) Paths() []string { return slices.Clone(a.paths) }

// EntrySize returns the uncompressed UTF-8 byte length declared for name.
func (a *Archive) EntrySize(name string) (int64, bool) {
	f := a.files[name]
	if f == nil || f.UncompressedSize64 > uint64(maxEntryUncompressedBytes) {
		return 0, false
	}
	return int64(f.UncompressedSize64), true
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

type boundedReader struct {
	r         io.Reader
	remaining int64
}

func newBoundedReader(ctx context.Context, r io.Reader, limit int64) *boundedReader {
	return &boundedReader{r: contextReader{ctx, r}, remaining: limit}
}

func (b *boundedReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return b.r.Read(p)
	}
	if b.remaining <= 0 {
		var probe [1]byte
		n, err := b.r.Read(probe[:])
		if n > 0 {
			return 0, ErrEntryTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.r.Read(p)
	b.remaining -= int64(n)
	return n, err
}

// ReadWindow uses byte offsets. Returned text always ends at a rune boundary;
// offset+len(text) is the start of the next window. The model can page through
// large documents without any per-document limit or persistent extraction.
func (a *Archive) ReadWindow(ctx context.Context, path string, offset int64, maxBytes int) ([]byte, bool, error) {
	b, _, eof, err := a.readWindow(ctx, path, offset, maxBytes, false)
	return b, eof, err
}

func (a *Archive) readWindow(ctx context.Context, path string, offset int64, maxBytes int, alignStart bool) ([]byte, int64, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, offset, false, err
	}
	f := a.files[path]
	if f == nil {
		return nil, offset, false, ErrMissing
	}
	if offset > maxEntryUncompressedBytes {
		return nil, offset, false, ErrTooLarge
	}
	if offset < 0 || uint64(offset) > f.UncompressedSize64 || maxBytes <= 0 {
		return nil, offset, false, ErrWindow
	}
	length := min(maxBytes, MaxWindowBytes)
	rc, err := f.Open()
	if err != nil {
		return nil, offset, false, ErrInvalid
	}
	defer rc.Close()
	r := newBoundedReader(ctx, rc, maxEntryUncompressedBytes)
	if _, err = io.CopyN(io.Discard, r, offset); err != nil {
		return nil, offset, false, err
	}
	data, err := io.ReadAll(io.LimitReader(r, int64(length)+1))
	if err != nil {
		return nil, offset, false, err
	}
	if alignStart {
		// A byte-based context margin can land inside a valid multibyte rune.
		for len(data) > 0 && length > 0 && !utf8.RuneStart(data[0]) {
			data = data[1:]
			offset++
			length--
		}
	}
	if len(data) > 0 && (length <= 0 || (offset > 0 && !utf8.RuneStart(data[0]))) {
		return nil, offset, false, ErrWindow
	}
	eof := len(data) <= length
	if !eof {
		data = data[:length]
	}
	end, err := textPrefix(data, eof)
	if err != nil {
		return nil, offset, false, err
	}
	if end == 0 && len(data) > 0 {
		return nil, offset, false, ErrWindow
	}
	return data[:end], offset, eof, nil
}

// textPrefix validates complete runes and leaves at most three pending bytes
// for the next chunk. Reject binary data even if it has a misleading extension.
func textPrefix(data []byte, final bool) (int, error) {
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && size == 1 {
			if !final && !utf8.FullRune(data[i:]) {
				return i, nil
			}
			return 0, ErrNotText
		}
		if unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t' {
			return 0, ErrNotText
		}
		i += size
	}
	return len(data), nil
}

// Before exposing any selected window to a provider, scan the selected file for
// credentials including those outside that window. This also checks text format
// and CRC. A runtime browser may cache the result for this immutable archive.
func (a *Archive) CheckReadable(ctx context.Context, path string) error {
	_, err := a.scan(ctx, path, nil, true, nil)
	return err
}

func sensitive(value string) bool {
	finding := privatescan.ScanText(value)
	return (finding != "" && finding != "personal_absolute_path") || redact.Text(value) != value
}

// VerifyAll streams only cited files, once per file even for multiple quotes.
// The ZIP reader validates declared length and CRC on reaching EOF.
func (a *Archive) VerifyAll(ctx context.Context, byPath map[string][]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for name, quotes := range byPath {
		if _, err := a.scan(ctx, name, quotes, false, nil); err != nil {
			return err
		}
	}
	return nil
}

// EvidenceContexts resolves all excerpts from one source in a single pass.
// ErrEvidence can accompany a partial result only after the complete source has
// passed integrity and text checks. The runtime can review the supported subset.
func (a *Archive) EvidenceContexts(ctx context.Context, path string, quotes []string) (map[string]string, error) {
	return a.scan(ctx, path, quotes, false, nil)
}

// ByteRange is a half-open interval in the uncompressed UTF-8 source.
type ByteRange struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

// ValidRanges checks the offsets against the archive's directory without inflating it.
func (a *Archive) ValidRanges(name string, ranges []ByteRange) bool {
	f := a.files[name]
	if f == nil {
		return false
	}
	var end int64
	for _, span := range ranges {
		if span.Start < end || span.Start >= span.End || uint64(span.End) > f.UncompressedSize64 {
			return false
		}
		end = span.End
	}
	return true
}

// EvidenceContextsInRanges verifies a quote against an occurrence overlapping an
// edited region. The same quote elsewhere in the document does not prove this edit.
// A nil range list allows the whole path; an explicit empty list allows no quotes.
func (a *Archive) EvidenceContextsInRanges(ctx context.Context, path string, quotes []string, ranges []ByteRange) (map[string]string, error) {
	if !a.ValidRanges(path, ranges) {
		return nil, ErrWindow
	}
	return a.scan(ctx, path, quotes, false, ranges)
}

func quoteIndex(window []byte, origin int64, quote string, ranges []ByteRange) int {
	q := []byte(quote)
	if ranges == nil {
		return bytes.Index(window, q)
	}
	first := sort.Search(len(ranges), func(i int) bool { return ranges[i].End > origin })
	for _, r := range ranges[first:] {
		if r.Start >= origin+int64(len(window)) {
			break
		}
		// A match can start before the changed bytes and end after them.
		left := max(int64(0), r.Start-origin-int64(len(q))+1)
		right := min(int64(len(window)), min(int64(len(window)), r.End-origin)+int64(len(q))-1)
		if i := bytes.Index(window[left:right], q); i >= 0 {
			return int(left) + i
		}
	}
	return -1
}

func (a *Archive) scan(ctx context.Context, name string, quotes []string, inspectCredentials bool, ranges []ByteRange) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := a.files[name]
	if f == nil {
		return nil, ErrMissing
	}
	if len(quotes) == 0 && !inspectCredentials {
		return nil, ErrEvidence
	}
	longest := 0
	for _, q := range quotes {
		if q == "" || !utf8.ValidString(q) || len(q) > maxEvidenceBytes {
			return nil, ErrEvidence
		}
		longest = max(longest, len(q))
	}
	rc, err := f.Open()
	if err != nil {
		return nil, ErrInvalid
	}
	defer rc.Close()
	reader := newBoundedReader(ctx, rc, maxEntryUncompressedBytes)
	found := make(map[string]string, len(quotes))
	overlap := longest + 2*contextBytes
	buf := make([]byte, scanBytes+overlap+utf8.UTFMax)
	var kept, pending int
	var total int64
	for {
		n, readErr := reader.Read(buf[kept : kept+scanBytes])
		if readErr != nil && readErr != io.EOF {
			return nil, readErr
		}
		origin := total - int64(kept)
		total += int64(n)
		window := buf[:kept+n]
		last := readErr == io.EOF
		newText := window[kept-pending:]
		end, err := textPrefix(newText, last)
		if err != nil {
			return nil, err
		}
		pending = len(newText) - end
		if inspectCredentials {
			// The retained overlap lets a token prefix, assignment or value straddle
			// a read boundary. Drop only an incomplete leading UTF-8 rune in overlap.
			safe := window[:len(window)-pending]
			for len(safe) > 0 && !utf8.RuneStart(safe[0]) {
				safe = safe[1:]
			}
			if sensitive(string(safe)) {
				return nil, ErrPrivate
			}
		}
		for _, quote := range quotes {
			if _, ok := found[quote]; ok {
				continue
			}
			i := quoteIndex(window, origin, quote, ranges)
			if i < 0 || (!last && i+len(quote)+contextBytes > len(window)) {
				continue
			}
			left, right := max(0, i-contextBytes), min(len(window)-pending, i+len(quote)+contextBytes)
			for left < i && !utf8.RuneStart(window[left]) {
				left++
			}
			for right > i+len(quote) && right < len(window) && !utf8.RuneStart(window[right]) {
				right--
			}
			found[quote] = string(window[left:right])
		}
		if last {
			break
		}
		kept = min(overlap, len(window))
		copy(buf, window[len(window)-kept:])
	}
	for _, q := range quotes {
		if _, ok := found[q]; !ok {
			return found, ErrEvidence
		}
	}
	return found, nil
}

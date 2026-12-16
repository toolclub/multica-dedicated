package uploadarchive

import (
	"context"
	"sort"
)

// ReadChangedWindow reads only modified intervals plus a small context margin.
// Starting at zero seeks to the first relevant region. The returned cursor
// skips unchanged gaps and always refers to bytes in the original file.
func (a *Archive) ReadChangedWindow(ctx context.Context, name string, offset int64, maxBytes int, edits []ByteRange) (data []byte, start, next int64, eof bool, err error) {
	if edits == nil {
		data, eof, err = a.ReadWindow(ctx, name, offset, maxBytes)
		return data, offset, offset + int64(len(data)), eof, err
	}
	if offset < 0 || maxBytes <= 0 || !a.ValidRanges(name, edits) {
		return nil, offset, offset, false, ErrWindow
	}
	i := sort.Search(len(edits), func(i int) bool { return edits[i].End > offset-contextBytes })
	if i == len(edits) {
		return nil, offset, offset, true, nil
	}
	left := max(int64(0), edits[i].Start-contextBytes)
	start = max(offset, left)
	end := edits[i].End + contextBytes
	// Separate edits can have overlapping context margins. Read their union.
	for i++; i < len(edits) && edits[i].Start-contextBytes <= end; i++ {
		end = edits[i].End + contextBytes
	}
	length := min(int64(maxBytes), end-start)
	data, aligned, eof, err := a.readWindow(ctx, name, start, int(length), start == left)
	if err != nil {
		return nil, start, start, false, err
	}
	next = aligned + int64(len(data))
	// The last context byte can split a rune. A following window may omit
	// these trailing context bytes; all changed bytes have already been read.
	if !eof && end-start <= int64(maxBytes) {
		eof = i == len(edits)
		if !eof {
			next = max(end, edits[i].Start-contextBytes)
		}
	}
	return data, aligned, next, eof, nil
}

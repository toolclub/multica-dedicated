package uploadarchive

import "time"

const ReviewWindowBytes = 4 << 10

// ReviewBudget uses central-directory lengths and the requested edit ranges.
// Keep estimation independent of decompression, model output and document type.
func (a *Archive) ReviewBudget(paths []string, ranges map[string][]ByteRange) time.Duration {
	if paths == nil {
		paths = a.paths
	}
	const maxWindows = 56 // 2 minutes + 56 x 30 seconds = 30 minutes.
	windows := 0
	add := func(bytes uint64) {
		if bytes == 0 {
			return
		}
		windows += int(min(uint64(maxWindows), 1+(bytes-1)/ReviewWindowBytes))
	}
	for _, name := range paths {
		f := a.files[name]
		if f == nil {
			continue
		}
		edits := ranges[name]
		size := f.UncompressedSize64
		if len(edits) == 0 {
			add(size)
		} else {
			// Merge overlapping context margins as ReadChangedWindow does.
			var left, right uint64
			for _, edit := range edits {
				start := uint64(max(int64(0), edit.Start-contextBytes))
				end := min(size, uint64(edit.End)+contextBytes)
				if start > right {
					add(right - left)
					left = start
				}
				right = max(right, end)
			}
			add(right - left)
		}
		if windows >= maxWindows {
			return 30 * time.Minute
		}
	}
	return max(8*time.Minute, 2*time.Minute+time.Duration(windows)*30*time.Second)
}

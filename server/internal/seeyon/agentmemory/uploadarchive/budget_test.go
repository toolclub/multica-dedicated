package uploadarchive

import (
	"archive/zip"
	"testing"
	"time"
)

func TestArchiveReviewBudgetUsesOnlyScopedWindows(t *testing.T) {
	a := &Archive{paths: []string{"long.md", "short.md"}, files: map[string]*zip.File{
		"long.md":  {FileHeader: zip.FileHeader{UncompressedSize64: 1 << 20}},
		"short.md": {FileHeader: zip.FileHeader{UncompressedSize64: 41 * ReviewWindowBytes}},
	}}
	tests := []struct {
		name   string
		paths  []string
		ranges map[string][]ByteRange
		want   time.Duration
	}{
		{"capped full archive", nil, nil, 30 * time.Minute},
		{"only selected source", []string{"short.md"}, nil, 22*time.Minute + 30*time.Second},
		{"one edited line in a huge file", []string{"long.md"}, map[string][]ByteRange{"long.md": {{Start: 600000, End: 600020}}}, 8 * time.Minute},
		{"overlapping margins counted once", []string{"long.md"}, map[string][]ByteRange{"long.md": {{Start: 1024, End: 1024 + 14*ReviewWindowBytes}, {Start: 1025 + 14*ReviewWindowBytes, End: 1026 + 14*ReviewWindowBytes}}}, 9*time.Minute + 30*time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := a.ReviewBudget(tc.paths, tc.ranges); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

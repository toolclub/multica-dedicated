package handler

import "testing"

func TestTruncateRunes(t *testing.T) {
	for _, tt := range []struct {
		limit int
		want  string
	}{
		{-1, "任务🙂信息"},
		{0, "任务🙂信息"},
		{3, "任务🙂"},
		{5, "任务🙂信息"},
		{6, "任务🙂信息"},
	} {
		if got := truncateRunes("任务🙂信息", tt.limit); got != tt.want {
			t.Errorf("limit %d: got %q, want %q", tt.limit, got, tt.want)
		}
	}
}

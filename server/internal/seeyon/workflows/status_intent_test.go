package workflows

import "testing"

func TestPreserveAcceptanceOnlyForLiveCategories(t *testing.T) {
	for status, want := range map[string]bool{
		"started": true, "unstarted": true, "in_progress": true, "backlog": true,
		"done": false, "closed": false, "cancelled": false, "unknown": false,
	} {
		if got := acceptancePreservedInCategory(statusAcceptedPreserved, status); got != want {
			t.Errorf("preserved acceptance in %q = %v, want %v", status, got, want)
		}
	}
}

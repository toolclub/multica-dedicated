package handler

import "testing"

func TestConfinedWorkdirClaimBlockReason(t *testing.T) {
	if got := confinedWorkdirClaimBlockReason("", true); got != "" {
		t.Fatalf("unset workdir was blocked: %q", got)
	}
	if got := confinedWorkdirClaimBlockReason("  ", false); got != "" {
		t.Fatalf("blank workdir was blocked: %q", got)
	}
	if got := confinedWorkdirClaimBlockReason("/work/app", true); got != "" {
		t.Fatalf("capable daemon was blocked: %q", got)
	}
	if got := confinedWorkdirClaimBlockReason("/work/app", false); got == "" {
		t.Fatal("old daemon was allowed to run a confined agent")
	}
}

package agentapps

import (
	"context"
	"testing"
)

func TestForgetWorksWithoutOldRuntimeOrOwnerCredentials(t *testing.T) {
	for _, change := range []string{"offline", "runtime", "owner"} {
		t.Run(change, func(t *testing.T) {
			s, h, repo := setupService()
			connectService(t, s, h)
			a := h.a
			switch change {
			case "offline":
				a.RuntimeOnline = false
			case "runtime":
				a.RuntimeID = "other"
				a.DaemonID = "other"
			case "owner":
				a.OwnerID = "new-owner"
				a.UserID = "new-owner"
			}
			if err := s.Forget(context.Background(), a, "figma", ""); err != nil {
				t.Fatal(err)
			}
			if len(repo.rows) != 0 || h.disconnected.Load() != 0 {
				t.Fatal("forget must only remove server binding")
			}
		})
	}
}
func TestForgetRejectsReadOnlyAndSharedActors(t *testing.T) {
	s, h, repo := setupService()
	connectService(t, s, h)
	a := h.a
	a.CanEdit = false
	if err := s.Forget(context.Background(), a, "figma", ""); err == nil {
		t.Fatal("read-only actor removed binding")
	}
	a = h.a
	a.Foreign = true
	if err := s.Forget(context.Background(), a, "figma", ""); err == nil {
		t.Fatal("shared actor removed binding")
	}
	if len(repo.rows) != 1 {
		t.Fatal("binding changed")
	}
}

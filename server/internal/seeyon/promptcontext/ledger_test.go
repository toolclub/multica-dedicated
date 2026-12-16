package promptcontext

import (
	"strings"
	"testing"
)

func TestLedgerDelivery(t *testing.T) {
	var l Ledger
	scope := Scope{Workspace: "workspace", Session: "thread"}
	turn := l.Begin(scope, true)
	if turn.Block("branch", "main") != "main" {
		t.Fatal("missing initial block")
	}
	turn.Block("apps", "figma")
	turn.Block("workflow", "summary", "round 1")
	l.Finish(scope, scope.Session, true, turn)
	turn = l.Begin(scope, true)
	if turn.Block("branch", "main") != "" || !strings.Contains(turn.Block("apps", ""), "no longer applies") || turn.Block("workflow", "summary", "round 2") == "" {
		t.Fatal("wrong delta")
	}
	l.Finish(scope, scope.Session, false, turn)
	a := l.Begin(scope, true)
	if a.Block("branch", "main") == "" {
		t.Fatal("failed delivery reused")
	}
	b := l.Begin(scope, true)
	l.Finish(scope, scope.Session, true, b)
	l.Finish(scope, scope.Session, true, a)
	if l.Begin(scope, true).Block("branch", "main") == "" {
		t.Fatal("overlap poisoned baseline")
	}
}

func TestFullTurnsMeasureWithoutSessionState(t *testing.T) {
	for range 2 {
		turn := NewFullTurn()
		if turn.ResetRunContext || turn.current != nil {
			t.Fatal("unverified turn acquired session state")
		}
		if got := turn.BlockWithReminder("workflow", "current handoff", "read file"); got != "current handoff" || turn.Bytes["workflow"] != len(got) {
			t.Fatal("incomplete full turn")
		}
		if rev, changed := turn.FileRevision("plan", "plan data"); rev == "" || changed {
			t.Fatal("full snapshot needs its current revision without a delta")
		}
	}
}

func TestUnavailableVerifiedResumeReplacesKnownBaseline(t *testing.T) {
	var ledger Ledger
	scope := Scope{Session: "older"}
	initial := ledger.Begin(scope, true)
	initial.Block("initiator", "Alice")
	ledger.Finish(scope, scope.Session, true, initial)
	fallback := ledger.Begin(scope, false)
	if !fallback.ResetRunContext || fallback.Block("initiator", "Alice") != "Alice" {
		t.Fatal("older fallback reused unverified context")
	}
}

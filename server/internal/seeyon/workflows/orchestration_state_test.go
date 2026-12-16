package workflows

import (
	"errors"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"testing"
)

func TestNodeTransitionMatrix(t *testing.T) {
	states := []string{"unknown", "", NodeWaiting, NodeReady, NodeRunning, NodeReview, NodeAccepted, NodeBlocked, NodeRetired, NodeReleased}
	cases := []struct {
		event NodeEventKind
		from  []string
		to    string
	}{
		{NodeConfirm, []string{""}, NodeWaiting}, {NodeRetire, []string{NodeWaiting, NodeReady, NodeRunning, NodeReview, NodeAccepted, NodeBlocked, NodeReleased}, NodeRetired},
		{NodeReintroduce, []string{NodeRetired}, NodeWaiting},
		{NodeRework, []string{NodeWaiting, NodeReady, NodeRunning, NodeReview, NodeAccepted, NodeBlocked}, NodeWaiting},
		{NodeDepsSatisfied, []string{NodeWaiting, NodeReady}, NodeReady}, {NodeDepsUnsatisfied, []string{NodeWaiting, NodeReady}, NodeWaiting},
		{NodeStartCommitted, []string{NodeReady}, NodeRunning}, {NodeIssueReview, []string{NodeRunning, NodeReview}, NodeReview}, {NodeIssueDone, []string{NodeRunning, NodeReview}, NodeAccepted},
		{NodeAcceptCommitted, []string{NodeReview}, NodeAccepted}, {NodeFollowUpStarted, []string{NodeReview}, NodeRunning},
		{NodeRunFailed, []string{NodeWaiting, NodeReady, NodeRunning, NodeReview, NodeBlocked}, NodeBlocked}, {NodeIssueCancelled, []string{NodeWaiting, NodeReady, NodeRunning, NodeReview, NodeBlocked}, NodeBlocked},
		{NodeIssueDeleted, []string{NodeAccepted, NodeRetired, NodeReleased}, ""}, {NodeRetryRound, []string{NodeBlocked}, NodeReady}, {NodeTakeover, []string{NodeWaiting, NodeReady, NodeBlocked}, NodeReleased}, {NodeTakeoverRequested, []string{NodeWaiting, NodeReady, NodeBlocked}, NodeBlocked}, {NodeTakeoverRetry, []string{NodeBlocked}, NodeBlocked}, {NodeAcceptedChanged, []string{NodeAccepted}, NodeBlocked},
	}
	for _, tc := range cases {
		for _, state := range states {
			t.Run(string(tc.event)+"/"+state, func(t *testing.T) {
				if state == NodeReleased && tc.event == NodeRework {
					before := db.SeeyonWorkflowNode{State: state, Round: 3}
					n, err := NextNode(before, Node{}, NodeEvent{Kind: tc.event})
					if err != nil || n.State != NodeReleased || n.Round != before.Round {
						t.Fatal("rework revoked manual ownership")
					}
					return
				}
				valid := false
				for _, s := range tc.from {
					if state == s {
						valid = true
					}
				}
				n, err := NextNode(db.SeeyonWorkflowNode{State: state, Round: 3}, Node{}, NodeEvent{Kind: tc.event})
				if !valid {
					if err == nil {
						t.Fatal("illegal transition accepted")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				want := tc.to
				if want == "" {
					want = state
				}
				if n.State != want {
					t.Fatalf("state=%s want=%s", n.State, want)
				}
				if tc.event == NodeRework && n.Round != 4 {
					t.Fatal("rework must advance round")
				}
				if tc.event == NodeRetryRound && n.Round != 3 {
					t.Fatal("retry changed round")
				}
			})
		}
	}
}
func TestAgentDoneRequiresAcceptance(t *testing.T) {
	for _, state := range []string{NodeRunning, NodeReview} {
		n, e := NextNode(db.SeeyonWorkflowNode{State: state}, Node{}, NodeEvent{Kind: NodeIssueDone, Agent: true})
		if e != nil || n.State != NodeReview {
			t.Fatalf("%+v %v", n, e)
		}
	}
}
func TestExecutionTransitionMatrix(t *testing.T) {
	cases := []struct {
		from    string
		event   ExecutionEventKind
		to      string
		invalid bool
	}{
		{"", ExecutionConfirm, ExecutionActive, false}, {ExecutionActive, ExecutionPause, ExecutionPaused, false}, {ExecutionCompleted, ExecutionPause, "", true},
		{ExecutionPaused, ExecutionResume, ExecutionActive, false}, {ExecutionCompleted, ExecutionResume, "", true}, {ExecutionActive, ExecutionResume, "", true},
		{ExecutionPaused, ExecutionReplan, ExecutionPaused, false}, {ExecutionCompleted, ExecutionRework, ExecutionActive, false}, {ExecutionPaused, ExecutionRework, ExecutionPaused, false},
		{ExecutionActive, ExecutionAllAccepted, ExecutionCompleted, false}, {ExecutionActive, ExecutionParentClosed, ExecutionPaused, false}, {ExecutionActive, ExecutionParentDeleted, ExecutionPaused, false},
	}
	for _, tc := range cases {
		t.Run(tc.from+"/"+string(tc.event), func(t *testing.T) {
			n, e := NextExecution(db.SeeyonWorkflowExecution{State: tc.from}, ExecutionEvent{Kind: tc.event})
			if tc.invalid {
				if e == nil {
					t.Fatal("illegal transition accepted")
				}
				return
			}
			if e != nil || n.State != tc.to {
				t.Fatalf("%+v %v", n, e)
			}
		})
	}
	for _, e := range []db.SeeyonWorkflowExecution{{State: ExecutionPaused, Reason: "workflow_parent_missing"}, {State: ExecutionPaused}} {
		_, err := NextExecution(e, ExecutionEvent{Kind: ExecutionResume, PlanChanged: true})
		if err == nil {
			t.Fatal("unsafe resume accepted")
		}
	}
}
func TestReleasedDependencyUsesDoneEvidence(t *testing.T) {
	g := Graph{Nodes: []Node{{ID: "a"}, {ID: "b"}}, Edges: []Edge{{Source: "a", Target: "b", Kind: "dependency"}}}
	nodes := []db.SeeyonWorkflowNode{{NodeID: "a", State: NodeReleased, Round: 1, IssueID: uid("00000000-0000-0000-0000-000000000001"), InputRounds: []byte("{}")}}
	f := []db.SeeyonWorkflowExecutionFactsRow{{ID: nodes[0].IssueID, EffectiveStatus: "done"}}
	if ready, _ := dependencyReady(g, nodes, f, "b"); !ready {
		t.Fatal("released done did not satisfy dependency")
	}
	f[0].UnsettledRuns = 1
	if ready, _ := dependencyReady(g, nodes, f, "b"); ready {
		t.Fatal("unsettled released issue satisfied dependency")
	}
	nodes[0].IssueID = uid("")
	nodes[0].AcceptedIssueRevision = 2
	if ready, _ := dependencyReady(g, nodes, nil, "b"); !ready {
		t.Fatal("deleted completed released evidence lost")
	}
}

func TestExecutionRejectsUnknownAndEmptySources(t *testing.T) {
	for _, from := range []string{"", "unknown"} {
		for _, event := range []ExecutionEventKind{ExecutionReplan, ExecutionPause, ExecutionResume, ExecutionRework, ExecutionAllAccepted, ExecutionParentClosed, ExecutionParentDeleted} {
			if _, err := NextExecution(db.SeeyonWorkflowExecution{State: from}, ExecutionEvent{Kind: event}); err == nil {
				t.Fatalf("accepted %s from %q", event, from)
			}
		}
	}
}
func TestAcceptedResultRequiresClosureReworkBeforeRetryOrTakeover(t *testing.T) {
	for _, n := range []db.SeeyonWorkflowNode{{State: NodeBlocked, AcceptedIssueRevision: 7}, {State: NodeBlocked, AcceptedRunID: uid("00000000-0000-0000-0000-000000000001")}} {
		for _, kind := range []NodeEventKind{NodeRetryRound, NodeTakeoverRequested, NodeTakeover} {
			_, err := NextNode(n, Node{}, NodeEvent{Kind: kind})
			var failure *Failure
			if !errors.As(err, &failure) || failure.ErrorCode != "workflow_rework_required" {
				t.Fatalf("accepted result bypassed closure through %s: %v", kind, err)
			}
		}
	}
}

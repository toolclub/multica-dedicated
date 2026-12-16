package workflowcheck

import (
	"strings"
	"testing"
)

func TestReceiptDoesNotPromoteAClaimToAnAcceptedDelivery(t *testing.T) {
	for _, tc := range []struct {
		op          Operation
		state, want string
	}{
		{Operation{Node: "a", Round: 2, Kind: "accept", State: "completed"}, "accepted", "已验收"},
		{Operation{Node: "a", Round: 1, Kind: "accept", State: "completed"}, "accepted", "当前验收未确认"},
		{Operation{Node: "a", Round: 2, Kind: "accept", State: "completed"}, "review", "当前验收未确认"},
		{Operation{Node: "a", Round: 2, Kind: "accept", State: "working"}, "review", "验收已提交，等待生效"},
		{Operation{Node: "a", Round: 2, Kind: "rework", State: "completed"}, "running", "返工已提交"},
		{Operation{Node: "a", Round: 2, Kind: "rework", State: "completed", Amendment: true}, "running", "已保存补充要求"},
	} {
		actual := Readback{Nodes: []Node{{ID: "a", Issue: "id", Identifier: "EX-529", Round: 2, State: tc.state}}, Receipts: []Operation{tc.op}}
		reply := actual.Reply("已记录", "id", false)
		if !strings.Contains(reply, tc.want) || strings.Contains(reply, "已送达") {
			t.Fatalf("unexpected result %s", reply)
		}
	}
}

func TestNoLaunchIsClaimedWhenTheNewProposalWasOnlySaved(t *testing.T) {
	actual := Readback{State: "unconfirmed"}
	if got := actual.Reply("方案已创建", "", true); !strings.Contains(got, "尚未启动") {
		t.Fatal(got)
	}
	if got := actual.Reply("普通讨论", "", false); got != "普通讨论" {
		t.Fatal(got)
	}
}

func TestReviewStatusPrecedesFreeTextAndStaysScoped(t *testing.T) {
	r := Readback{Nodes: []Node{
		{ID: "a", Issue: "a", Identifier: "EX-529", Round: 2, State: "running", Reviewable: true},
		{ID: "b", Issue: "b", Identifier: "EX-538", Round: 2, State: "review"},
		{ID: "c", Issue: "c", Identifier: "EX-540", Round: 2, State: "review"},
	}}
	for _, id := range []string{"", "parent"} {
		reply := r.Reply("已记录并验收", id, false)
		if !strings.HasPrefix(reply, "流程状态 · EX-529 仍待验收；EX-538 仍待验收") || strings.Contains(reply, "EX-540") {
			t.Fatal(reply)
		}
	}
	if reply := r.Reply("已记录", "c", false); !strings.HasPrefix(reply, "流程状态 · EX-540 仍待验收") || strings.Contains(reply, "EX-529") {
		t.Fatal(reply)
	}
	r.Receipts = []Operation{{Kind: "rework", State: "completed", Node: "a", Round: 1, Amendment: true}}
	if reply := r.Reply("已保存", "a", false); !strings.Contains(reply, "第 1 轮") || strings.Contains(reply, "第 2 轮") {
		t.Fatal(reply)
	}
}

func TestReworkReadbackDoesNotBorrowTheLatestRound(t *testing.T) {
	r := Readback{Nodes: []Node{{ID: "a", Issue: "a", Identifier: "EX-529", Round: 3, State: "running"}}}
	for _, round := range []int32{0, 2} {
		r.Receipts = []Operation{{Kind: "rework", Node: "a", State: "completed", Round: round}}
		got := r.Reply("请核查", "a", false)
		if strings.Contains(got, "第 3 轮") || strings.Contains(got, "第 0 轮") || (round == 2 && !strings.Contains(got, "第 2 轮")) {
			t.Fatal(got)
		}
	}
	r.Receipts = nil
	got := r.Reply("已记录并验收", "a", false)
	if !strings.HasPrefix(got, "流程状态 · EX-529 仍在办理中") || !strings.Contains(got, "本次未查到验收或返工回执") {
		t.Fatal(got)
	}
}

// 通知组装的表驱动测试（spec FR10/FR11/FR12 / AC9）。by AI.Coding
package sharing

import (
	"strings"
	"testing"
)

func TestPlanNotifications(t *testing.T) {
	ctx := NotifyContext{
		AgentName:           "ops-platform",
		SourceWorkspaceName: "zhongduanceshibu",
		TargetWorkspaceName: "comi-app",
		SharerName:          "张文俊",
		ReceiverAdmins:      []string{"admin-b"},
		PublisherRecipients: []string{"sharer-1", "admin-a"},
		ChangeKinds:         []string{"variables", "mcp_address"},
	}

	cases := []struct {
		event      Event
		wantTo     []string
		wantMerged bool
	}{
		{EventShareActivated, ctx.ReceiverAdmins, true},
		{EventDefinitionChanged, ctx.ReceiverAdmins, true},
		{EventCredentialSurfaceChanged, ctx.ReceiverAdmins, false},
		{EventShareRemoved, ctx.PublisherRecipients, true},
	}
	for _, tc := range cases {
		t.Run(string(tc.event), func(t *testing.T) {
			plans := PlanNotifications(tc.event, ctx)
			if len(plans) == 0 {
				t.Fatalf("no plan for %s", tc.event)
			}
			for _, p := range plans {
				if p.Mergeable != tc.wantMerged {
					t.Fatalf("%s mergeable = %v, want %v", tc.event, p.Mergeable, tc.wantMerged)
				}
				if len(p.RecipientUsers) != len(tc.wantTo) {
					t.Fatalf("%s recipients = %v, want %v", tc.event, p.RecipientUsers, tc.wantTo)
				}
				if p.Title == "" || p.Body == "" {
					t.Fatalf("%s 通知缺少标题或正文", tc.event)
				}
				// 通知体只能出现智能体、工作区与分享人，不得出现接收方的调用者或任务内容
				for _, forbidden := range []string{"调用者", "task_id", "chat_session", "触发评论"} {
					if strings.Contains(p.Body, forbidden) {
						t.Fatalf("%s 通知体泄漏了接收方内容: %q", tc.event, p.Body)
					}
				}
			}
		})
	}
}

// 成员侧投影的映射表：判定结果 → 三态与可行动原因（契约 7）。 by AI.Coding
package sharing

import (
	"testing"
)

func TestProjectMemberProjection(t *testing.T) {
	cases := []struct {
		name string
		in   Outcome
		want MemberProjection
	}{
		{
			name: "放行即 available",
			in:   Outcome{Allowed: true},
			want: MemberProjection{ShareStatus: MemberStatusAvailable},
		},
		{
			name: "被本区拒绝",
			in:   Outcome{Reason: ReasonShareRejected, MemberVisible: true},
			want: MemberProjection{ShareStatus: MemberStatusRejected, ShareReason: ReasonShareRejected},
		},
		{
			name: "本区策略禁止",
			in:   Outcome{Reason: ReasonPolicyDeny, MemberVisible: true},
			want: MemberProjection{ShareStatus: MemberStatusUnavailable, ShareReason: ReasonPolicyDeny},
		},
		{
			name: "缺变量：给变量名且可自行解决",
			in:   Outcome{Reason: ReasonMissingVariables, Names: []string{"OPS_TOKEN"}, MemberVisible: true, Actionable: true},
			want: MemberProjection{
				ShareStatus:      MemberStatusUnavailable,
				ShareReason:      ReasonMissingVariables,
				ShareReasonNames: []string{"OPS_TOKEN"},
				ShareActionable:  true,
			},
		},
		{
			name: "运行期不可用：不给精确分类",
			in:   Outcome{Reason: ReasonRuntimeUnavailable, PreciseReason: string(RuntimeProviderFailure)},
			want: MemberProjection{ShareStatus: MemberStatusUnavailable, ShareReason: ReasonRuntimeUnavailable},
		},
		{
			name: "内建非分享人：不可用且不给原因",
			in:   Outcome{Reason: ReasonBuiltinNotSharer},
			want: MemberProjection{ShareStatus: MemberStatusUnavailable},
		},
		{
			name: "没有共享记录：不可用且不给原因",
			in:   Outcome{Reason: ReasonShareMissing},
			want: MemberProjection{ShareStatus: MemberStatusUnavailable},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Project(tc.in, "")
			if got.ShareStatus != tc.want.ShareStatus || got.ShareReason != tc.want.ShareReason || got.ShareActionable != tc.want.ShareActionable {
				t.Fatalf("Project(%+v) = %+v, want %+v", tc.in, got, tc.want)
			}
			if len(got.ShareReasonNames) != len(tc.want.ShareReasonNames) {
				t.Fatalf("ReasonNames = %v, want %v", got.ShareReasonNames, tc.want.ShareReasonNames)
			}
			for i := range got.ShareReasonNames {
				if got.ShareReasonNames[i] != tc.want.ShareReasonNames[i] {
					t.Fatalf("ReasonNames = %v, want %v", got.ShareReasonNames, tc.want.ShareReasonNames)
				}
			}
		})
	}
}

// 成员侧不出现精确的运行期分类：额度/密钥异常与离线在成员眼里是同一句话。
func TestProjectDoesNotLeakPreciseRuntimeReason(t *testing.T) {
	got := Project(Outcome{Reason: ReasonRuntimeUnavailable, PreciseReason: string(RuntimeProviderFailure)}, "")
	if got.ShareReason != ReasonRuntimeUnavailable {
		t.Fatalf("成员侧原因 = %q，不得是精确分类", got.ShareReason)
	}
}

// FR9 原因新鲜度：不可用时带上"最近一次相关运行"的时间；available 时不带。
func TestProjectCarriesReasonFreshness(t *testing.T) {
	at := "2026-10-16T07:58:00Z"
	unavailable := Project(Outcome{Reason: ReasonPolicyDeny, MemberVisible: true}, at)
	if unavailable.ShareReasonAt != at {
		t.Fatalf("不可用原因应带时间戳，got %q", unavailable.ShareReasonAt)
	}
	available := Project(Outcome{Allowed: true}, at)
	if available.ShareReasonAt != "" {
		t.Fatalf("可用的智能体不该带原因时间，got %q", available.ShareReasonAt)
	}
	noRuns := Project(Outcome{Reason: ReasonShareRejected}, "")
	if noRuns.ShareReasonAt != "" {
		t.Fatalf("没有相关运行时应留空，got %q", noRuns.ShareReasonAt)
	}
}

// 全局智能体由超管发布到所有工作区，没有共享记录是常态（W4）。
func TestDecideAllowsGlobalAgentWithoutShare(t *testing.T) {
	global := Decide(AdmissionInput{
		Policy:            PolicyAllow,
		AgentIsGlobal:     true,
		CallerWorkspaceID: "ws-recv",
		AgentWorkspaceID:  "ws-src",
	})
	if !global.Allowed {
		t.Fatalf("全局智能体应放行，got %+v", global)
	}
	// 工作区策略仍然优先：禁止就是禁止。
	denied := Decide(AdmissionInput{
		Policy:            PolicyDeny,
		AgentIsGlobal:     true,
		CallerWorkspaceID: "ws-recv",
		AgentWorkspaceID:  "ws-src",
	})
	if denied.Allowed || denied.Reason != ReasonPolicyDeny {
		t.Fatalf("策略禁止应否决全局智能体，got %+v", denied)
	}
}

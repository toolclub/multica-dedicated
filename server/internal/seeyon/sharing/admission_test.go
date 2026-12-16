// 准入判定的表驱动测试（spec FR4/FR5/FR6/FR15）。by AI.Coding
package sharing

import (
	"reflect"
	"testing"
)

func TestDecide(t *testing.T) {
	base := AdmissionInput{
		Policy:            PolicyAllow,
		ShareExists:       true,
		ShareStatus:       StatusActive,
		CallerWorkspaceID: "ws-b",
		AgentWorkspaceID:  "ws-a",
		RuntimeState:      RuntimeOK,
	}
	cases := []struct {
		name string
		in   AdmissionInput
		want Outcome
	}{
		{
			name: "全部条件满足则放行",
			in:   base,
			want: Outcome{Allowed: true},
		},
		{
			name: "本工作区策略禁止时拒绝，且成员看得到原因",
			in:   func() AdmissionInput { v := base; v.Policy = PolicyDeny; return v }(),
			want: Outcome{Allowed: false, Reason: ReasonPolicyDeny, MemberVisible: true},
		},
		{
			name: "共享记录不存在时拒绝",
			in:   func() AdmissionInput { v := base; v.ShareExists = false; return v }(),
			want: Outcome{Allowed: false, Reason: ReasonShareMissing},
		},
		{
			name: "接收方已拒绝时拒绝，成员看得到原因",
			in:   func() AdmissionInput { v := base; v.ShareStatus = StatusRejected; return v }(),
			want: Outcome{Allowed: false, Reason: ReasonShareRejected, MemberVisible: true},
		},
		{
			name: "内建共享仅分享人可用：非分享人被拒且不给成员原因",
			in:   func() AdmissionInput { v := base; v.AgentIsBuiltin = true; v.CallerIsSharer = false; return v }(),
			want: Outcome{Allowed: false, Reason: ReasonBuiltinNotSharer},
		},
		{
			name: "内建共享的分享人可调用",
			in:   func() AdmissionInput { v := base; v.AgentIsBuiltin = true; v.CallerIsSharer = true; return v }(),
			want: Outcome{Allowed: true},
		},
		{
			name: "缺变量时拒绝，带变量名且可行动",
			in:   func() AdmissionInput { v := base; v.MissingVariables = []string{"OPS_TOKEN"}; return v }(),
			want: Outcome{Allowed: false, Reason: ReasonMissingVariables, Names: []string{"OPS_TOKEN"}, MemberVisible: true, Actionable: true},
		},
		{
			name: "发布方运行时离线：成员看通用文案，治理侧拿精确原因",
			in:   func() AdmissionInput { v := base; v.RuntimeState = RuntimeOffline; return v }(),
			want: Outcome{Allowed: false, Reason: ReasonRuntimeUnavailable, PreciseReason: string(RuntimeOffline)},
		},
		{
			name: "发布方模型额度或密钥异常：同上",
			in:   func() AdmissionInput { v := base; v.RuntimeState = RuntimeProviderFailure; return v }(),
			want: Outcome{Allowed: false, Reason: ReasonRuntimeUnavailable, PreciseReason: string(RuntimeProviderFailure)},
		},
		{
			name: "无可用运行时：拒绝",
			in:   func() AdmissionInput { v := base; v.RuntimeState = RuntimeMissing; return v }(),
			want: Outcome{Allowed: false, Reason: ReasonRuntimeUnavailable, PreciseReason: string(RuntimeMissing)},
		},
		{
			name: "同工作区不由本判定管辖（放行）",
			in:   func() AdmissionInput { v := base; v.CallerWorkspaceID = "ws-a"; return v }(),
			want: Outcome{Allowed: true},
		},
		{
			name: "策略取值非法时按允许处理",
			in:   func() AdmissionInput { v := base; v.Policy = "whatever"; return v }(),
			want: Outcome{Allowed: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Decide(tc.in)
			if got.Allowed != tc.want.Allowed || got.Reason != tc.want.Reason ||
				got.MemberVisible != tc.want.MemberVisible || got.Actionable != tc.want.Actionable ||
				got.PreciseReason != tc.want.PreciseReason {
				t.Fatalf("Decide() = %+v, want %+v", got, tc.want)
			}
			if len(tc.want.Names) > 0 && !reflect.DeepEqual(got.Names, tc.want.Names) {
				t.Fatalf("Decide() names = %v, want %v", got.Names, tc.want.Names)
			}
		})
	}
}

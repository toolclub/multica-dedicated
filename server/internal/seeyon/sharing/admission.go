// Package sharing 承载 Seeyon 定制的跨工作区共享治理：准入判定、工作区策略、
// 凭据接触面推导与治理通知组装。它是纯逻辑层，不依赖 handler 与数据库句柄，
// 因此十个调用入口可以共用同一份判定（spec FR4）。 by AI.Coding
package sharing

// 共享记录状态取值（与 ROADMAP 的约定一致）。
const (
	StatusActive   = "active"   // 分享即生效
	StatusRejected = "rejected" // 接收方软拒绝（可再次分享，可解除）
)

// 不可用原因（机器码）。MemberVisible 表示该原因是否可以展示给普通成员；
// 精确的运行期分类只给治理角色（spec FR15）。
const (
	ReasonPolicyDeny         = "policy_deny"         // 本工作区已禁止外来智能体
	ReasonShareMissing       = "share_missing"       // 没有共享记录（调用方不应走到这里）
	ReasonShareRejected      = "share_rejected"      // 接收方已拒绝
	ReasonBuiltinNotSharer   = "builtin_not_sharer"  // 内建共享仅分享人可用
	ReasonMissingVariables   = "missing_variables"   // 发起人缺少被引用的变量
	ReasonRuntimeUnavailable = "runtime_unavailable" // 运行时不可用（含额度或密钥异常）
)

// RuntimeState 是运行期的粗分类，用于把"为什么跑不动"映射成成员可读的原因。
type RuntimeState string

const (
	RuntimeOK              RuntimeState = "ok"
	RuntimeMissing         RuntimeState = "missing"          // 没有可用运行时
	RuntimeOffline         RuntimeState = "offline"          // 发布方运行时离线
	RuntimeProviderFailure RuntimeState = "provider_failure" // 发布方模型额度或密钥异常
)

// AdmissionInput 是一次判定所需的全部事实快照，由各调用入口装配。
type AdmissionInput struct {
	Policy            string       // 工作区策略：allow / deny
	ShareExists       bool         // 是否存在共享记录
	ShareStatus       string       // 共享记录状态：active / rejected
	CallerIsSharer    bool         // 调用者是否是分享人（内建共享用）
	AgentIsBuiltin    bool         // 智能体是否内建（system_key 非空）
	AgentIsGlobal     bool         // 是否全局智能体（超管发布到所有工作区，没有共享记录）
	CallerWorkspaceID string       // 调用发生的工作区
	AgentWorkspaceID  string       // 智能体归属（发布方）工作区
	MissingVariables  []string     // 发起人缺失的被引用变量名
	RuntimeState      RuntimeState // 运行期状态
}

// Outcome 是判定结果。Reason 为机器码；MemberVisible 决定成员是否能看到具体原因，
// 否则界面只显示"发布方暂时无法执行，请联系发布方"（spec FR15）；Actionable 表示
// 成员能否自行解决（例如去配置变量）。
type Outcome struct {
	Allowed       bool
	Reason        string
	Names         []string
	MemberVisible bool
	Actionable    bool
	PreciseReason string
}

// Decide 是唯一的准入判定（spec FR4）。调用顺序即优先级：工作区策略 →
// 记录存在与状态 → 内建例外 → 变量齐备 → 运行期可用。
func Decide(in AdmissionInput) Outcome {
	// 同工作区不是"外来智能体"，不归本判定管辖（调用方可能复用同一函数）。
	if in.CallerWorkspaceID != "" && in.CallerWorkspaceID == in.AgentWorkspaceID {
		return Outcome{Allowed: true}
	}
	// 策略禁止：整区硬停，成员可以看到原因但无法自行解决。
	if PolicyDenies(in.Policy) {
		return Outcome{Reason: ReasonPolicyDeny, MemberVisible: true}
	}
	// 全局智能体由超管显式发布到**所有**工作区（含之后新建的），没有共享记录
	// 是常态而不是"未共享"；否则它会在 HTTP 调用侧"看得见调不动"，而 claim
	// 路径本来就豁免它。
	//
	// 顺序是刻意的：global **优先于**下面四点（共享记录状态 reject、内建仅分享人、
	// 缺变量、运行期不可用），**只有工作区策略能否决它**。理由是 is_global 与单条
	// 共享记录是两套机制——前者由超管发布到所有工作区，接收方没有本地开关能关掉它
	// （唯一手段就是本区的策略开关）；如果让一条历史的 rejected 共享记录否决它，
	// 接收方看到的会是"治理清单说已被拒绝、实际却还能用"这种自相矛盾的状态。
	// 生产当前 is_global 行数为 0，属前瞻性取舍。
	if in.AgentIsGlobal {
		return Outcome{Allowed: true}
	}
	if !in.ShareExists {
		return Outcome{Reason: ReasonShareMissing}
	}
	if in.ShareStatus == StatusRejected {
		return Outcome{Reason: ReasonShareRejected, MemberVisible: true}
	}
	// 内建共享只对分享人可见可用；其他人本不该看到它，因此不给成员原因。
	if in.AgentIsBuiltin && !in.CallerIsSharer {
		return Outcome{Reason: ReasonBuiltinNotSharer}
	}
	// 变量齐备优先于运行期状态：这是成员唯一能自行解决的一类。
	if len(in.MissingVariables) > 0 {
		names := make([]string, len(in.MissingVariables))
		copy(names, in.MissingVariables)
		return Outcome{Reason: ReasonMissingVariables, Names: names, MemberVisible: true, Actionable: true}
	}
	if in.RuntimeState != "" && in.RuntimeState != RuntimeOK {
		return Outcome{Reason: ReasonRuntimeUnavailable, PreciseReason: string(in.RuntimeState)}
	}
	return Outcome{Allowed: true}
}

// 共享智能体的"改动分类"：发布方改了什么，决定通知谁、是否合并（spec FR10/FR11）。 by AI.Coding
package sharing

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/variables"
)

// 变更类别（展示用短语，直接进通知正文）。
const (
	KindVariableRefs = "引用的变量"
	KindExternalAddr = "外部地址或注入位置"
	KindRuntime      = "运行时"
	KindInstructions = "指令"
	KindMCPConfig    = "MCP 配置"
	KindCustomEnv    = "自定义环境变量"
	KindCustomArgs   = "启动参数"
	KindModel        = "模型"
)

// CredentialSurfaceChanged 判断凭据接触面（外部地址、注入位置、被注入的变量名）
// 是否变化。只比结构，不比任何值。
func CredentialSurfaceChanged(before, after agentsecret.Settings, deploymentHosts []string) bool {
	oldTargets := DeriveSurface(json.RawMessage(before.McpConfig), customEnvOf(before), argsOf(before), deploymentHosts)
	newTargets := DeriveSurface(json.RawMessage(after.McpConfig), customEnvOf(after), argsOf(after), deploymentHosts)
	return !targetsEqual(oldTargets, newTargets)
}

// ChangeKinds 把一次修改拆成两组（spec FR11）：
//   - surface：涉及凭据去向的变更（变量引用、外部地址或注入位置、运行时）。
//     这些立即单发、不参与合并。
//   - other：其余影响使用的变更（指令、模型、与凭据无关的配置调整）。24 小时合并。
//
// 只改名字、描述、头像这类展示字段时两组都为空——不值得打扰接收方的管理员。
func ChangeKinds(before, after agentsecret.Settings, deploymentHosts []string) (surface, other []string) {
	if !equalStrings(variables.CollectRefs(before), variables.CollectRefs(after)) {
		surface = append(surface, KindVariableRefs)
	}
	if CredentialSurfaceChanged(before, after, deploymentHosts) {
		surface = append(surface, KindExternalAddr)
	}
	if util.UUIDToString(before.RuntimeID) != util.UUIDToString(after.RuntimeID) {
		surface = append(surface, KindRuntime)
	}
	if before.Instructions != after.Instructions {
		other = append(other, KindInstructions)
	}
	if before.Model != after.Model {
		other = append(other, KindModel)
	}
	// 配置本身变了、但接触面没变（例如改超时、换展示字段）：仍要告诉接收方，
	// 归到可合并的那一类。
	if !jsonEqual(before.McpConfig, after.McpConfig) && !slices.Contains(surface, KindExternalAddr) {
		other = append(other, KindMCPConfig)
	}
	if !jsonEqual(before.CustomEnv, after.CustomEnv) && !slices.Contains(surface, KindExternalAddr) {
		other = append(other, KindCustomEnv)
	}
	if !jsonEqual(before.CustomArgs, after.CustomArgs) && !slices.Contains(surface, KindExternalAddr) {
		other = append(other, KindCustomArgs)
	}
	return surface, other
}

// customEnvOf / argsOf 解析智能体的自定义环境变量与启动参数（只用于推导接触面）。
func customEnvOf(agent agentsecret.Settings) map[string]string {
	if len(agent.CustomEnv) == 0 {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(agent.CustomEnv, &m); err != nil {
		return nil
	}
	return m
}

func argsOf(agent agentsecret.Settings) []string {
	if len(agent.CustomArgs) == 0 {
		return nil
	}
	var args []string
	if err := json.Unmarshal(agent.CustomArgs, &args); err != nil {
		return nil
	}
	return args
}

// targetsEqual 比较接触面；地址、注入位置与变量名任一不同即视为变化。
func targetsEqual(a, b []Target) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Address != b[i].Address || a[i].Injection != b[i].Injection || a[i].Deployment != b[i].Deployment {
			return false
		}
		if !equalStrings(a[i].Names, b[i].Names) {
			return false
		}
	}
	return true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// jsonEqual 比较两段 JSON 的语义（键序与空白不敏感）；解析失败退化为字节比较，
// 宁可当"变了"，也不要漏掉一次真实修改。
func jsonEqual(a, b []byte) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	var av, bv any
	if err := json.Unmarshal(a, &av); err != nil {
		return bytes.Equal(a, b)
	}
	if err := json.Unmarshal(b, &bv); err != nil {
		return bytes.Equal(a, b)
	}
	an, aerr := json.Marshal(av)
	bn, berr := json.Marshal(bv)
	if aerr != nil || berr != nil {
		return bytes.Equal(a, b)
	}
	return bytes.Equal(an, bn)
}

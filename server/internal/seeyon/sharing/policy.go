// 工作区级策略开关：是否允许外来智能体在本工作区运行。 by AI.Coding
package sharing

import "encoding/json"

// 策略取值。
const (
	PolicyAllow = "allow"
	PolicyDeny  = "deny"
)

// policySettingsKey 是 workspace.settings(JSONB) 里的键名。
const policySettingsKey = "foreign_agent_policy"

// ParsePolicy 从工作区设置里解析策略。缺失、空值或非法取值一律视为允许：
// 策略是"硬停"手段，只有显式写入 deny 才生效（spec FR3）。
func ParsePolicy(settings json.RawMessage) string {
	if len(settings) == 0 {
		return PolicyAllow
	}
	var m map[string]any
	if err := json.Unmarshal(settings, &m); err != nil {
		return PolicyAllow
	}
	if v, ok := m[policySettingsKey].(string); ok && v == PolicyDeny {
		return PolicyDeny
	}
	return PolicyAllow
}

// PolicyDenies 判断策略是否处于禁止状态。
func PolicyDenies(policy string) bool { return policy == PolicyDeny }

// WithPolicy 把策略合并进工作区设置，保留其它既有键（避免覆盖无关设置）。
func WithPolicy(settings json.RawMessage, policy string) (json.RawMessage, error) {
	m := map[string]any{}
	if len(settings) > 0 {
		if err := json.Unmarshal(settings, &m); err != nil {
			return nil, err
		}
	}
	m[policySettingsKey] = policy
	return json.Marshal(m)
}

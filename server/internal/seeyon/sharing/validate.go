// 配置期校验：智能体的自定义环境变量名与它自己引用的变量同名时，派发会被
// 变量闸门拒绝（2026-10-16 ops-platform 连续 7 次被拒即此因）。把这类冲突
// 提前到保存配置时提示（spec FR16 / AC8）。 by AI.Coding
package sharing

import "sort"

// ConflictingEnvNames 返回既被自定义环境变量定义、又被引用的变量名。
// 返回结果按名称排序并去重；无冲突返回 nil。
func ConflictingEnvNames(customEnv map[string]string, referenced []string) []string {
	if len(customEnv) == 0 || len(referenced) == 0 {
		return nil
	}
	out := make([]string, 0, len(referenced))
	seen := map[string]struct{}{}
	for _, name := range referenced {
		if _, dup := seen[name]; dup {
			continue
		}
		if _, defined := customEnv[name]; defined {
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

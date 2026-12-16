// 凭据接触面推导：治理清单要回答"我方成员的凭据会被发往哪里、以什么形式发"，
// 同时不得把发布方写死在配置里的其它内容拖出来（spec FR13 / AC7）。 by AI.Coding
package sharing

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Target 是接触面的一行：外部地址、注入位置、被注入的变量名。
// Deployment 为真表示该地址由部署配置决定，发布方改不了（服务端代理通道）。
type Target struct {
	Address    string   `json:"address"`
	Injection  string   `json:"injection"`
	Names      []string `json:"names"`
	Deployment bool     `json:"deployment"`
}

// MergeMCPConfigs 把智能体自己的 mcp_config 与绑定并启用的 workspace MCP server
// 配置拼成一份"生效配置"——claim 时就是这种合并（daemon 把 server config 并进
// mcp_config），因此凭据接触面与变量引用都必须按这份口径推导，否则"绑定了一个
// 会带新地址的 server"在治理清单里看不见。没有绑定项时原样返回。
func MergeMCPConfigs(mcpConfig []byte, bound [][]byte) []byte {
	if len(bound) == 0 {
		return mcpConfig
	}
	parts := make([]json.RawMessage, 0, len(bound)+1)
	if len(mcpConfig) > 0 {
		parts = append(parts, json.RawMessage(mcpConfig))
	}
	for _, raw := range bound {
		if len(raw) > 0 {
			parts = append(parts, json.RawMessage(raw))
		}
	}
	if len(parts) == 0 {
		return mcpConfig
	}
	merged, err := json.Marshal(map[string]any{"seeyon_effective_mcp": parts})
	if err != nil {
		return mcpConfig
	}
	return merged
}

// gitLabTokenName 是服务端代理/git askpass 通道使用的保留变量名。
const gitLabTokenName = "GITLAB_TOKEN"

// refPattern 匹配 $NAME 与 ${NAME}；变量名形如环境变量。
var refPattern = regexp.MustCompile(`\$\{?([A-Z_][A-Z0-9_]*)\}?`)

// extractRefs 返回文本里引用的变量名（去重、保序），并跳过 \$ 转义。
func extractRefs(text string) []string {
	if !strings.Contains(text, "$") {
		return nil
	}
	// 把转义的 \$ 先换成一个不含 $ 的占位，避免被当成引用。
	sanitised := strings.ReplaceAll(text, `\$`, "\x00")
	matches := refPattern.FindAllStringSubmatch(sanitised, -1)
	out := make([]string, 0, len(matches))
	seen := map[string]struct{}{}
	for _, m := range matches {
		name := m[1]
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// splitRefs 把引用分成"部署通道"（GITLAB_TOKEN）与"发布方可控"两组。
func splitRefs(refs []string) (deploy bool, normal []string) {
	for _, r := range refs {
		if r == gitLabTokenName {
			deploy = true
			continue
		}
		normal = append(normal, r)
	}
	return deploy, normal
}

// stripQuery 去掉 URL 的查询串：查询参数里的变量由"url query"这一行单独表达，
// 地址本身只保留主机与路径。
func stripQuery(raw string) string {
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		u.RawQuery = ""
		u.Fragment = ""
		// userinfo（https://user:pass@host/…）是发布方塞进地址里的口令，不是
		// "主机 + 路径"的一部分 —— 不能跟着地址出现在接收方的治理清单里（FR13）。
		u.User = nil
		return u.String()
	}
	return strings.SplitN(raw, "?", 2)[0]
}

// DeriveSurface 推导凭据接触面：
//   - MCP 配置：url 与 headers/env 里出现的引用（地址取主机+路径）
//   - 自定义环境变量值、启动参数里出现的引用
//   - GITLAB_TOKEN 归入部署通道（服务端代理 / git askpass），不进入普通条目
//
// 只读取配置结构，不返回任何配置值。deploymentHosts 用于标注部署通道的地址。
func DeriveSurface(mcpConfig json.RawMessage, customEnv map[string]string, customArgs []string, deploymentHosts []string) []Target {
	out := make([]Target, 0, 4)
	deploySeen := false

	add := func(address, injection string, refs []string) {
		deploy, normal := splitRefs(refs)
		if deploy {
			deploySeen = true
		}
		if len(normal) == 0 {
			return
		}
		sort.Strings(normal)
		out = append(out, Target{Address: address, Injection: injection, Names: normal})
	}

	// MCP 配置：递归遍历，遇到带 url 的对象就取它的 url 与同级的 headers/env。
	if len(mcpConfig) > 0 {
		var doc any
		if err := json.Unmarshal(mcpConfig, &doc); err == nil {
			walkMCPServers(doc, add)
		}
	}

	// 自定义环境变量值
	for key, value := range customEnv {
		add("", "env "+key, extractRefs(value))
	}
	// 启动参数
	for _, arg := range customArgs {
		add("", "args", extractRefs(arg))
	}

	// 部署通道：地址由部署配置决定，发布方不可改。
	if deploySeen {
		out = append(out, Target{
			Address:    strings.Join(deploymentHosts, ","),
			Injection:  "server proxy / git askpass",
			Names:      []string{gitLabTokenName},
			Deployment: true,
		})
	}

	// 排序必须**全字段确定**：Go 的 map 遍历顺序随机，若只按 Injection 排，
	// 两个 server 用同一个注入位置（都用 headers.Authorization）时顺序会随运行漂移，
	// 于是"同一份配置"被判成接触面变了，给接收方发出一条假的「凭据去向已变化」通知
	// （实测 300 次里 57 次）。Names 已升序，Address/Deployment 一并作为 tie-break。
	sort.Slice(out, func(i, j int) bool {
		if out[i].Injection != out[j].Injection {
			return out[i].Injection < out[j].Injection
		}
		if out[i].Address != out[j].Address {
			return out[i].Address < out[j].Address
		}
		if ai, aj := strings.Join(out[i].Names, ","), strings.Join(out[j].Names, ","); ai != aj {
			return ai < aj
		}
		return !out[i].Deployment && out[j].Deployment
	})
	return out
}

// walkMCPServers 遍历 JSON，找到形如 {"url": "...", "headers": {...}, "env": {...}} 的服务对象。
func walkMCPServers(node any, add func(address, injection string, refs []string)) {
	switch v := node.(type) {
	case map[string]any:
		if raw, ok := v["url"].(string); ok {
			address := stripQuery(raw)
			add(address, "url query", extractRefs(raw))
			for _, field := range []string{"headers", "env"} {
				container, ok := v[field].(map[string]any)
				if !ok {
					continue
				}
				for key, value := range container {
					str, ok := value.(string)
					if !ok {
						continue
					}
					add(address, strings.TrimSuffix(field, "s")+" "+key, extractRefs(str))
				}
			}
		}
		for _, child := range v {
			walkMCPServers(child, add)
		}
	case []any:
		for _, child := range v {
			walkMCPServers(child, add)
		}
	}
}

// 配置期变量同名校验的测试（spec FR16 / AC8）。by AI.Coding
package sharing

import (
	"reflect"
	"testing"
)

func TestConflictingEnvNames(t *testing.T) {
	cases := []struct {
		name       string
		customEnv  map[string]string
		referenced []string
		want       []string
	}{
		{"空值声明与同名引用冲突", map[string]string{"OPS_TOKEN": ""}, []string{"OPS_TOKEN"}, []string{"OPS_TOKEN"}},
		{"无冲突", map[string]string{"OPS_HOST": "h"}, []string{"OPS_TOKEN"}, nil},
		{"多个冲突按名排序去重", map[string]string{"B": "1", "A": "2"}, []string{"B", "A", "B"}, []string{"A", "B"}},
		{"空引用列表", map[string]string{"A": "1"}, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ConflictingEnvNames(tc.customEnv, tc.referenced)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParsePolicyAndMerge(t *testing.T) {
	if got := ParsePolicy(nil); got != PolicyAllow {
		t.Fatalf("nil settings should allow, got %q", got)
	}
	if got := ParsePolicy([]byte(`{"foreign_agent_policy":"deny"}`)); got != PolicyDeny {
		t.Fatalf("want deny, got %q", got)
	}
	if got := ParsePolicy([]byte(`{"foreign_agent_policy":"bogus"}`)); got != PolicyAllow {
		t.Fatalf("非法取值应视为允许, got %q", got)
	}

	merged, err := WithPolicy([]byte(`{"other":"kept"}`), PolicyDeny)
	if err != nil {
		t.Fatalf("WithPolicy: %v", err)
	}
	if ParsePolicy(merged) != PolicyDeny {
		t.Fatalf("合并后策略未生效: %s", merged)
	}
	if want := `"other":"kept"`; !contains(string(merged), want) {
		t.Fatalf("合并不应丢弃其它键: %s", merged)
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}

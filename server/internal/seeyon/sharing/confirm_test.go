// 发起人确认的纯规则矩阵：本区/跨区、有无引用、有无可用值、过期值。
// 数据库适配层（Adapter.CredentialConfirmation）由 handler 的 DB 用例覆盖。 by AI.Coding
package sharing

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestConfirmationFor(t *testing.T) {
	tests := []struct {
		name      string
		callerWS  string
		agentWS   string
		refs      []string
		available []string
		want      Confirmation
	}{
		{
			name:      "same workspace never asks",
			callerWS:  "ws-a",
			agentWS:   "ws-a",
			refs:      []string{"TOKEN"},
			available: []string{"TOKEN"},
			want:      Confirmation{},
		},
		{
			name:      "cross workspace with referenced value asks",
			callerWS:  "ws-b",
			agentWS:   "ws-a",
			refs:      []string{"TOKEN", "OTHER"},
			available: []string{"OTHER"},
			want:      Confirmation{Required: true, Names: []string{"OTHER"}},
		},
		{
			name:      "names keep the reference order",
			callerWS:  "ws-b",
			agentWS:   "ws-a",
			refs:      []string{"B_TOKEN", "A_TOKEN"},
			available: []string{"A_TOKEN", "B_TOKEN"},
			want:      Confirmation{Required: true, Names: []string{"B_TOKEN", "A_TOKEN"}},
		},
		{
			name:      "cross workspace without references never asks",
			callerWS:  "ws-b",
			agentWS:   "ws-a",
			refs:      nil,
			available: nil,
			want:      Confirmation{},
		},
		{
			name:      "referenced names the initiator has no value for are not announced",
			callerWS:  "ws-b",
			agentWS:   "ws-a",
			refs:      []string{"TOKEN"},
			available: nil,
			want:      Confirmation{},
		},
		{
			name:      "unrelated values do not trigger",
			callerWS:  "ws-b",
			agentWS:   "ws-a",
			refs:      []string{"TOKEN"},
			available: []string{"SOMETHING_ELSE"},
			want:      Confirmation{},
		},
		{
			name:      "missing caller workspace is not a sharing context",
			callerWS:  "",
			agentWS:   "ws-a",
			refs:      []string{"TOKEN"},
			available: []string{"TOKEN"},
			want:      Confirmation{},
		},
		{
			name:      "missing agent workspace is not a sharing context",
			callerWS:  "ws-b",
			agentWS:   "",
			refs:      []string{"TOKEN"},
			available: []string{"TOKEN"},
			want:      Confirmation{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ConfirmationFor(tt.callerWS, tt.agentWS, tt.refs, tt.available)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("ConfirmationFor = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// The header name is a client-visible contract shared with the frontend
// constant; a rename here must fail loudly.
func TestConfirmationHeader(t *testing.T) {
	if ConfirmationHeader != "X-Confirm-Credential-Sharing" {
		t.Fatalf("ConfirmationHeader = %q", ConfirmationHeader)
	}
}

// The policy defaults to OFF: an existing workspace (no key) must keep its
// installed CLI/desktop working, so only an explicit `required` turns the gate
// on. A missing, empty, invalid or unknown value is off.
func TestParseConfirmationPolicy(t *testing.T) {
	tests := []struct {
		name     string
		settings string
		want     string
	}{
		{name: "nil settings", settings: "", want: ConfirmationPolicyOff},
		{name: "empty object", settings: `{}`, want: ConfirmationPolicyOff},
		{name: "explicit required", settings: `{"credential_sharing_confirmation":"required"}`, want: ConfirmationPolicyRequired},
		{name: "explicit off", settings: `{"credential_sharing_confirmation":"off"}`, want: ConfirmationPolicyOff},
		{name: "unknown value", settings: `{"credential_sharing_confirmation":"yes"}`, want: ConfirmationPolicyOff},
		{name: "other settings preserved", settings: `{"foreign_agent_policy":"deny","credential_sharing_confirmation":"required"}`, want: ConfirmationPolicyRequired},
		{name: "invalid json", settings: `{`, want: ConfirmationPolicyOff},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var raw []byte
			if tt.settings != "" {
				raw = []byte(tt.settings)
			}
			if got := ParseConfirmationPolicy(raw); got != tt.want {
				t.Fatalf("ParseConfirmationPolicy(%s) = %q, want %q", tt.settings, got, tt.want)
			}
		})
	}
}

func TestConfirmationRequired(t *testing.T) {
	if !ConfirmationRequired(ConfirmationPolicyRequired) {
		t.Fatal("required must be a required policy")
	}
	if ConfirmationRequired(ConfirmationPolicyOff) || ConfirmationRequired("") || ConfirmationRequired("yes") {
		t.Fatal("only the explicit required value may gate a request")
	}
}

// WithConfirmationPolicy is the write half used by the management endpoint:
// it must preserve every other settings key and stay readable by
// ParseConfirmationPolicy.
func TestWithConfirmationPolicy(t *testing.T) {
	merged, err := WithConfirmationPolicy(
		json.RawMessage(`{"foreign_agent_policy":"deny","other":1}`),
		ConfirmationPolicyRequired,
	)
	if err != nil {
		t.Fatalf("WithConfirmationPolicy: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(merged, &got); err != nil {
		t.Fatalf("decode merged settings %q: %v", merged, err)
	}
	if got[ConfirmationPolicyKey] != ConfirmationPolicyRequired {
		t.Fatalf("%s = %v, want required", ConfirmationPolicyKey, got[ConfirmationPolicyKey])
	}
	if got["foreign_agent_policy"] != "deny" || got["other"] != float64(1) {
		t.Fatalf("merge dropped other settings: %v", got)
	}
	if ParseConfirmationPolicy(merged) != ConfirmationPolicyRequired {
		t.Fatalf("merged settings do not read back as required: %s", merged)
	}

	// Nil settings start from an empty object instead of failing.
	merged, err = WithConfirmationPolicy(nil, ConfirmationPolicyOff)
	if err != nil {
		t.Fatalf("WithConfirmationPolicy(nil): %v", err)
	}
	if ParseConfirmationPolicy(merged) != ConfirmationPolicyOff {
		t.Fatalf("nil settings merged to %s, want off", merged)
	}

	// Invalid settings must surface as an error, never be silently replaced.
	if _, err := WithConfirmationPolicy(json.RawMessage(`{`), ConfirmationPolicyRequired); err == nil {
		t.Fatal("invalid settings must return an error")
	}
}

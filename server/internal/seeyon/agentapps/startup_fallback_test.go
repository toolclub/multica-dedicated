package agentapps

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

type startupFallbackHost struct {
	*fakeHost
	commands       []protocol.AgentAppCommand
	failures       map[string]string
	delayed        bool
	exposed        bool
	cleanupBlocked bool
}

func (h *startupFallbackHost) Command(ctx context.Context, a AgentContext, cmd protocol.AgentAppCommand) (protocol.AgentAppResult, error) {
	h.commands = append(h.commands, cmd)
	switch cmd.Action {
	case "select_authorizer":
		return protocol.AgentAppResult{Status: "available", AuthorizationProvider: cmd.AuthorizationCandidates[0]}, nil
	case "connect_start":
		if code := h.failures[cmd.AuthorizationProvider]; code != "" {
			if h.delayed {
				if h.exposed {
					return protocol.AgentAppResult{Status: "awaiting_authorization", AuthorizationURL: "https://www.figma.com/oauth/mcp?state=synthetic"}, nil
				}
				return protocol.AgentAppResult{Status: "pending"}, nil
			}
			return protocol.AgentAppResult{Status: "failed", ErrorCode: code}, nil
		}
	case "connect_poll":
		if code := h.failures[cmd.AuthorizationProvider]; code != "" {
			return protocol.AgentAppResult{Status: "failed", ErrorCode: code}, nil
		}
	case "disconnect":
		if h.cleanupBlocked {
			return protocol.AgentAppResult{Status: "busy", ErrorCode: "busy"}, nil
		}
	}
	return h.fakeHost.Command(ctx, a, cmd)
}
func (h *startupFallbackHost) starts() []protocol.AgentAppCommand {
	var out []protocol.AgentAppCommand
	for _, cmd := range h.commands {
		if cmd.Action == "connect_start" {
			out = append(out, cmd)
		}
	}
	return out
}
func TestNewAuthorizationFallsBackBeforeConsent(t *testing.T) {
	for _, delayed := range []bool{false, true} {
		t.Run(map[bool]string{false: "startup", true: "poll"}[delayed], func(t *testing.T) {
			s, h, repo := setupService()
			h.a.ConnectorSelectionSupported = true
			host := &startupFallbackHost{fakeHost: h, failures: map[string]string{"claude": "native_start_failed", "opencode": "native_oauth_unsupported"}, delayed: delayed}
			s.Host = host
			ctx := context.Background()
			op, err := s.Start(ctx, h.a, "figma", "")
			if err != nil {
				t.Fatal(err)
			}
			browserID := op.ID
			for i := 0; i < 4 && op.Status != "connected"; i++ {
				op, err = s.Poll(ctx, httptest.NewRequest("GET", "/", nil), browserID, "")
				if err != nil {
					t.Fatal(err)
				}
			}
			if op.Status != "connected" || op.ID != browserID {
				t.Fatalf("operation did not retain its browser identity: %+v", op)
			}
			starts := host.starts()
			if len(starts) != 3 {
				t.Fatalf("expected three connector attempts, got %d", len(starts))
			}
			seen := map[string]bool{}
			for i, provider := range []string{"claude", "opencode", protocol.AgentAppManagedCodex} {
				if starts[i].AuthorizationProvider != provider || seen[starts[i].OperationID] {
					t.Fatal("connector order or attempt identity lost")
				}
				seen[starts[i].OperationID] = true
			}
			if repo.rows[0].Accounts[0].GrantID != starts[2].OperationID || repo.rows[0].Accounts[0].AuthorizationProvider != protocol.AgentAppManagedCodex {
				t.Fatal("saved grant did not use the successful attempt")
			}
			raw, _ := json.Marshal(op)
			var public map[string]any
			_ = json.Unmarshal(raw, &public)
			if public["NativeOperationID"] != nil || public["native_operation_id"] != nil {
				t.Fatal("native attempt identity leaked")
			}
			for _, cmd := range host.commands {
				if cmd.Action == "disconnect" && cmd.OperationID == "" {
					t.Fatal("fallback sent unscoped account cleanup")
				}
			}
		})
	}
}
func TestAuthorizationFallbackStopsAtConsentAndUnsafeFailures(t *testing.T) {
	cases := []struct {
		name, code              string
		exposed, cleanupBlocked bool
	}{
		{name: "user denied", code: "authorization_denied"},
		{name: "credential writeback", code: "credential_writeback_required"},
		{name: "invalid callback", code: "invalid_callback"},
		{name: "consent already exposed", code: "native_process_exited", exposed: true},
		{name: "cleanup incomplete", code: "native_start_failed", cleanupBlocked: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, h, _ := setupService()
			h.a.ConnectorSelectionSupported = true
			host := &startupFallbackHost{fakeHost: h, failures: map[string]string{"claude": tc.code}, delayed: tc.exposed, exposed: tc.exposed, cleanupBlocked: tc.cleanupBlocked}
			s.Host = host
			op, err := s.Start(context.Background(), h.a, "figma", "")
			if err != nil {
				t.Fatal(err)
			}
			if tc.exposed {
				_, err = s.Poll(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID, "")
				if err != nil {
					t.Fatal(err)
				}
			}
			if len(host.starts()) != 1 {
				t.Fatal("unsafe failure changed OAuth clients")
			}
		})
	}
}
func TestExistingGrantReauthorizationNeverChangesConnector(t *testing.T) {
	s, h, repo := setupService()
	connectService(t, s, h)
	h.a.ConnectorSelectionSupported = true
	host := &startupFallbackHost{fakeHost: h, failures: map[string]string{"claude": "native_start_failed"}}
	s.Host = host
	_, err := s.Start(context.Background(), h.a, "figma", "", repo.rows[0].Accounts[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(host.starts()) != 1 || host.starts()[0].AuthorizationProvider != "claude" {
		t.Fatal("reauthorization switched the existing account's native identity")
	}
}

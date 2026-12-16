package agentapps

import (
	"context"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

type uncertainServiceCallbackHost struct {
	*fakeHost
	attempts atomic.Int32
}

func (host *uncertainServiceCallbackHost) Command(ctx context.Context, a AgentContext, command protocol.AgentAppCommand) (protocol.AgentAppResult, error) {
	if command.Action == "connect_callback" && host.attempts.Add(1) == 1 {
		return protocol.AgentAppResult{Status: "pending"}, nil
	}
	return host.fakeHost.Command(ctx, a, command)
}

func TestPublicCallbackUncertainDeliveryKeepsAuthenticatedRecovery(t *testing.T) {
	for _, recovery := range []string{"poll", "manual_same_callback"} {
		t.Run(recovery, func(t *testing.T) {
			service, base, store := setupService()
			host := &uncertainServiceCallbackHost{fakeHost: base}
			service.Host = host
			service.CallbackBaseURL = "https://multica.example.test"
			op, err := service.Start(context.Background(), base.a, "figma", "")
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest("GET", "https://multica.example.test/callback?state=test&code=synthetic-code", nil)
			first := httptest.NewRecorder()
			service.PublicCallback(first, request)
			if first.Code != 200 || len(store.rows) != 0 {
				t.Fatal("uncertain callback persisted an unconfirmed grant")
			}
			replay := httptest.NewRecorder()
			service.PublicCallback(replay, request)
			if replay.Code != 410 || host.attempts.Load() != 1 {
				t.Fatal("anonymous callback was replayed after uncertain delivery")
			}
			actorRequest := httptest.NewRequest("GET", "/", nil)
			op, err = service.Poll(context.Background(), actorRequest, op.ID, "")
			if err != nil || op.Status != "pending" || len(store.rows) != 0 {
				t.Fatal("pending native callback was finalized before confirmation")
			}
			callback := ""
			if recovery == "manual_same_callback" {
				callback = request.URL.String()
			}
			op, err = service.Poll(context.Background(), actorRequest, op.ID, callback)
			if err != nil || op.Status != "connected" || len(store.rows) != 1 || store.rows[0].Accounts[0].GrantID != op.ID {
				t.Fatal("authenticated recovery lost the native grant")
			}
		})
	}
}

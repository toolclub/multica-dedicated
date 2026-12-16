package appsruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

type uncertainCallbackClient struct {
	accountTestClient
	attempts int
	complete func()
}

func (client *uncertainCallbackClient) CompleteLogin(context.Context, string) error {
	client.attempts++
	if client.attempts == 1 {
		return context.DeadlineExceeded
	}
	client.complete()
	return nil
}

func callbackTestOperation(t *testing.T, redirect string) (*Manager, *operation, protocol.AgentAppCommand) {
	t.Helper()
	manager, err := New(Config{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(redirect)
	if err != nil {
		t.Fatal(err)
	}
	command := testCommand()
	_, cancel := context.WithCancel(context.Background())
	op := &operation{command: command, result: protocol.AgentAppResult{Status: "awaiting_authorization", AuthorizationURL: "https://www.figma.com/oauth/mcp?state=synthetic-callback-state"}, authorizationState: "synthetic-callback-state", redirect: parsed, localCallback: parsed, cancel: cancel, done: make(chan struct{})}
	manager.operations[command.OperationID] = op
	command.Action = "connect_callback"
	command.CallbackURL = redirect + "?state=synthetic-callback-state&code=synthetic-code"
	return manager, op, command
}

func TestNativeCallbackUncertainDeliveryCanRetrySameHash(t *testing.T) {
	manager, op, command := callbackTestOperation(t, "http://127.0.0.1:12345/callback")
	client := &uncertainCallbackClient{}
	client.complete = func() {
		op.finish(protocol.AgentAppResult{Status: "connected", GrantID: command.OperationID})
		close(op.done)
	}
	op.native = client
	first := manager.callback(context.Background(), command)
	if first.Status != "awaiting_authorization" || first.ErrorCode != "" || client.attempts != 1 {
		t.Fatalf("uncertain delivery became terminal: status=%s code=%s", first.Status, first.ErrorCode)
	}
	other := command
	other.CallbackURL += "-different"
	if result := manager.callback(context.Background(), other); result.ErrorCode != "invalid_callback" || client.attempts != 1 {
		t.Fatal("a different callback replaced the first uncertain delivery")
	}
	if result := manager.callback(context.Background(), command); result.Status != "connected" || result.GrantID != command.OperationID || client.attempts != 2 {
		t.Fatal("authenticated same-hash retry did not complete native authorization")
	}
	if result := manager.callback(context.Background(), command); result.Status != "connected" || client.attempts != 2 {
		t.Fatal("completed callback was executed twice")
	}
}

func TestNativeCallbackLateCompletionRemainsPollable(t *testing.T) {
	manager, op, command := callbackTestOperation(t, "http://127.0.0.1:12345/callback")
	client := &uncertainCallbackClient{}
	op.native = client
	if result := manager.callback(context.Background(), command); result.Status != "awaiting_authorization" {
		t.Fatal("uncertain native callback was finalized")
	}
	op.finish(protocol.AgentAppResult{Status: "connected", GrantID: command.OperationID})
	close(op.done)
	command.Action = "connect_poll"
	if result := manager.Handle(context.Background(), command, "/synthetic/cli"); result.Status != "connected" || result.GrantID != command.OperationID {
		t.Fatal("lost the grant committed after callback delivery timed out")
	}
}

func TestNativeCallbackRetryAcceptsEquivalentQueryEncoding(t *testing.T) {
	manager, op, command := callbackTestOperation(t, "http://127.0.0.1:12345/callback")
	client := &uncertainCallbackClient{}
	client.complete = func() {
		op.finish(protocol.AgentAppResult{Status: "connected", GrantID: command.OperationID})
		close(op.done)
	}
	op.native = client
	command.CallbackURL = "http://127.0.0.1:12345/callback?state=synthetic-callback-state&code=synthetic%2fcode&iss=https%3a%2f%2fapi.figma.com"
	if result := manager.callback(context.Background(), command); result.Status != "awaiting_authorization" {
		t.Fatal("uncertain first delivery was finalized")
	}
	retry := command
	retry.CallbackURL = "http://127.0.0.1:12345/callback?code=synthetic%2Fcode&iss=https%3A%2F%2Fapi.figma.com&state=synthetic-callback-state"
	if result := manager.callback(context.Background(), retry); result.Status != "connected" || client.attempts != 2 {
		t.Fatal("equivalent query ordering or percent encoding was treated as a different callback")
	}
	if result := manager.callback(context.Background(), command); result.Status != "connected" || client.attempts != 2 {
		t.Fatal("equivalent completed callback was executed again")
	}
}

func TestLoopbackCallbackUncertainDeliveryCanRetrySameHash(t *testing.T) {
	var attempts int
	var complete func()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		complete()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	manager, op, command := callbackTestOperation(t, server.URL+"/callback")
	complete = func() {
		op.finish(protocol.AgentAppResult{Status: "connected", GrantID: command.OperationID})
		close(op.done)
	}
	if result := manager.callback(context.Background(), command); result.Status != "awaiting_authorization" {
		t.Fatal("uncertain loopback callback was finalized")
	}
	if result := manager.callback(context.Background(), command); result.Status != "connected" {
		t.Fatal("same-hash loopback retry did not complete")
	}
}

func TestNativeCallbackExplicitProviderDenialCancelsOperation(t *testing.T) {
	manager, op, command := callbackTestOperation(t, "http://127.0.0.1:12345/callback")
	var cancelled atomic.Bool
	op.cancel = func() { cancelled.Store(true) }
	command.CallbackURL = "http://127.0.0.1:12345/callback?state=synthetic-callback-state&error=access_denied"
	result := manager.callback(context.Background(), command)
	if result.Status != "failed" || result.ErrorCode != "authorization_denied" || !cancelled.Load() {
		t.Fatal("explicit provider denial remained active")
	}
}

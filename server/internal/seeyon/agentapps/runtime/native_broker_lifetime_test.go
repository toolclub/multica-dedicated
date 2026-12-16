package appsruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps/taskbridge"
)

type lifetimeBrokerClient struct {
	accountTestClient
	calls   atomic.Int32
	started chan struct{}
}

type failingBrokerClient struct {
	accountTestClient
	err error
}

func (client *failingBrokerClient) CallTool(context.Context, string, json.RawMessage) (json.RawMessage, error) {
	return nil, client.err
}

func TestNativeBrokerReportsRecoverableToolFailures(t *testing.T) {
	for _, test := range []struct {
		err     error
		code    int
		message string
	}{
		{context.DeadlineExceeded, taskbridge.ToolTimeoutCode, taskbridge.ToolTimeoutMessage},
		{errors.New("reauthorization_required"), taskbridge.ToolReconnectCode, taskbridge.ToolReconnectMessage},
	} {
		broker := &nativeToolBroker{path: "/test", allowed: map[string]bool{"whoami": true}, client: &failingBrokerClient{err: test.err}, lifetime: context.Background(), semaphore: make(chan struct{}, 1)}
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/test", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami"}}`))
		response := httptest.NewRecorder()
		broker.ServeHTTP(response, request)
		var reply struct {
			Error struct {
				Code    int
				Message string
			}
		}
		if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil || reply.Error.Code != test.code || reply.Error.Message != test.message {
			t.Fatalf("unexpected response for %v: %s", test.err, response.Body.String())
		}
	}
}

func (client *lifetimeBrokerClient) CallTool(ctx context.Context, _ string, _ json.RawMessage) (json.RawMessage, error) {
	client.calls.Add(1)
	close(client.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

type pausedBrokerBody struct {
	io.Reader
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (body *pausedBrokerBody) Read(buffer []byte) (int, error) {
	body.once.Do(func() { close(body.started) })
	<-body.release
	return body.Reader.Read(buffer)
}
func (*pausedBrokerBody) Close() error { return nil }

func TestNativeBrokerRejectsCancellationDuringBodyRead(t *testing.T) {
	lifetime, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &lifetimeBrokerClient{started: make(chan struct{})}
	broker := &nativeToolBroker{path: "/synthetic-capability", allowed: map[string]bool{"whoami": true}, client: client, lifetime: lifetime, semaphore: make(chan struct{}, 4)}
	body := &pausedBrokerBody{Reader: strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`), started: make(chan struct{}), release: make(chan struct{})}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/synthetic-capability", body)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { broker.ServeHTTP(response, request); close(done) }()
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("request did not begin reading")
	}
	cancel()
	close(body.release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelled request dispatched a tool")
	}
	if client.calls.Load() != 0 || !strings.Contains(response.Body.String(), "Application task has ended") {
		t.Fatal("request crossed the task cancellation boundary")
	}
}

func TestNativeBrokerCancelsInflightCallWithTaskLifetime(t *testing.T) {
	lifetime, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &lifetimeBrokerClient{started: make(chan struct{})}
	broker := &nativeToolBroker{path: "/synthetic-capability", allowed: map[string]bool{"whoami": true}, client: client, lifetime: lifetime, semaphore: make(chan struct{}, 4)}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/synthetic-capability", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`))
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { broker.ServeHTTP(response, request); close(done) }()
	select {
	case <-client.started:
	case <-time.After(time.Second):
		t.Fatal("tool did not begin")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("tool call outlived the task")
	}
	if request.Context().Err() != nil || client.calls.Load() != 1 || !strings.Contains(response.Body.String(), "Application task has ended") {
		t.Fatal("task lifetime did not independently cancel the native call")
	}
}

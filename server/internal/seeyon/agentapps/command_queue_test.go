package agentapps

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestCommandQueueRequiresCurrentDaemonAndSingleReport(t *testing.T) {
	queue := NewCommandQueue()
	ready := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		result, err := queue.Submit(context.Background(), "daemon-a", protocol.AgentAppCommand{RuntimeID: "runtime-a"}, func() { close(ready) })
		if err == nil && result.Status != "connected" {
			t.Error("wrong command result")
		}
		finished <- err
	}()
	<-ready
	if got := queue.Pop("runtime-a", "daemon-b", nil); len(got) != 0 {
		t.Fatal("another daemon consumed a command")
	}
	commands := queue.Pop("runtime-a", "daemon-a", nil)
	if len(commands) != 1 {
		t.Fatal("command not delivered")
	}
	if got := queue.Pop("runtime-a", "daemon-a", nil); len(got) != 0 {
		t.Fatal("command delivered twice")
	}
	id := commands[0].ID
	if queue.Complete(id, "runtime-b", "daemon-a", protocol.AgentAppResult{}) {
		t.Fatal("wrong runtime reported")
	}
	if !queue.Complete(id, "runtime-a", "daemon-a", protocol.AgentAppResult{Status: "connected"}) {
		t.Fatal("valid report refused")
	}
	if queue.Complete(id, "runtime-a", "daemon-a", protocol.AgentAppResult{}) {
		t.Fatal("duplicate report accepted")
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if _, _, exists := queue.Scope(id); exists {
		t.Fatal("finished command retained")
	}
}

func TestCommandQueueCancelsWithoutRetainingCallback(t *testing.T) {
	queue := NewCommandQueue()
	ctx, cancel := context.WithCancel(context.Background())
	_, err := queue.Submit(ctx, "daemon", protocol.AgentAppCommand{RuntimeID: "runtime", CallbackURL: "http://127.0.0.1/callback?code=private"}, cancel)
	if err == nil {
		t.Fatal("cancelled command succeeded")
	}
	if queue.HasPending("runtime") {
		t.Fatal("cancelled callback retained")
	}
}

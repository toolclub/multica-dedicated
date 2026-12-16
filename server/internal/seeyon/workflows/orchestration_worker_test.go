package workflows

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestWorkflowEventBurstDoesNotBlockIssueWrites(t *testing.T) {
	bus := events.New()
	wake := WorkflowSignals(bus)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			bus.Publish(events.Event{Type: protocol.EventIssueUpdated, WorkspaceID: "workspace"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("event burst blocked synchronous Issue publisher")
	}
	select {
	case workspace := <-wake:
		if workspace != "workspace" {
			t.Fatalf("workspace hint=%q", workspace)
		}
	default:
		t.Fatal("event hint was lost before the queue was full")
	}
	if bus.SubscriberCount(protocol.EventTaskCompleted) != 1 || bus.SubscriberCount(protocol.EventTaskFailed) != 1 {
		t.Fatal("terminal run changes do not wake coordination")
	}
}

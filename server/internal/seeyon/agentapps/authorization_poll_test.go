package agentapps

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAsyncAuthorizationReturnsBeforeNativeStartup(t *testing.T) {
	s, h, _ := setupService()
	slow := &blockedStartHost{fakeHost: h, entered: make(chan struct{}), release: make(chan struct{})}
	s.Host = slow
	returned := make(chan Operation, 1)
	go func() {
		op, err := s.StartAsync(context.Background(), h.a, "figma", "")
		if err != nil {
			op.ErrorCode = err.Error()
		}
		returned <- op
	}()
	var op Operation
	select {
	case op = <-returned:
	case <-time.After(time.Second):
		close(slow.release)
		t.Fatal("start waited for native client")
	}
	if op.ID == "" || op.Status != "pending" {
		close(slow.release)
		t.Fatalf("bad pending operation %+v", op)
	}
	<-slow.entered
	polled := make(chan Operation, 1)
	go func() {
		snapshot, _ := s.PollSnapshot(context.Background(), httptest.NewRequest("GET", "/", nil), op.ID)
		polled <- snapshot
	}()
	select {
	case snapshot := <-polled:
		if snapshot.ID != op.ID || snapshot.Status != "pending" {
			t.Fatalf("bad snapshot %+v", snapshot)
		}
	case <-time.After(time.Second):
		close(slow.release)
		t.Fatal("poll waited for native client")
	}
	close(slow.release)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		snapshot := s.operations[op.ID].public
		s.mu.Unlock()
		if snapshot.Status != "pending" {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("background authorization did not publish its result")
}

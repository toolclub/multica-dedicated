//go:build unix

package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// Use an explicit fake provider executable, never an installed authenticated CLI.
func TestExecutionLeaseStopsProviderProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidsFile := filepath.Join(dir, "pids")
	executable := filepath.Join(dir, "fake-claude")
	script := `#!/bin/sh
trap 'exit 0' TERM
sleep 300 &
child=$!
printf '%s %s\n' "$$" "$child" > "$LEASE_PID_FILE"
printf '{"type":"system","session_id":"lease-test"}\n'
while true; do sleep 0.1; done
`
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	backend, err := agent.New("claude", agent.Config{ExecutablePath: executable, Logger: slog.Default(), Env: map[string]string{"LEASE_PID_FILE": pidsFile}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session, err := backend.Execute(ctx, "ignored", agent.ExecOptions{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	var leader, child int
	readyBy := time.Now().Add(10 * time.Second)
	for time.Now().Before(readyBy) {
		data, _ := os.ReadFile(pidsFile)
		if n, _ := fmt.Sscanf(string(data), "%d %d", &leader, &child); n == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if leader <= 0 || child <= 0 {
		t.Fatal("fake provider did not start")
	}
	t.Cleanup(func() { _ = syscall.Kill(-leader, syscall.SIGKILL) })
	started := time.Now()
	// The run must abort once the lease lapses, so keep the grace short.
	shrinkGrace(t, 80*time.Millisecond)
	stop := watchExecutionLease(ctx, started.Add(120*time.Millisecond), 10*time.Millisecond, func(ctx context.Context) (time.Time, error) { <-ctx.Done(); return time.Time{}, ctx.Err() }, nil)
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	select {
	case result := <-session.Result:
		if result.Status != "aborted" {
			t.Fatalf("result=%s", result.Status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("provider survived lease expiry")
	}
	for _, pid := range []int{leader, child} {
		deadline := time.Now().Add(3 * time.Second)
		for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if syscall.Kill(pid, 0) == nil {
			t.Fatalf("provider descendant %d survived", pid)
		}
	}
	t.Logf("lease expiry to complete process-group exit: %s", time.Since(started.Add(120*time.Millisecond)))
}

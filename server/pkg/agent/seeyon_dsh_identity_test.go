package agent

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/confinedworkdir/fsjail"
	"github.com/multica-ai/multica/server/internal/seeyon/taskidentity"
)

func TestSeeyonDshIdentityHelper(t *testing.T) {
	if os.Getenv("SEEYON_IDENTITY_HELPER") != "1" {
		return
	}
	identity, err := taskidentity.Resolve()
	if err != nil || identity == nil || identity.Token != "mat_dsh-fixture" || identity.TaskID != "dsh-fixture-task" {
		fmt.Fprintln(os.Stderr, "task identity not recovered")
		os.Exit(2)
	}
	fmt.Print("identity-ok")
	os.Exit(0)
}

func TestSeeyonDshRegistersBeforeWorkAndRevokes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell protocol fixture; process identity has platform-independent and Windows build coverage")
	}
	for _, mode := range []string{"complete", "cancel", "confined"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "confined" && runtime.GOOS != "darwin" {
				t.Skip("uses the macOS Seatbelt runtime")
			}
			root := t.TempDir()
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			fixture := writeDshFixture(t, `
printf '%s\n' '{"v":1,"type":"ready","runtime":"dsh"}'
IFS= read -r command
printf '%s' "$$" > "$FIXTURE_ROOT/pid"
# Model tools may remove every task variable and change directory.
cd /tmp || exit 7
env -i PATH="$PATH" HOME="$FIXTURE_ROOT" SEEYON_IDENTITY_HELPER=1 "$FIXTURE_BINARY" -test.run='^TestSeeyonDshIdentityHelper$' > "$FIXTURE_ROOT/proof" || exit 8
printf '%s\n' '{"v":1,"type":"session","session_id":"fixture-session"}'
if [ "$FIXTURE_MODE" = cancel ]; then
  IFS= read -r command
  printf '%s\n' '{"v":1,"type":"result","status":"cancelled"}'
else
  printf '%s\n' '{"v":1,"type":"result","status":"completed"}'
fi
`)
			cfg := Config{ExecutablePath: fixture, TaskID: "dsh-fixture-task", Logger: slog.Default(), Env: map[string]string{
				"MULTICA_TOKEN": "mat_dsh-fixture", "MULTICA_TASK_ID": "dsh-fixture-task",
				"MULTICA_AGENT_ID": "fixture-agent", "MULTICA_WORKSPACE_ID": "fixture-workspace",
				"MULTICA_SERVER_URL": "http://127.0.0.1:1", "MULTICA_TASK_CONFIG_ROOT": root,
				"FIXTURE_ROOT": root, "FIXTURE_BINARY": binary, "FIXTURE_MODE": mode,
			}}
			if mode == "confined" {
				cfg.FilesystemJail = &fsjail.Spec{Root: root, ReadOnly: []string{filepath.Dir(binary), filepath.Dir(fixture)}}
			}
			backend, err := New("dsh", cfg)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			session, err := backend.Execute(ctx, "fixture only", ExecOptions{Cwd: root, Timeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				data, err := os.ReadFile(filepath.Join(root, "pid"))
				if err == nil {
					pid, _ := strconv.Atoi(string(data))
					registry, _ := taskidentity.RegistryRoot()
					if pid > 0 {
						_ = os.Remove(filepath.Join(registry, strconv.Itoa(pid)+".json"))
					}
				}
			}()
			for message := range session.Messages {
				if mode == "cancel" && message.SessionID != "" {
					cancel()
				}
			}
			result := <-session.Result
			want := "completed"
			if mode == "cancel" {
				want = "cancelled"
			}
			if result.Status != want {
				t.Fatalf("status = %s, error = %s", result.Status, result.Error)
			}
			proof, err := os.ReadFile(filepath.Join(root, "proof"))
			if err != nil || strings.TrimSpace(string(proof)) != "identity-ok" {
				t.Fatalf("missing identity proof: %v", err)
			}
			credentials, err := filepath.Glob(filepath.Join(root, "task-identity", "*.json"))
			if err != nil || len(credentials) != 0 {
				t.Fatalf("task credentials remain after terminal result: %d, %v", len(credentials), err)
			}
		})
	}
}

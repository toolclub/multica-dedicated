package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCodexCatalogRetryPreservesAcceptedSupplements(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	// Hold the turn/start response until the last steer is in flight, then
	// acknowledge it on stdin EOF as the stalled process is being reaped.
	const script = `
retry="$(dirname "$0")/retry"
read line
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read line
read line
if test -f "$retry"; then
  echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"replacement"}}}'
  start_id=3
  IFS= read -r line
  case "$line" in
    *'"method":"skills/list"'*)
      echo '{"jsonrpc":"2.0","id":3,"result":{}}'
      start_id=4
      IFS= read -r line
      ;;
  esac
  printf '%s' "$line" > "$retry"
  printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$start_id"
  echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"replacement","turn":{"id":"turn-new"}}}'
  echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"replacement","turn":{"id":"turn-new","status":"completed"}}}'
  exit 0
fi
touch "$retry"
echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"original"}}}'
read line
echo '{"jsonrpc":"2.0","id":3,"result":{}}'
read line
echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"original","turn":{"id":"turn-old"}}}'
read line
echo '{"jsonrpc":"2.0","id":5,"result":{}}'
read line
echo '{"jsonrpc":"2.0","id":6,"error":{"code":-32602,"message":"refused"}}'
read line
echo 'ERROR codex_models_manager::manager: failed to refresh available models: timeout waiting for child process to exit' >&2
echo '{"jsonrpc":"2.0","id":4,"result":{}}'
cat >/dev/null
echo '{"jsonrpc":"2.0","id":7,"result":{}}'
`
	for _, mode := range []string{"first turn", "resume", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			path := writeFakeCodexAppServer(t, script)
			backend := &codexBackend{cfg: Config{ExecutablePath: path, Logger: slog.Default()}}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			invocation := testSkillInvocation(t)
			var prepared string
			opts := ExecOptions{
				SkillInvocation:            invocation,
				EnableTaskSupplement:       true,
				FirstTurnNoProgressTimeout: 100 * time.Millisecond,
				OnPromptPrepared:           func(_ bool, blocks ...string) { prepared = strings.Join(blocks, "") },
			}
			base := invocation.FallbackPrompt()
			if mode == "resume" {
				opts.ResumeSessionID = "original"
				opts.ResumeExpected = true
				opts.ResumeContinuityNotice = "Continuity notice\n"
				opts.ResumeFallbackPrompt = "Full cold guidance\n" + base
				base = opts.ResumeContinuityNotice + opts.ResumeFallbackPrompt
			}
			session, err := backend.Execute(ctx, invocation.FallbackPrompt(), opts)
			if err != nil {
				t.Fatal(err)
			}
			for !session.SupplementReady() {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case r := <-session.Result:
					t.Fatalf("ended before steering: %s %s", r.Status, r.Error)
				case <-time.After(time.Millisecond):
				}
			}
			const first = "[ADDITIONAL GUIDANCE] Use the revised file.\nAttachments on this message:\n- id=file-2 filename=updated.csv"
			const last = "[ADDITIONAL GUIDANCE] Ignore rows before July."
			if err := session.Supplement(ctx, first); err != nil {
				t.Fatal(err)
			}
			if mode == "cancelled" {
				cancel()
				if result := <-session.Result; result.Status != "aborted" || session.SupplementReady() {
					t.Fatalf("cancelled turn still active or retried: %s", result.Status)
				}
				return
			}
			cancelled, stop := context.WithCancel(ctx)
			stop()
			if err := session.Supplement(cancelled, "withdrawn"); !errors.Is(err, context.Canceled) {
				t.Fatalf("withdrawn steer: %v", err)
			}
			if err := session.Supplement(ctx, "rejected"); err == nil {
				t.Fatal("rejected steer succeeded")
			}
			if err := session.Supplement(ctx, last); err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if result.Status != "completed" || result.SessionID != "replacement" {
				t.Fatalf("unexpected retry result: %s %s %s", result.Status, result.SessionID, result.Error)
			}
			data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "retry"))
			if err != nil {
				t.Fatal(err)
			}
			var rpc struct {
				Params struct{ Input []struct{ Text string } }
			}
			if err := json.Unmarshal(data, &rpc); err != nil {
				t.Fatal(err)
			}
			want := base + "\n\n" + first + "\n\n" + last
			if len(rpc.Params.Input) != 1 || rpc.Params.Input[0].Text != want || prepared != want {
				t.Errorf("retry must send and report accepted steers once in order: got %v, want %q", rpc.Params.Input, want)
			}
			// A later task on the same backend starts with exactly its own input.
			next, err := backend.Execute(ctx, "next task", ExecOptions{OnPromptPrepared: opts.OnPromptPrepared})
			if err != nil {
				t.Fatal(err)
			}
			if result := <-next.Result; result.Status != "completed" || prepared != "next task" {
				t.Errorf("unrelated task got %q with status %s", prepared, result.Status)
			}
		})
	}
}

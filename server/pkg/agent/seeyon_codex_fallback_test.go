package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSeeyonCodexResumeFallbackUsesFullPromptAndPreservesCompactOnResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}

	t.Run("thread_resume_rejected_falls_back_to_full_prompt", func(t *testing.T) {
		fakePath := writeFakeCodexAppServer(t, ""+
			`DIR="$(dirname "$0")"`+"\n"+
			`LOG="$DIR/rpc.log"`+"\n"+
			`read line; echo "$line" >> "$LOG"`+"\n"+
			`echo '{"jsonrpc":"2.0","id":1,"result":{}}'`+"\n"+
			`read line; echo "$line" >> "$LOG"`+"\n"+
			// id=2: thread/resume -> return recoverable error so Codex opens a fresh thread
			`read line; echo "$line" >> "$LOG"`+"\n"+
			`echo '{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"thread not found"}}'`+"\n"+
			// id=3: thread/start -> succeed with fresh thread
			`read line; echo "$line" >> "$LOG"`+"\n"+
			`echo '{"jsonrpc":"2.0","id":3,"result":{"thread":{"id":"thr-fresh-fallback"}}}'`+"\n"+
			// id=4: turn/start
			`read line; echo "$line" >> "$LOG"`+"\n"+
			`echo '{"jsonrpc":"2.0","id":4,"result":{}}'`+"\n"+
			`echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-fresh-fallback","turn":{"id":"turn-1"}}}'`+"\n"+
			`echo '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr-fresh-fallback","item":{"type":"agentMessage","id":"msg-1","text":"Done"}}}'`+"\n"+
			`echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-fresh-fallback","turn":{"id":"turn-1","status":"completed"}}}'`+"\n")

		backend, err := New("codex", Config{ExecutablePath: fakePath})
		if err != nil {
			t.Fatalf("new codex backend: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		sess, err := backend.Execute(ctx, "COMPACT_RESUMED_MEMORY_PROMPT", ExecOptions{
			Cwd:                    t.TempDir(),
			ResumeSessionID:        "thr-missing",
			ResumeExpected:         true,
			ResumeContinuityNotice: "[Continuity notice]\n\n",
			ResumeFallbackPrompt:   "FULL_COLD_MEMORY_RULES_BODY",
			Timeout:                20 * time.Second,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for range sess.Messages {
		}
		res := <-sess.Result
		if res.Status != "completed" || res.SessionID != "thr-fresh-fallback" {
			t.Fatalf("unexpected fallback result: %+v", res)
		}
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(fakePath), "rpc.log"))
		if err != nil {
			t.Fatal(err)
		}
		rpcLog := string(raw)
		if !strings.Contains(rpcLog, "FULL_COLD_MEMORY_RULES_BODY") || !strings.Contains(rpcLog, "[Continuity notice]") {
			t.Fatalf("fresh fallback thread did not receive continuity notice + full cold prompt:\n%s", rpcLog)
		}
		if strings.Contains(rpcLog, "COMPACT_RESUMED_MEMORY_PROMPT") {
			t.Fatalf("fresh fallback thread must not receive compact resumed prompt:\n%s", rpcLog)
		}
	})

	t.Run("thread_resume_succeeds_keeps_compact_prompt", func(t *testing.T) {
		fakePath := writeFakeCodexAppServer(t, ""+
			`DIR="$(dirname "$0")"`+"\n"+
			`LOG="$DIR/rpc.log"`+"\n"+
			`read line; echo "$line" >> "$LOG"`+"\n"+
			`echo '{"jsonrpc":"2.0","id":1,"result":{}}'`+"\n"+
			`read line; echo "$line" >> "$LOG"`+"\n"+
			// id=2: thread/resume -> succeed
			`read line; echo "$line" >> "$LOG"`+"\n"+
			`echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr-resumed"}}}'`+"\n"+
			// id=3: turn/start
			`read line; echo "$line" >> "$LOG"`+"\n"+
			`echo '{"jsonrpc":"2.0","id":3,"result":{}}'`+"\n"+
			`echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-resumed","turn":{"id":"turn-2"}}}'`+"\n"+
			`echo '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr-resumed","item":{"type":"agentMessage","id":"msg-2","text":"Resumed"}}}'`+"\n"+
			`echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-resumed","turn":{"id":"turn-2","status":"completed"}}}'`+"\n")

		backend, err := New("codex", Config{ExecutablePath: fakePath})
		if err != nil {
			t.Fatalf("new codex backend: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		sess, err := backend.Execute(ctx, "COMPACT_RESUMED_MEMORY_PROMPT", ExecOptions{
			Cwd:                    t.TempDir(),
			ResumeSessionID:        "thr-resumed",
			ResumeExpected:         true,
			ResumeContinuityNotice: "[Continuity notice]\n\n",
			ResumeFallbackPrompt:   "FULL_COLD_MEMORY_RULES_BODY",
			Timeout:                20 * time.Second,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for range sess.Messages {
		}
		res := <-sess.Result
		if res.Status != "completed" || res.SessionID != "thr-resumed" {
			t.Fatalf("unexpected resumed result: %+v", res)
		}
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(fakePath), "rpc.log"))
		if err != nil {
			t.Fatal(err)
		}
		rpcLog := string(raw)
		if !strings.Contains(rpcLog, "COMPACT_RESUMED_MEMORY_PROMPT") {
			t.Fatalf("resumed thread did not receive compact prompt:\n%s", rpcLog)
		}
		if strings.Contains(rpcLog, "FULL_COLD_MEMORY_RULES_BODY") || strings.Contains(rpcLog, "[Continuity notice]") {
			t.Fatalf("resumed thread unexpectedly received cold fallback prompt or notice:\n%s", rpcLog)
		}
	})
}

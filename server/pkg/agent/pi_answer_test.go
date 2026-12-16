package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPiAnswerEnvelopeAcrossChunkBoundaries(t *testing.T) {
	const wrapped = "<think>synthetic-private-marker</think>"
	const calls = "<｜｜DSML｜｜function_calls><｜｜DSML｜｜invoke name=\"sample\">synthetic-tool-argument</｜｜DSML｜｜invoke></｜｜DSML｜｜function_calls>"
	for _, tc := range []struct {
		src, want string
		filtered  bool
	}{
		{wrapped + "Visible reply.", "Visible reply.", true},
		{"\uFEFF" + wrapped + "Visible reply.", "Visible reply.", true},
		{"\u00A0" + wrapped + "Visible reply.", "\u00A0Visible reply.", true},
		{"\uFEFF\u00A0<think>synthetic-private-marker", "\u00A0", true},
		{"<think>synthetic-private-marker</｜｜DSML｜｜parameter></｜｜DSML｜｜invoke></｜｜DSML｜｜tool_calls>", "", true},
		{calls + "Visible after tools.", "Visible after tools.", true},
		{wrapped + calls + "Visible.", "Visible.", true},
		{"Normal prose about <think>tags</think>.", "Normal prose about <think>tags</think>.", false},
		{"`<think>literal example</think>`", "`<think>literal example</think>`", false},
		{"```xml\n" + calls + "\n```", "```xml\n" + calls + "\n```", false},
		{"x < y", "x < y", false},
	} {
		if visible, stripped := PiPublicAnswer(tc.src); visible != tc.want || stripped != tc.filtered {
			t.Error("completed result differs from streaming contract")
		}
		for split := 0; split <= len(tc.src); split++ {
			var guard piAnswerFilter
			a := guard.write(tc.src[:split])
			b := guard.write(tc.src[split:])
			result := a + b + guard.finish()
			if result != tc.want || guard.stripped != tc.filtered {
				t.Fatalf("mismatched synthetic filter results at split %d", split)
			}
		}
	}
}

func TestPiFinalAnswerAndNativeStopClassification(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	ev := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	delta := func(s string) string {
		return ev(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": s}})
	}
	stop := func(reason string) string {
		return ev(map[string]any{"type": "turn_end", "message": map[string]any{"role": "assistant", "stopReason": reason}})
	}
	end := func(reason string) string {
		return ev(map[string]any{"type": "agent_end", "messages": []any{map[string]any{"role": "assistant", "stopReason": reason}}})
	}
	const turn = `{"type":"turn_start"}`
	tests := []struct {
		name           string
		events         []string
		status, output string
	}{
		{"missing public answer", []string{turn, delta("<thi"), delta("nk>synthetic-private-marker"), delta("</｜｜DSML｜｜parameter>"), stop("stop"), end("stop")}, "failed", ""},
		{"closed envelope", []string{turn, delta("<think>synthetic-private-marker</thi"), delta("nk>Report ready"), end("stop")}, "completed", "Report ready"},
		{"outer tool envelope", []string{turn, delta("<｜DSML｜function_calls>synthetic-tool-argument</｜DSML｜function_calls>"), end("stop")}, "failed", ""},
		{"token limit from agent end", []string{turn, delta("incomplete report"), end("length")}, "failed", "incomplete report"},
		{"native abort", []string{turn, delta("interrupted"), stop("aborted"), end("aborted")}, "aborted", "interrupted"},
		{"retry with legacy terminal metadata", []string{turn, delta("intermediate"), stop("length"), turn, delta("real answer")}, "completed", "real answer"},
		{"native retry", []string{turn, delta("intermediate"), stop("length"), turn, delta("real answer"), stop("stop"), end("stop")}, "completed", "real answer"},
		{"envelope only in terminal frame", []string{turn, `{"type":"agent_end","messages":[{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"<think>synthetic-private-marker"}]}]}`}, "failed", ""},
		{"native thinking/tool-only", []string{turn, `{"type":"agent_end","messages":[{"role":"assistant","stopReason":"toolUse","content":[{"type":"thinking","thinking":"native metadata"},{"type":"toolCall","name":"sample"}]}]}`}, "completed", ""},
		{"legitimate silent turn", []string{turn, stop("stop"), end("stop")}, "completed", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := newPiTestBackend(t, piEventStreamScript(tc.events), 0)
			s, err := b.Execute(context.Background(), "synthetic", ExecOptions{Timeout: 5 * time.Second, ResumeSessionID: filepath.Join(t.TempDir(), "session.jsonl")})
			if err != nil {
				t.Fatal(err)
			}
			var visible strings.Builder
			for m := range s.Messages {
				if m.Type == MessageText {
					visible.WriteString(m.Content)
				}
			}
			r := waitPiResult(t, s, 10*time.Second)
			if r.Status != tc.status || r.Output != tc.output {
				t.Errorf("terminal status=%q, correct output=%t", r.Status, r.Output == tc.output)
			}
			if strings.Contains(visible.String(), "synthetic-private-marker") || strings.Contains(visible.String(), "synthetic-tool-argument") || strings.Contains(r.Error, "synthetic-private-marker") {
				t.Fatal("provider envelope reached a public payload")
			}
		})
	}
}

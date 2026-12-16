package daemon

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps"
	appsruntime "github.com/multica-ai/multica/server/internal/seeyon/agentapps/runtime"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestAgentAppOmissionRemovesOnlyItsStructuredContext(t *testing.T) {
	for _, all := range []bool{false, true} {
		t.Run(fmt.Sprint(all), func(t *testing.T) {
			task := Task{Agent: &AgentData{Instructions: "User-owned persona", Skills: []SkillData{{Name: "ordinary", Source: "workspace"}, {Name: "figma-use", Source: "agentapp/figma"}, {Name: "docs-use", Source: "agentapp/docs"}}}, AgentAppBindings: []protocol.AgentAppTaskBinding{{PluginID: "figma"}, {PluginID: "docs"}}, AgentAppInstructions: map[string]string{"figma": "Create editable Figma files", "docs": "Read documents"}}
			if all {
				omitAllAgentApplications(&task, "runtime_changed")
			} else {
				omitAgentApplication(&task, "figma", "account_busy")
				omitAgentApplication(&task, "figma", "account_busy")
			}
			text := applicationTaskInstructions(task)
			if strings.Contains(text, "Figma") || !strings.Contains(text, "User-owned persona") {
				t.Fatal("omission retained application instructions or removed persona")
			}
			expected := 2
			if all {
				expected = 1
			}
			if len(task.Agent.Skills) != expected || len(task.AgentAppWarnings) != 3-expected {
				t.Fatalf("bad task context: %+v", task)
			}
			for _, skill := range task.Agent.Skills {
				if skill.Source == "agentapp/figma" {
					t.Fatal("omitted skill retained")
				}
			}
			if !all && !strings.Contains(text, "Read documents") {
				t.Fatal("healthy app instructions lost")
			}
		})
	}
}

func TestAgentAppWarningsArePersistedBeforeModelOutput(t *testing.T) {
	d, rec := newTranscriptRecorder(t)
	task := Task{ID: "task-app-warning", AgentAppWarnings: []protocol.AgentAppWarning{{PluginID: "figma", Code: "runtime_busy"}}}
	var seq atomic.Int32
	d.reportAgentAppWarnings(context.Background(), task, &seq, quietTaskLog())
	rows := rec.snapshot()
	if len(rows) != 1 || rows[0].Type != "text" || rows[0].Tool != agentapps.WarningEventTool || rows[0].Seq != 1 || rows[0].Input == nil || !strings.Contains(rows[0].Content, "figma") {
		t.Fatalf("warning did not reach persisted transcript: %+v", rows)
	}
	if seq.Add(1) != 2 {
		t.Fatal("warning collides with model event sequence")
	}
}

func TestAgentAppWrappedErrorsRetainClassification(t *testing.T) {
	for _, tc := range []struct {
		err   error
		code  string
		fatal bool
	}{{appsruntime.ErrAccountBusy, "runtime_busy", false}, {appsruntime.ErrCredentialCleanup, "credential_cleanup_failed", true}} {
		code, fatal := appsruntime.TaskAcquisitionFailure(fmt.Errorf("changed native wording: %w", tc.err))
		if code != tc.code || fatal != tc.fatal {
			t.Fatalf("wrapped error misclassified: %s %v", code, fatal)
		}
	}
}

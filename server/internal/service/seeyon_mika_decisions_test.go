package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/seeyon/chatdecisions"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcheck"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type choiceSuggestionProbe struct{ ChatQuickActionsLLM }

func (choiceSuggestionProbe) Enabled() bool { return true }

func TestMikaWorkflowChoiceExampleSurvivesQuickActions(t *testing.T) {
	_, example, ok := strings.Cut(chatdecisions.Instructions, chatQuickActionsFence)
	if !ok {
		t.Fatal("direct chat instructions lack the decision footer")
	}
	const question = "这次要直接安排任务，还是做成以后能复用的模板？"
	body, actions := splitChatQuickActions(question + "\n" + chatQuickActionsFence + example)
	if body != question || len(actions) != 2 || !strings.Contains(actions[0].Label, "安排任务") || !strings.Contains(actions[1].Label, "模板") {
		t.Fatalf("workflow purpose example did not produce two clickable replies: %q %+v", body, actions)
	}
	for _, a := range actions {
		if !a.Decision || a.Label != a.Prompt {
			t.Fatalf("button does not send its visible decision: %+v", a)
		}
	}
	raw, err := json.Marshal(actions)
	if err != nil {
		t.Fatal(err)
	}
	svc := &TaskService{QuickActions: choiceSuggestionProbe{}}
	msg := &db.ChatMessage{Content: body, MessageKind: protocol.ChatMessageKindMessage, QuickActions: raw}
	if svc.chatQuickActionsEligible(t.Context(), db.AgentTaskQueue{ChatSessionID: util.MustParseUUID(uuid.NewString())}, msg) {
		t.Fatal("ordinary follow-up suggestions could replace the decision")
	}
}

func TestMikaDecisionProtocol(t *testing.T) {
	for _, raw := range []string{
		`{"choices":["only one"]}`, `{"choices":["Yes","yes"]}`, `{"choices":["a","b","c","d"]}`,
		`{"choices":[" ","B"]}`, `{"choices":["a","b\u202e"]}`, `{"choices":[{"label":"safe","prompt":"hidden"},"no"]}`,
		`{"choices":["a","b"],`, `{"choices":["` + strings.Repeat("字", 81) + `","ok"]}`,
	} {
		body, actions := splitChatQuickActions("Question?\n" + chatQuickActionsFence + raw + "\n\x60\x60\x60")
		if body != "Question?" || len(actions) > 0 {
			t.Errorf("invalid choice exposed: %q %#v", body, actions)
		}
	}
	_, actions := splitChatQuickActions("Question?\n" + chatQuickActionsFence + `[{"label":"continue","decision":true}]` + "\n\x60\x60\x60")
	if len(actions) != 1 || actions[0].Decision {
		t.Fatal("legacy suggestions were treated as a decision")
	}
}

func TestMikaDecisionUnverifiedReply(t *testing.T) {
	footer := "\n" + chatQuickActionsFence + `{"choices":["Fix","Discuss"]}` + "\n```"
	for _, question := range []string{"Which path?", "如何处理？"} {
		for _, wrap := range []func(string) string{workflowcheck.UnverifiedReply, workflowcheck.IncompleteReply, func(s string) string {
			return (workflowcheck.Readback{Nodes: []workflowcheck.Node{{ID: "a", Identifier: "ADDR-1", Reviewable: true}}}).Reply(workflowcheck.IncompleteReply(s), "", false)
		}} {
			body, choices := splitChatQuickActions(wrap(question + footer))
			if body != wrap(question) || len(choices) != 0 || !workflowcheck.HasVerificationWarning(body) {
				t.Fatalf("unexpected fallback: %q %#v", body, choices)
			}
		}
	}
}

func TestMikaDecisionPersistence(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	q := db.New(pool)
	svc := &TaskService{Queries: q, TxStarter: pool, QuickActions: choiceSuggestionProbe{}}
	for _, tc := range []struct {
		name, key              string
		external, legacy, want bool
	}{
		{"renamed Mika", "mika", false, false, true},
		{"ordinary agent named Mika", "", false, false, false},
		{"channel", "mika", true, false, false},
		{"legacy suggestion footer", "mika", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			base := testutil.New(pool, "", "")
			tag := uuid.NewString()
			w := base.Workspace(t, "Decisions", "choice-"+tag)
			u := base.User(t, "Reviewer", tag+"@example.test")
			fx := testutil.New(pool, w, u)
			rt := fx.Runtime(t, "Pi")
			cols := testutil.Cols{}
			name := "Mika"
			if tc.key != "" {
				cols["system_key"] = tc.key
				name = "Chief"
			}
			agent := fx.Agent(t, name, rt, cols)
			chat := fx.ChatSession(t, agent)
			input := fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "chat_session_id": chat})
			fx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "user", "content": "需要决定什么？", "task_id": input, "channel_ingested": tc.external})
			task := db.AgentTaskQueue{ID: util.MustParseUUID(input), AgentID: util.MustParseUUID(agent), ChatInputTaskID: util.MustParseUUID(input), ChatSessionID: util.MustParseUUID(chat)}
			raw := `{"choices":["退回后端修正","保持现状，先讨论"]}`
			if tc.legacy {
				raw = `[{"label":"approve","prompt":"hidden","decision":true}]`
			}
			result, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "如何处理？\n" + chatQuickActionsFence + raw + "\n\x60\x60\x60"})
			msg, err := svc.writeChatCompletionOutcome(ctx, q, task, result)
			if err != nil || msg == nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pool.Exec(context.Background(), "DELETE FROM chat_message WHERE id=$1", msg.ID) })
			stored, err := q.GetChatMessageByTaskAssistant(ctx, task.ID)
			if err != nil || stored.Content != "如何处理？" {
				t.Fatalf("bad reply: %v %q", err, stored.Content)
			}
			var actions []protocol.ChatQuickAction
			if err := json.Unmarshal(stored.QuickActions, &actions); err != nil {
				t.Fatal(err)
			}
			if !tc.want {
				if len(actions) > 0 {
					t.Fatal("unexpected options")
				}
				return
			}
			if len(actions) != 2 || !actions[0].Decision || !actions[1].Decision || actions[0].Prompt != "退回后端修正" || actions[0].Label != actions[0].Prompt || actions[1].Label != actions[1].Prompt {
				t.Fatalf("options not retained: %+v", actions)
			}
			if svc.chatQuickActionsEligible(ctx, task, msg) {
				t.Fatal("would overwrite options with unrelated suggestions")
			}
		})
	}
}

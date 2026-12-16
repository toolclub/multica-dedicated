package workflows

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestConversationEvidenceScopesSemanticConfirmation(t *testing.T) {
	for _, scenario := range []string{"confirm and replay", "unrelated consent header", "plan changed", "new user reply", "wrong message", "terminal task", "wrong task", "consent denied", "feature disabled", "missing checker"} {
		t.Run(scenario, func(t *testing.T) {
			f := setupAPI(t)
			ctx := context.Background()
			f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
			runtime := f.Runtime(t, "Semantic runtime")
			agent := f.Agent(t, "Mika", runtime)
			chat := f.ChatSession(t, agent)
			g := f.graph()
			doc := f.request(t, "POST", "/references", map[string]any{"name": "Semantic plan", "graph": g, "chat_session_id": chat}, 201)
			doc = f.request(t, "POST", "/references/"+doc["id"].(string)+"/apply", map[string]any{"version": version(doc)}, 200)
			id := uid(doc["id"].(string))
			hash := doc["active_plan_hash"].(string)
			prior := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "chat_session_id": chat, "status": "completed", "originator_user_id": f.user, "accountable_user_id": f.user, "initiator_user_id": f.user})
			f.InsertNoID(t, "seeyon_workflow_task_snapshot", testutil.Cols{"task_id": prior, "workspace_id": f.ws, "document_id": id, "revision": 1, "text": "plan", "proposal_plan_hash": hash}, "task_id=$1", prior)
			proposal := f.Insert(t, "chat_message", testutil.Cols{"task_id": prior, "chat_session_id": chat, "role": "assistant", "content": "Review this plan\n```mermaid\nflowchart LR\na-->b\n```"})
			task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "chat_session_id": chat, "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user, "initiator_user_id": f.user})
			proof := ConversationConfirmation{CredentialConsent: scenario == "unrelated consent header", DocumentID: id, ChatID: uid(chat), UserID: uid(f.user), ProposalMessageID: uid(proposal), PlanHash: hash}
			sendCtx := WithConversationConfirmation(WithSelection(ctx, str(id), int32(doc["active_revision"].(float64)), f.user), proof)
			if err := Capture(sendCtx, f.q, uid(f.ws), uid(f.user), uid(chat), pgtype.UUID{}, uid(task)); err != nil {
				t.Fatal(err)
			}
			message := f.Insert(t, "chat_message", testutil.Cols{"task_id": task, "chat_session_id": chat, "role": "user", "content": "就照你刚才画的这个安排吧"})
			evidence, evidenceErr := TaskConversationEvidence(ctx, f.q, uid(f.ws), id, uid(task))
			if evidenceErr != nil || evidence == nil || evidence.MessageID != message {
				t.Fatal("missing bound message evidence")
			}
			o := &Orchestrator{Q: f.q, TX: f.Pool}
			t.Cleanup(func() {
				for _, table := range []string{"seeyon_workflow_operation", "seeyon_workflow_node", "seeyon_workflow_execution"} {
					f.Exec(t, "DELETE FROM "+table+" WHERE workspace_id=$1 AND document_id=$2", f.ws, id)
				}
			})
			checker := func(_ context.Context, user pgtype.UUID, _ db.SeeyonWorkflowDocument, consent bool) error {
				if user != uid(f.user) || consent {
					t.Fatal("untrusted user or consent")
				}
				if scenario == "consent denied" {
					return Fail(409, "credential_sharing_confirmation_required")
				}
				return nil
			}
			requestTask := uid(task)
			requestMessage := message
			switch scenario {
			case "plan changed":
				g.Description = "changed scope"
				doc = f.request(t, "PATCH", "/references/"+str(id), map[string]any{"version": version(doc), "graph": g}, 200)
				f.request(t, "POST", "/references/"+str(id)+"/apply", map[string]any{"version": version(doc)}, 200)
			case "new user reply":
				f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "user", "content": "等一下，不要开始"})
			case "terminal task":
				f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task)
			case "wrong message":
				requestMessage = proposal
			case "wrong task":
				requestTask = uid(prior)
			case "feature disabled":
				f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 200)
			}
			var check ConversationConfirmationChecker = checker
			if scenario == "missing checker" {
				check = nil
			}
			_, err := o.ConfirmMessage(ctx, uid(f.ws), id, requestTask, requestMessage, hash, check)
			if scenario != "confirm and replay" && scenario != "unrelated consent header" {
				if err == nil {
					t.Fatal("invalid confirmation accepted")
				}
				if f.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1", id) != 0 {
					t.Fatal("invalid activation persisted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			f.Exec(t, "UPDATE seeyon_workflow_execution SET state='paused' WHERE document_id=$1", id)
			state, err := o.ConfirmMessage(ctx, uid(f.ws), id, requestTask, requestMessage, hash, check)
			if err != nil || state.State != "paused" {
				t.Fatalf("replay changed paused execution: %+v %v", state, err)
			}
			if f.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1", id) != 1 {
				t.Fatal("duplicate activation")
			}
		})
	}
}

func TestConversationEvidenceReadFailureIsNotMissingEvidence(t *testing.T) {
	f := setupAPI(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if evidence, err := TaskConversationEvidence(ctx, f.q, uid(f.ws), uid(f.project), uid(f.user)); err == nil || evidence != nil {
		t.Fatal("failed read was presented as absent confirmation evidence")
	}
}

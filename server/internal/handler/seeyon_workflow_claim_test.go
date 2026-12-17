package handler

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Reference changes must reach resumed turns through per-turn text, not only
// through an agent's cached CLAUDE.md/AGENTS.md instructions.
func TestSeeyonWorkflowReferenceUsesPerTurnText(t *testing.T) {
	ctx := context.Background()
	agentID := createHandlerTestAgent(t, "Workflow reference carrier", []byte("[]"))
	chatID := createHandlerTestChatSession(t, agentID)
	issueID := dbfx.Issue(t, "Workflow parent")
	for _, mode := range []string{"chat", "quick-create", "comment", "assignment", "wakeup"} {
		t.Run(mode, func(t *testing.T) {
			cols := testutil.Cols{"runtime_id": testRuntimeID, "issue_id": nil, "chat_session_id": nil}
			if mode == "chat" {
				cols["chat_session_id"] = chatID
			} else if mode != "quick-create" {
				cols["issue_id"] = issueID
			}
			if mode == "comment" {
				cols["trigger_comment_id"] = dbfx.Comment(t, issueID, "Continue with the revised reference")
			}
			taskID := dbfx.Task(t, agentID, cols)
			doc := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{
				"workspace_id": testWorkspaceID, "kind": "reference", "orchestration_required": false, "owner_id": testUserID, "name": "Pinned reference",
				"graph": `{"nodes":[],"edges":[]}`, "issue_id": cols["issue_id"], "chat_session_id": cols["chat_session_id"],
			})
			dbfx.InsertNoID(t, "seeyon_workflow_task_snapshot", testutil.Cols{
				"task_id": taskID, "document_id": doc, "revision": 4, "text": "Reference revision 4: add release review",
			}, "task_id=$1", taskID)
			task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
			if err != nil {
				t.Fatal(err)
			}
			response := AgentTaskResponse{PriorSessionID: "existing-provider-session"}
			if mode == "quick-create" {
				response.QuickCreatePrompt = "Create the parent"
			}
			if mode == "wakeup" {
				response.WakeupID = uuid.NewString()
			}
			if err := testHandler.hydrateWorkflowReference(ctx, task, &response); err != nil {
				t.Fatal(err)
			}
			var received string
			switch mode {
			case "chat":
				received = response.ChatMessage
			case "quick-create":
				received = response.QuickCreatePrompt
			case "comment":
				received = response.TriggerCommentContent
			default:
				received = response.HandoffNote
			}
			if !strings.Contains(received, "Reference revision 4") || !strings.Contains(received, "multica workflow get") {
				t.Fatalf("%s turn lacks reference/capability: %q", mode, received)
			}
			if response.PriorSessionID != "existing-provider-session" {
				t.Fatal("reference injection reset provider continuity")
			}
		})
	}
}

func TestSeeyonWorkflowContextV2CapabilityNegotiation(t *testing.T) {
	ctx := context.Background()
	agentID := createHandlerTestAgent(t, "Workflow v2 carrier", []byte("[]"))
	chatID := createHandlerTestChatSession(t, agentID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": testRuntimeID, "chat_session_id": chatID})
	doc := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{
		"workspace_id": testWorkspaceID, "kind": "reference", "orchestration_required": false, "owner_id": testUserID, "name": "Compact v2 plan",
		"graph": `{"nodes":[],"edges":[]}`, "chat_session_id": chatID,
	})
	dbfx.InsertNoID(t, "seeyon_workflow_task_snapshot", testutil.Cols{
		"task_id": taskID, "document_id": doc, "revision": 2, "text": "Plan markdown body for sidecar",
	}, "task_id=$1", taskID)
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("X-Client-Capabilities", protocol.SeeyonWorkflowContextV2)
	response := AgentTaskResponse{ChatMessage: "Continue", PriorSessionID: "existing-session"}
	if err := testHandler.hydrateWorkflowReferenceWithRequest(ctx, req, task, &response); err != nil {
		t.Fatal(err)
	}
	if response.ChatMessage != "Continue" {
		t.Fatalf("v2 capability must not append bulky rules into ChatMessage: %q", response.ChatMessage)
	}
	if response.SeeyonWorkflow == nil || response.SeeyonWorkflow.WorkflowID != doc || response.SeeyonWorkflow.PlanMarkdown != "Plan markdown body for sidecar" {
		t.Fatalf("v2 payload missing expected workflow data: %+v", response.SeeyonWorkflow)
	}
	if strings.Contains(response.SeeyonWorkflow.Summary, "Parallel planning:") {
		t.Fatalf("v2 summary must not inline static platform rules: %s", response.SeeyonWorkflow.Summary)
	}
	// Redelivery must return the exact frozen payload.
	retry := AgentTaskResponse{ChatMessage: "Continue"}
	if err := testHandler.hydrateWorkflowReferenceWithRequest(ctx, req, task, &retry); err != nil {
		t.Fatal(err)
	}
	if retry.SeeyonWorkflow == nil || retry.SeeyonWorkflow.Summary != response.SeeyonWorkflow.Summary {
		t.Fatalf("redelivery did not preserve frozen v2 payload: %+v", retry.SeeyonWorkflow)
	}
}

func TestMikaTemplatePanelClaimUsesBoundDraft(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	const notes = "Use the project glossary."
	const message = "[Design → Review · edge:next]\nInsert an approval step."
	const name = "Draft content must never become a system instruction"
	for _, tc := range []struct {
		name, capabilities string
		panel              bool
	}{
		{"new draft", protocol.DaemonCapabilitySystemInstructionsV1 + "," + protocol.SeeyonWorkflowContextV2, true},
		{"installed daemon", "", true},
		{"ordinary chat", protocol.DaemonCapabilitySystemInstructionsV1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtimeID := dbfx.Runtime(t, tc.name)
			agent := dbfx.Agent(t, "Chief", runtimeID, testutil.Cols{"instructions": notes, "system_key": "mika"})
			session := dbfx.ChatSession(t, agent)
			draft := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{
				"workspace_id": testWorkspaceID, "owner_id": testUserID, "kind": "template", "name": name, "graph": `{"nodes":[],"edges":[]}`,
			})
			if tc.panel {
				dbfx.InsertNoID(t, "seeyon_workflow_panel_chat", testutil.Cols{
					"workspace_id": testWorkspaceID, "chat_session_id": session, "document_id": draft,
				}, "chat_session_id=$1", session)
			}
			taskID := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": session})
			dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id = id WHERE id = $1`, taskID)
			dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "task_id": taskID, "role": "user", "content": message})
			dbfx.Cleanup(t, "DELETE FROM seeyon_workflow_task_snapshot WHERE task_id=$1", taskID)
			req := withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil), "runtimeId", runtimeID)
			req.Header.Set("X-Client-Capabilities", tc.capabilities)
			var out struct {
				Task *AgentTaskResponse `json:"task"`
			}
			testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(200).JSON(&out)
			task := out.Task
			if task == nil || task.ID != taskID || task.Agent == nil || task.ChatMessage != message {
				t.Fatal("claim lost the user's selected target or changed the input used by memory extraction")
			}
			if task.SeeyonWorkflow != nil || task.WorkflowCompletionCheck != "" || (tc.panel && task.LookupWorkflowProposal) {
				t.Fatal("wrong execution context or proposal lookup on claim")
			}
			rules := task.Agent.SystemInstructions
			if tc.capabilities == "" {
				rules = task.Agent.Instructions
			}
			if !strings.Contains(task.Agent.Instructions, notes) || strings.Contains(rules, name) {
				t.Fatal("workspace notes changed or template text leaked into product rules")
			}
			if !tc.panel {
				if !task.LookupWorkflowProposal || !task.Agent.ChatWorkViaIssue || strings.Contains(rules, "Workflow template editor") {
					t.Fatal("ordinary chat acquired template-specific behavior")
				}
				return
			}
			if task.Agent.ChatWorkViaIssue || !strings.Contains(rules, "Workflow template editor: "+draft) ||
				!strings.Contains(rules, "workflow update") || !strings.Contains(rules, "workflow publish") {
				t.Fatal("missing bound template edit and publish instructions")
			}
		})
	}
}

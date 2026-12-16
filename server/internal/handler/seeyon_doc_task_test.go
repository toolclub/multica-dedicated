package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// A reply with no mention still targets the discussion's agent. Confirm the
// recipient before writing and transfer the credential snapshot on coalescing.
func TestSeeyonDocDiscussionSharedCredentials(t *testing.T) {
	wireVariables(t)
	receiver, id := seedConfirmationAgent(t, "doc-shared-credentials", "Use $DOC_TOKEN")
	requireCredentialSharingConfirmation(t, receiver)
	setConfirmationVariable(t, "DOC_TOKEN", "first")
	second := dbfx.User(t, "Reply author", "doc-shared-reply@test.invalid")
	dbfx.Member(t, receiver, second, "member")
	if _, err := testHandler.Variables.SetVariable(t.Context(), parseUUID(second), "DOC_TOKEN", "second", nil, parseUUID(testUserID)); err != nil {
		t.Fatal(err)
	}
	var doc DocResponse
	req := withWorkspaceMemberContext(t, newRequest(http.MethodPost, "/api/docs", map[string]string{"title": "Runbook", "content": "Original", "visibility": "workspace"}), receiver)
	testutil.Call(t, testHandler.CreateDoc, req).Want(201).JSON(&doc)
	dbfx.Cleanup(t, "DELETE FROM doc WHERE id=$1", doc.ID)
	for _, table := range []string{"doc_version", "doc_revision", "doc_collab_state", "doc_comment", "agent_task_queue"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE doc_id=$1", doc.ID)
	}
	post := func(user string, body map[string]any, confirmed bool) DocCommentResponse {
		t.Helper()
		req := withWorkspaceMemberContextFor(t, withURLParam(newRequest(http.MethodPost, "/comments", body), "id", doc.ID), receiver, user)
		var response DocCommentResponse
		if confirmed {
			req.Header.Set(sharing.ConfirmationHeader, "1")
			testutil.Call(t, testHandler.CreateDocComment, req).Want(http.StatusCreated).JSON(&response)
		} else {
			var refusal struct {
				Code  string
				Names []string
			}
			testutil.Call(t, testHandler.CreateDocComment, req).Want(http.StatusConflict).JSON(&refusal)
			if refusal.Code != credentialSharingConfirmationCode || len(refusal.Names) != 1 || refusal.Names[0] != "DOC_TOKEN" {
				t.Fatalf("unexpected refusal: %+v", refusal)
			}
		}
		return response
	}
	check := func(user, value string, comments int) string {
		t.Helper()
		var count int
		dbfx.QueryRow(t, "SELECT count(*) FROM doc_comment WHERE doc_id=$1", doc.ID).Scan(&count)
		tasks := docTasksFor(t, doc.ID)
		if count != comments || len(tasks) != 1 || tasks[0].Originator != user {
			t.Fatalf("unexpected comments or duplicate dispatch: %d, %+v", count, tasks)
		}
		task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(tasks[0].ID))
		if err != nil {
			t.Fatal(err)
		}
		values, err := testHandler.Variables.OpenOverlay(task.RuntimeCredentialOverlay)
		if err != nil || values["DOC_TOKEN"] != value || task.WorkspaceID != parseUUID(receiver) {
			t.Fatal("wrong dispatch workspace or credential snapshot")
		}
		return tasks[0].ID
	}
	initial := map[string]any{"content": "Review [@Agent](mention://agent/" + id + ")", "anchor_quote": "Original"}
	post(testUserID, initial, false)
	root := post(testUserID, initial, true)
	taskID := check(testUserID, "first", 1)
	dbfx.Cleanup(t, "DELETE FROM task_variable_use WHERE task_id=$1", taskID)
	reply := map[string]any{"content": "Also verify the examples", "parent_id": root.ID}
	post(second, reply, false)
	check(testUserID, "first", 1)
	post(second, reply, true)
	if check(second, "second", 2) != taskID {
		t.Fatal("reply replaced the queued discussion")
	}
	for _, user := range []string{testUserID, second} {
		rec, usage := callCredentialUsage(t, receiver, loadMemberRow(t, receiver, user), "")
		if rec.Code != 200 || len(usage.Entries) != 1 || len(usage.Entries[0].Variables) != 1 || usage.Entries[0].Variables[0] != "DOC_TOKEN" {
			t.Fatal("receiver lost the document credential audit")
		}
	}
	agent, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	publisher, owner := uuidToString(agent.WorkspaceID), uuidToString(agent.OwnerID)
	const model = "test-doc-sharing"
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed',started_at=now(),completed_at=now() WHERE id=$1", taskID)
	dbfx.Exec(t, "INSERT INTO task_usage(task_id,provider,model,input_tokens,output_tokens,cost_usd_ticks) VALUES($1,'cost-test',$2,123,15,501)", taskID, model)
	dbfx.Cleanup(t, "DELETE FROM task_usage WHERE task_id=$1", taskID)
	dbfx.Cleanup(t, "DELETE FROM task_usage_hourly WHERE model=$1", model)
	rollUpHourlyUsage(t)
	rec, entries := shareUsageEntries(t, &sharing.API{Q: testHandler.Queries}, publisher, owner, id)
	if rec.Code != 200 || len(entries) != 1 || entries[0].WorkspaceID != receiver || entries[0].Calls != 1 || entries[0].InputTokens != 123 || entries[0].CostUSDTicks == nil || *entries[0].CostUSDTicks != 501 {
		t.Fatalf("incorrect doc usage: %+v", entries)
	}
	daily := findDailyRow(t, getUsageDaily(t, owner, publisher), model)
	byAgent := findByAgentRow(t, getUsageByAgent(t, owner, publisher), id, model)
	if daily.SharedInputTokens != 123 || byAgent.SharedInputTokens != 123 {
		t.Fatal("publisher missing document usage")
	}
}

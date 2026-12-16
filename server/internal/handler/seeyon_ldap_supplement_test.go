package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestLDAPTaskControlClaimsAndAcknowledgesSupplements(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	h, directory, f := ldapTestHandler(t)
	employee := ldapEmployee(t, h, directory, f, "supplement-owner")
	f.UserID = employee.User.ID
	f.WorkspaceID = f.Workspace(t, "LDAP supplement", "supp-"+uuid.NewString()[:8])
	runtimeID := f.Runtime(t, "Claude supplement runtime", testutil.Cols{"daemon_id": "ldap-supplement-daemon", "provider": "claude"})
	agentID := f.Agent(t, "Supplement agent", runtimeID)
	issueID := f.Issue(t, "Running workflow coordination")
	taskID := f.Task(t, agentID, testutil.Cols{
		"issue_id": issueID, "runtime_id": runtimeID,
		"originator_user_id": employee.User.ID, "accountable_user_id": employee.User.ID,
		"status": "running", "dispatched_at": testutil.Raw("now()"),
	})
	commentID := f.Comment(t, issueID, "Keep the agreed demo scope")
	f.InsertNoID(t, "task_supplement_capability", testutil.Cols{
		"task_id": taskID, "workspace_id": f.WorkspaceID, "issue_id": issueID, "capability": "task-supplement-v1",
	}, "task_id=$1", taskID)
	f.InsertNoID(t, "task_supplement", testutil.Cols{
		"task_id": taskID, "workspace_id": f.WorkspaceID, "issue_id": issueID, "comment_id": commentID,
		"author_id": employee.User.ID, "client_request_id": uuid.NewString(), "status": "pending",
	}, "task_id=$1", taskID)
	task, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := h.Queries.GetAgentRuntime(context.Background(), parseUUID(runtimeID))
	if err != nil {
		t.Fatal(err)
	}
	binding, err := h.LDAP.Check(context.Background(), parseUUID(employee.User.ID))
	if err != nil {
		t.Fatal(err)
	}
	control, err := h.ldapControlToken(task, runtime, binding)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(h.LDAPDaemonAuth(middleware.DaemonAuth(h.Queries, nil, nil)))
	router.Post("/api/daemon/tasks/{taskId}/context-receipt", h.ReportTaskContextReceipt)
	router.Post("/api/daemon/tasks/{taskId}/rate-limits", h.ReportTaskRateLimits)
	router.Post("/api/daemon/tasks/{taskId}/environments", h.ReportTaskEnvironments)
	router.Post("/api/daemon/tasks/{taskId}/environment-configs", h.ReportTaskEnvironmentConfigs)
	router.Post("/api/daemon/tasks/{taskId}/supplements/claim", h.ClaimTaskSupplement)
	router.Post("/api/daemon/tasks/{taskId}/supplements/{commentId}/ack", h.AckTaskSupplement)
	router.Get("/api/daemon/tasks/{taskId}/status", h.GetTaskStatus)
	router.Post("/api/daemon/tasks/{taskId}/cancel-ack", h.AckTaskCancelled)
	base := "/api/daemon/tasks/" + taskID

	f.Cleanup(t, "DELETE FROM task_context_receipt WHERE task_id=$1", taskID)
	f.Cleanup(t, "DELETE FROM runtime_rate_limit WHERE runtime_id=$1", runtimeID)
	f.Cleanup(t, "DELETE FROM issue_environment_config WHERE task_id=$1", taskID)
	testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodPost, base+"/context-receipt", control, map[string]any{"receipt": sampleContextReceipt()})).Want(http.StatusNoContent)
	testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodPost, base+"/rate-limits", control, map[string]any{"rate_limits": sampleRateLimits(time.Now(), 35)})).Want(http.StatusNoContent)
	for _, path := range []string{"/environments", "/environment-configs"} {
		testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodPost, base+path, control, map[string]any{"environments": []any{}})).Want(200)
	}
	testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodGet, base+"/context-receipt", control, nil)).Want(401)
	var claimed struct {
		CommentID string `json:"comment_id"`
		Content   string `json:"content"`
	}
	testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodPost, base+"/supplements/claim", control, nil)).Want(200).JSON(&claimed)
	if claimed.CommentID != commentID || claimed.Content != "Keep the agreed demo scope" {
		t.Fatalf("wrong supplement delivered: %+v", claimed)
	}
	var receipt taskSupplementReceiptResponse
	testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodPost, base+"/supplements/"+commentID+"/ack", control, map[string]bool{"delivered": true})).Want(200).JSON(&receipt)
	if receipt.Status != "delivered" {
		t.Fatalf("supplement was not acknowledged: %+v", receipt)
	}
	for _, path := range []string{
		"/api/daemon/tasks/" + uuid.NewString() + "/supplements/claim",
		base + "/unrelated/claim",
		base + "/unrelated/" + commentID + "/ack",
		"/api/daemon/tasks/claim",
	} {
		testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodPost, path, control, nil)).Want(401)
	}
	testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodGet, base+"/supplements/claim", control, nil)).Want(401)
	for subject := range directory.profiles {
		directory.disabled[subject] = true
	}
	testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodPost, base+"/supplements/claim", control, nil)).Want(403)
	testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodPost, base+"/supplements/"+commentID+"/ack", control, map[string]bool{"delivered": true})).Want(401)
	testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodGet, base+"/status", control, nil)).Want(200)
	testutil.Call(t, router.ServeHTTP, ldapRequest(http.MethodPost, base+"/cancel-ack", control, nil)).Want(200)
}

package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/webhooksign"
)

func TestSeeyonLDAPWebhookHTTPBoundary(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	r := chi.NewRouter()
	r.Use(testHandler.LDAPBoundary)
	r.Post("/api/webhooks/autopilots/{token}", testHandler.HandleAutopilotWebhook)
	for _, method := range []string{"GET", "HEAD", "PUT", "DELETE"} {
		testutil.Call(t, r.ServeHTTP, testutil.JSONRequest(method, "/api/webhooks/autopilots/awt_unknown", nil)).Want(http.StatusMethodNotAllowed)
	}
	testutil.Call(t, r.ServeHTTP, testutil.JSONRequest("POST", "/api/webhooks/autopilots/awt_unknown", map[string]any{})).Want(404)
	for _, path := range []string{"/api/webhooks/github", "/api/webhooks/stripe", "/api/webhooks/vcs/test", "/api/webhooks/autopilots/awt_unknown/extra"} {
		testutil.Call(t, r.ServeHTTP, testutil.JSONRequest("POST", path, map[string]any{})).Want(403)
	}
}

func TestSeeyonWebhookMulticaSignatureAndDedupe(t *testing.T) {
	agent := dbfx.Agent(t, "Multica webhook receiver", testRuntimeID)
	ap := dbfx.Insert(t, "autopilot", testutil.Cols{"workspace_id": testWorkspaceID, "title": "Multica webhook test", "assignee_id": agent, "status": "active", "execution_mode": "run_only", "created_by_type": "member", "created_by_id": testUserID})
	trigger := createWebhookTriggerViaHandler(t, ap)
	dbfx.Exec(t, "UPDATE autopilot_trigger SET signing_secret='test-secret' WHERE id=$1", trigger.ID)
	body := `{"event":"issue.status_changed","issue":{"title":"test"}}`
	headers := map[string]string{"X-Multica-Signature-256": webhooksign.Sign("test-secret", []byte(body)), "X-Multica-Delivery": "delivery-one"}
	first := postWebhook(t, *trigger.WebhookToken, body, headers)
	run := requireAcceptedWebhookResponse(t, first)
	second := postWebhook(t, *trigger.WebhookToken, body, headers)
	if second.Code != 200 {
		t.Fatalf("duplicate: %d %s", second.Code, second.Body.String())
	}
	var count int
	if err := testPool.QueryRow(context.Background(), "SELECT count(*) FROM autopilot_run WHERE autopilot_id=$1", ap).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if run == "" || count != 1 {
		t.Fatalf("expected one admitted run, got %d", count)
	}
}

func TestSeeyonWebhookWorkerRejectsUnverifiedRecovery(t *testing.T) {
	for _, signature := range []string{"missing", "invalid"} {
		t.Run(signature, func(t *testing.T) {
			agent := dbfx.Agent(t, "Unverified receiver", testRuntimeID)
			ap := dbfx.Insert(t, "autopilot", testutil.Cols{"workspace_id": testWorkspaceID, "title": "Unverified test", "assignee_id": agent, "status": "active", "execution_mode": "run_only", "created_by_type": "member", "created_by_id": testUserID})
			trigger := createWebhookTriggerViaHandler(t, ap)
			delivery := dbfx.Insert(t, "webhook_delivery", testutil.Cols{"workspace_id": testWorkspaceID, "autopilot_id": ap, "trigger_id": trigger.ID, "provider": "generic", "event": "test", "signature_status": signature, "status": "queued", "raw_body": []byte(`{}`)})
			worker := NewWebhookDeliveryWorker(testHandler)
			// Other tests may leave accepted deliveries queued; drain until ours is rejected.
			for i := 0; i < 100; i++ {
				worked, err := worker.ProcessNext(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				var status string
				if err := testPool.QueryRow(context.Background(), "SELECT status FROM webhook_delivery WHERE id=$1", delivery).Scan(&status); err != nil {
					t.Fatal(err)
				}
				if status == "rejected" {
					break
				}
				if !worked || i == 99 {
					t.Fatalf("unverified delivery status=%s", status)
				}
			}
			var runs int
			if err := testPool.QueryRow(context.Background(), "SELECT count(*) FROM autopilot_run WHERE autopilot_id=$1", ap).Scan(&runs); err != nil {
				t.Fatal(err)
			}
			if runs != 0 {
				t.Fatalf("unverified request dispatched %d runs", runs)
			}
			// Simulate a legacy interrupted rejection before testing the authenticated replay.
			dbfx.Exec(t, "UPDATE webhook_delivery SET status='queued' WHERE id=$1", delivery)
			req := withURLParam(withURLParam(newRequest("POST", "/replay", nil), "id", ap), "deliveryId", delivery)
			testutil.Call(t, testHandler.ReplayAutopilotDelivery, req).Want(400)
		})
	}
}

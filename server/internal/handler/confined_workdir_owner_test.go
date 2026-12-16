package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func readConfinedWorkdirColumn(t *testing.T, agentID string) string {
	t.Helper()
	var stored string
	if err := testPool.QueryRow(context.Background(), `
		SELECT COALESCE(confined_workdir, '') FROM agent WHERE id = $1
	`, agentID).Scan(&stored); err != nil {
		t.Fatalf("read confined_workdir: %v", err)
	}
	return stored
}

func TestUpdateAgent_ConfinedWorkdirOwnerOnly(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID, ownerID := allowlistFixture(t)
	if _, err := testPool.Exec(context.Background(), `
		UPDATE agent SET confined_workdir = $2, description = 'original' WHERE id = $1
	`, agentID, "/work/original"); err != nil {
		t.Fatalf("seed confined_workdir: %v", err)
	}

	w := httptest.NewRecorder()
	testHandler.UpdateAgent(w, withURLParam(newRequest(
		http.MethodPut, "/api/agents/"+agentID,
		map[string]any{
			"description":      "admin sweep",
			"confined_workdir": "/work/retarget",
		},
	), "id", agentID))
	if w.Code != http.StatusForbidden {
		t.Fatalf("admin retarget: got %d: %s", w.Code, w.Body.String())
	}
	if got := readConfinedWorkdirColumn(t, agentID); got != "/work/original" {
		t.Fatalf("admin retarget persisted %q", got)
	}

	w = httptest.NewRecorder()
	testHandler.UpdateAgent(w, withURLParam(newRequest(
		http.MethodPut, "/api/agents/"+agentID,
		map[string]any{
			"description":      "admin description",
			"confined_workdir": "/work/original",
		},
	), "id", agentID))
	if w.Code != http.StatusOK {
		t.Fatalf("admin echo of the stored path: got %d: %s", w.Code, w.Body.String())
	}
	if got := readConfinedWorkdirColumn(t, agentID); got != "/work/original" {
		t.Fatalf("echo changed the path to %q", got)
	}

	w = httptest.NewRecorder()
	testHandler.UpdateAgent(w, withURLParam(newRequestAs(
		ownerID, http.MethodPut, "/api/agents/"+agentID,
		map[string]any{"confined_workdir": "/work/owner"},
	), "id", agentID))
	if w.Code != http.StatusOK {
		t.Fatalf("owner update: got %d: %s", w.Code, w.Body.String())
	}
	if got := readConfinedWorkdirColumn(t, agentID); got != "/work/owner" {
		t.Fatalf("owner path = %q", got)
	}
}

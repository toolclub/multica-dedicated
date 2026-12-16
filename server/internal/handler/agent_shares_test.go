package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"bytes"
	"net/http/httptest"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// withURLParam2 installs two chi URL params on one route context.
func withURLParam2(req *http.Request, k1, v1, k2, v2 string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(k1, v1)
	rctx.URLParams.Add(k2, v2)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

// seedWorkspace creates an isolated workspace whose only member is a fresh
// owner account, and removes both afterwards. by AI.Coding
func seedWorkspace(t *testing.T, slug string) (workspaceID, ownerID string) {
	t.Helper()
	ctx := context.Background()
	ownerID = insertTestUser(t, slug+"-owner@multica.test")
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ($1, $2, '', 'WRK') RETURNING id
	`, slug, slug).Scan(&workspaceID); err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, workspaceID)
	})
	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')
	`, workspaceID, ownerID); err != nil {
		t.Fatalf("add owner member: %v", err)
	}
	// The sharer (testUserID) must belong to the workspace they publish into
	// (spec S-13). Make them a plain member so the sharing tests can act.
	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')
		ON CONFLICT DO NOTHING
	`, workspaceID, testUserID); err != nil {
		t.Fatalf("add sharer member: %v", err)
	}
	return workspaceID, ownerID
}

func addWorkspaceMember(t *testing.T, workspaceID, email, role string) string {
	t.Helper()
	userID := insertTestUser(t, email)
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, $3)
	`, workspaceID, userID, role); err != nil {
		t.Fatalf("add member: %v", err)
	}
	return userID
}

func decodeShares(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var out struct {
		Shares []map[string]any `json:"shares"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode shares: %v (%s)", err, body)
	}
	return out.Shares
}

// Publisher side: share, list, revoke.
func TestAgentSharePublisherRoundTrip(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := dbfx.Agent(t, "share-publisher-agent", handlerTestRuntimeID(t))
	wsB, _ := seedWorkspace(t, "share-receiver")

	testutil.Call(t, testHandler.CreateAgentShare,
		withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/shares", map[string]any{
			"workspace_id": wsB,
		}), "id", agentID)).Want(http.StatusCreated)

	w := testutil.Call(t, testHandler.ListAgentShares,
		withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/shares", nil), "id", agentID)).
		Want(http.StatusOK)
	shares := decodeShares(t, w.Body.Bytes())
	if len(shares) != 1 || shares[0]["workspace_id"] != wsB {
		t.Fatalf("shares = %v", shares)
	}

	testutil.Call(t, testHandler.DeleteAgentShare,
		withURLParam2(newRequest(http.MethodDelete, "/api/agents/"+agentID+"/shares/"+wsB, nil),
			"id", agentID, "workspaceID", wsB)).Want(http.StatusOK)

	w = testutil.Call(t, testHandler.ListAgentShares,
		withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/shares", nil), "id", agentID)).
		Want(http.StatusOK)
	if len(decodeShares(t, w.Body.Bytes())) != 0 {
		t.Fatalf("share survived revoke: %s", w.Body.String())
	}
}

// Sharing with yourself or with a workspace that does not exist is refused
// (spec S-13).
func TestAgentShareValidation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := dbfx.Agent(t, "share-validation-agent", handlerTestRuntimeID(t))

	testutil.Call(t, testHandler.CreateAgentShare,
		withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/shares", map[string]any{
			"workspace_id": testWorkspaceID,
		}), "id", agentID)).Want(http.StatusBadRequest)

	testutil.Call(t, testHandler.CreateAgentShare,
		withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/shares", map[string]any{
			"workspace_id": "44444444-4444-4444-4444-444444444444",
		}), "id", agentID)).Want(http.StatusBadRequest)

	// A workspace the sharer has no standing in is refused (spec S-13).
	var foreignWorkspace string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ('Foreign', 'share-validation-foreign', '', 'FRN') RETURNING id
	`).Scan(&foreignWorkspace); err != nil {
		t.Fatalf("insert foreign workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, foreignWorkspace)
	})
	testutil.Call(t, testHandler.CreateAgentShare,
		withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/shares", map[string]any{
			"workspace_id": foreignWorkspace,
		}), "id", agentID)).Want(http.StatusForbidden)
}

// The receiving side removes the share: its owner may, a plain member may not
// (spec R2).
func TestAgentShareReceiverRemoval(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := dbfx.Agent(t, "share-receiver-removal-agent", handlerTestRuntimeID(t))
	wsB, wsBOwner := seedWorkspace(t, "share-removal")
	memberID := addWorkspaceMember(t, wsB, "share-removal-member@multica.test", "member")

	testutil.Call(t, testHandler.CreateAgentShare,
		withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/shares", map[string]any{
			"workspace_id": wsB,
		}), "id", agentID)).Want(http.StatusCreated)

	// A plain member cannot remove it.
	req := newRequestAs(memberID, http.MethodDelete, "/api/workspaces/"+wsB+"/shares/"+agentID, nil)
	req.Header.Set("X-Workspace-ID", wsB)
	testutil.Call(t, testHandler.RemoveWorkspaceShare,
		withURLParam(req, "agentID", agentID)).Want(http.StatusForbidden)

	// The receiving owner can.
	req = newRequestAs(wsBOwner, http.MethodDelete, "/api/workspaces/"+wsB+"/shares/"+agentID, nil)
	req.Header.Set("X-Workspace-ID", wsB)
	testutil.Call(t, testHandler.RemoveWorkspaceShare,
		withURLParam(req, "agentID", agentID)).Want(http.StatusOK)

	var remaining int
	testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM agent_workspace_share WHERE agent_id = $1`, agentID).Scan(&remaining)
	if remaining != 0 {
		t.Fatalf("share row survived receiver removal: %d", remaining)
	}
}

// A shared agent is visible to every member of the receiving workspace, and its
// response carries the names it needs configured (spec S-3/S-16).
func TestSharedAgentVisibleWithRequiredVariables(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := dbfx.Agent(t, "share-visible-agent", handlerTestRuntimeID(t), testutil.Cols{
		"instructions": "deploy with $GITLAB_TOKEN",
	})
	wsB, _ := seedWorkspace(t, "share-visible")
	memberID := addWorkspaceMember(t, wsB, "share-visible-member@multica.test", "member")

	testutil.Call(t, testHandler.CreateAgentShare,
		withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/shares", map[string]any{
			"workspace_id": wsB,
		}), "id", agentID)).Want(http.StatusCreated)

	req := newRequestAs(memberID, http.MethodGet, "/api/agents", nil)
	req.Header.Set("X-Workspace-ID", wsB)
	w := testutil.Call(t, testHandler.ListAgents, req).Want(http.StatusOK)

	var out []struct {
		ID                string   `json:"id"`
		RequiredVariables []string `json:"required_variables"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode agents: %v", err)
	}
	found := false
	for _, a := range out {
		if a.ID != agentID {
			continue
		}
		found = true
		if len(a.RequiredVariables) != 1 || a.RequiredVariables[0] != "GITLAB_TOKEN" {
			t.Fatalf("required_variables = %v", a.RequiredVariables)
		}
	}
	if !found {
		t.Fatalf("receiving member did not see the shared agent: %s", w.Body.String())
	}
}

// Editing is scoped to the agent's own workspace: a receiving-workspace owner
// cannot modify the shared agent (spec S-5).
func TestSharedAgentNotEditableFromReceivingWorkspace(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := dbfx.Agent(t, "share-readonly-agent", handlerTestRuntimeID(t))
	wsB, wsBOwner := seedWorkspace(t, "share-readonly")

	testutil.Call(t, testHandler.CreateAgentShare,
		withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/shares", map[string]any{
			"workspace_id": wsB,
		}), "id", agentID)).Want(http.StatusCreated)

	req := newRequestAs(wsBOwner, http.MethodPatch, "/api/agents/"+agentID, map[string]any{
		"name": "renamed-from-receiver",
	})
	req.Header.Set("X-Workspace-ID", wsB)
	w := httptest.NewRecorder()
	testHandler.UpdateAgent(w, withURLParam(req, "id", agentID))
	if w.Code != http.StatusNotFound && w.Code != http.StatusForbidden {
		t.Fatalf("receiving owner could edit a foreign agent: %d %s", w.Code, w.Body.String())
	}
	var name string
	testPool.QueryRow(context.Background(), `SELECT name FROM agent WHERE id = $1`, agentID).Scan(&name)
	if name != "share-readonly-agent" {
		t.Fatalf("agent name changed to %q", name)
	}
}

// The receiving workspace must not see the publisher's sensitive configuration
// (spec S-12).
func TestSharedAgentHidesSensitiveConfig(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := dbfx.Agent(t, "share-secret-agent", handlerTestRuntimeID(t), testutil.Cols{
		"custom_env": testutil.Raw(`'{"SECRET_KEY":"agent-defined"}'::jsonb`),
		"mcp_config": testutil.Raw(`'{"mcpServers":{"x":{"env":{"TOKEN":"agent-token"}}}}'::jsonb`),
	})
	wsB, wsBOwner := seedWorkspace(t, "share-secret")

	testutil.Call(t, testHandler.CreateAgentShare,
		withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/shares", map[string]any{
			"workspace_id": wsB,
		}), "id", agentID)).Want(http.StatusCreated)

	req := newRequestAs(wsBOwner, http.MethodGet, "/api/agents/"+agentID, nil)
	req.Header.Set("X-Workspace-ID", wsB)
	w := testutil.Call(t, testHandler.GetAgent,
		withURLParam(req, "id", agentID)).Want(http.StatusOK)
	body := w.Body.String()
	for _, secret := range []string{"SECRET_KEY", "agent-defined", "agent-token", "mcpServers"} {
		if bytes.Contains([]byte(body), []byte(secret)) {
			t.Fatalf("receiving workspace saw %q in %s", secret, body)
		}
	}
}

// A receiving-workspace owner must not be able to change the shared agent's
// MCP bindings: authorization is against the agent's OWN workspace (spec S-5).
func TestSharedAgentMcpBindingReadOnlyForReceiver(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := dbfx.Agent(t, "share-mcp-readonly-agent", handlerTestRuntimeID(t))
	wsB, wsBOwner := seedWorkspace(t, "share-mcp-readonly")

	testutil.Call(t, testHandler.CreateAgentShare,
		withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/shares", map[string]any{
			"workspace_id": wsB,
		}), "id", agentID)).Want(http.StatusCreated)

	// Build the request the way the real middleware chain would: the receiver's
	// OWN member row is in context. That is the shape that made the old
	// workspaceMember() check pass the bypass.
	receiverRow, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(),
		db.GetMemberByUserAndWorkspaceParams{
			UserID:      util.MustParseUUID(wsBOwner),
			WorkspaceID: util.MustParseUUID(wsB),
		})
	if err != nil {
		t.Fatalf("load receiver member row: %v", err)
	}
	req := newRequestAs(wsBOwner, http.MethodPut, "/api/agents/"+agentID+"/mcp-servers", map[string]any{
		"server_id": "33333333-3333-3333-3333-333333333333",
	})
	req.Header.Set("X-Workspace-ID", wsB)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), wsB, receiverRow))
	w := httptest.NewRecorder()
	testHandler.AddAgentMcpServer(w, withURLParam(req, "id", agentID))
	if w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Fatalf("receiver could touch the agent's MCP bindings: %d %s", w.Code, w.Body.String())
	}
}

// Deleting a workspace clears BOTH the shares it received and the shares its
// own agents published (spec S-17). The query runs while the agent rows still
// exist, which is what makes the published half reachable.
func TestWorkspaceDeletionClearsPublishedShares(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	wsB, _ := seedWorkspace(t, "share-publish-cleanup")
	publisherAgent := dbfx.Agent(t, "share-publish-cleanup-agent", handlerTestRuntimeID(t),
		testutil.Cols{"workspace_id": wsB})

	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_workspace_share (agent_id, workspace_id)
		VALUES ($1, $2)
	`, publisherAgent, testWorkspaceID); err != nil {
		t.Fatalf("seed published share: %v", err)
	}

	if err := testHandler.Queries.DeleteAgentWorkspaceSharesByWorkspace(ctx, parseUUID(wsB)); err != nil {
		t.Fatalf("delete shares: %v", err)
	}
	var remaining int
	testPool.QueryRow(ctx,
		`SELECT count(*) FROM agent_workspace_share WHERE agent_id = $1`, publisherAgent).Scan(&remaining)
	if remaining != 0 {
		t.Fatalf("published share survived workspace teardown: %d", remaining)
	}
}

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestSeeyonWorkspaceFileDaemonAuthorization(t *testing.T) {
	if testHandler == nil {
		t.Skip("managed database required")
	}
	ctx := context.Background()
	agent, runtime, daemon := createRuntimeGuardAgent(t, ctx)
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	dbfx.Exec(t, `UPDATE agent_runtime SET metadata=$2,status='online',last_seen_at=now() WHERE id=$1`, runtime, `{"capabilities":["seeyon-workspace-files-v1"]}`)
	bootstrap, err := plaza.EmbeddedBootstrap()
	if err != nil {
		t.Fatal(err)
	}
	var capsule struct {
		Files []plaza.File `json:"files"`
	}
	if err := json.Unmarshal(bootstrap.Content, &capsule); err != nil {
		t.Fatal(err)
	}
	var readerSHA string
	for _, file := range capsule.Files {
		if file.Path == "scripts/workspace-memory.mjs" {
			readerSHA = file.SHA256
			break
		}
	}
	receipt, err := json.Marshal(plaza.Receipt{ComposeVersion: bootstrap.Version, BootstrapFiles: map[string]string{".agents/skills/workspace-compose/scripts/workspace-memory.mjs": readerSHA}})
	if err != nil {
		t.Fatal(err)
	}
	op := plaza.Operation{ID: plaza.NewID(), OwnerID: testUserID, WorkspaceID: testWorkspaceID, Kind: "install", State: "completed", Selection: plaza.Selection{RequestKey: plaza.NewID()}, Receipt: receipt}
	if _, _, err := h.SeeyonAgentStore.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_operation WHERE id=$1`, op.ID)
	dbfx.InsertNoID(t, "seeyon_agent_installation", testutil.Cols{"agent_id": agent, "operation_id": op.ID, "owner_id": testUserID, "workspace_id": testWorkspaceID, "runtime_id": runtime, "daemon_id": daemon, "local_root": "/work/private", "release_id": plaza.NewID(), "package_sha256": strings.Repeat("a", 64)}, "agent_id=$1", agent)
	dbfx.Cleanup(t, `DELETE FROM seeyon_workspace_file_operation WHERE agent_id=$1`, agent)
	id := plaza.NewID()
	body, _ := json.Marshal(map[string]string{"agent_id": agent, "request_id": id, "action": "read", "path": "AGENTS.md"})
	r := httptest.NewRequest("POST", "/workspace-files", bytes.NewReader(body))
	r.Header.Set("X-User-ID", testUserID)
	r.Header.Set("X-Workspace-ID", testWorkspaceID)
	testutil.Call(t, h.SeeyonAgents.Router().ServeHTTP, r).Want(202)
	request := func(user string) *http.Request {
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{}`))
		r.Header.Set("X-User-ID", user)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("requestId", id)
		return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	}
	other := dbfx.User(t, "Other file user", "workspace-file-"+plaza.NewID()+"@example.test")
	dbfx.Member(t, testWorkspaceID, other, "admin")
	testutil.Call(t, h.ClaimSeeyonWorkspaceFile, request(other)).Want(404)
	control := request(testUserID)
	control = control.WithContext(context.WithValue(control.Context(), ldapControlKey{}, ldapControlClaims{}))
	testutil.Call(t, h.ClaimSeeyonWorkspaceFile, control).Want(403)
	var command protocol.WorkspaceFileCommand
	testutil.Call(t, h.ClaimSeeyonWorkspaceFile, request(testUserID)).Want(200).JSON(&command)
	if command.ID != id || command.Root != "/work/private" || command.RuntimeID != runtime {
		t.Fatalf("wrong dispatch: %+v", command)
	}
	testutil.Call(t, h.ClaimSeeyonWorkspaceFile, request(testUserID)).Want(409)
	// Registration metadata alone is not proof that the requesting binary understands sync.
	dbfx.Exec(t, `UPDATE agent_runtime SET metadata=$2 WHERE id=$1`, runtime, `{"capabilities":["seeyon-workspace-files-v1","seeyon-agent-memory-sync-v1"]}`)
	id = plaza.NewID()
	body, _ = json.Marshal(map[string]string{"agent_id": agent, "request_id": id})
	r = httptest.NewRequest("POST", "/memory/sync", bytes.NewReader(body))
	r.Header.Set("X-User-ID", testUserID)
	r.Header.Set("X-Workspace-ID", testWorkspaceID)
	testutil.Call(t, h.SeeyonAgents.Router().ServeHTTP, r).Want(202)
	testutil.Call(t, h.ClaimSeeyonWorkspaceFile, request(testUserID)).Want(409)
	upgraded := request(testUserID)
	upgraded.Header.Set("X-Client-Capabilities", protocol.SeeyonMemorySyncCapability)
	testutil.Call(t, h.ClaimSeeyonWorkspaceFile, upgraded).Want(200).JSON(&command)
	if command.MemoryBundle == nil || command.Action != "memory_sync" {
		t.Fatal("upgraded runtime did not receive frozen library")
	}
}

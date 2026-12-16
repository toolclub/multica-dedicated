package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestSeeyonMemoryExtractionRequiresCurrentRuntimeOwnerAndClient(t *testing.T) {
	if testHandler == nil {
		t.Skip("managed database required")
	}
	_, runtime, _ := createRuntimeGuardAgent(t, context.Background())
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	dbfx.Exec(t, `UPDATE agent_runtime SET provider='claude',metadata=$2 WHERE id=$1`, runtime, `{"capabilities":["seeyon-memory-extraction-v1"]}`)
	colleague := dbfx.User(t, "Background observer", "background-"+plaza.NewID()+"@example.test")
	dbfx.Member(t, testWorkspaceID, colleague, "admin")
	request := func(user, capability string) *http.Request {
		r := httptest.NewRequest("POST", "/", strings.NewReader("{}"))
		r.Header.Set("X-User-ID", user)
		r.Header.Set("X-Client-Capabilities", capability)
		rc := chi.NewRouteContext()
		rc.URLParams.Add("runtimeId", runtime)
		rc.URLParams.Add("jobId", plaza.NewID())
		return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
	}
	testutil.Call(t, h.ClaimSeeyonMemoryExtraction, request(colleague, protocol.SeeyonMemoryExtractionCapability)).Want(404)
	testutil.Call(t, h.ReportSeeyonMemoryExtraction, request(testUserID, "")).Want(404)
	task := request(testUserID, protocol.SeeyonMemoryExtractionCapability)
	task.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, h.ClaimSeeyonMemoryExtraction, task).Want(403)
	control := request(testUserID, protocol.SeeyonMemoryExtractionCapability)
	control = control.WithContext(context.WithValue(control.Context(), ldapControlKey{}, ldapControlClaims{}))
	testutil.Call(t, h.ReportSeeyonMemoryExtraction, control).Want(403)
	testutil.Call(t, h.ReportSeeyonMemoryExtraction, request(testUserID, protocol.SeeyonMemoryExtractionCapability)).Want(400)
	const upload = protocol.SeeyonUploadExtractionCapability
	// A newer client cannot claim through a runtime registered by an older binary.
	testutil.Call(t, h.ClaimSeeyonUploadExtraction, request(testUserID, upload)).Want(404)
	dbfx.Exec(t, `UPDATE agent_runtime SET metadata=$2 WHERE id=$1`, runtime, `{"capabilities":["seeyon-memory-extraction-v1","seeyon-upload-extraction-v1"]}`)
	testutil.Call(t, h.ClaimSeeyonUploadExtraction, request(colleague, upload)).Want(404)
	testutil.Call(t, h.ReportSeeyonUploadExtraction, request(testUserID, protocol.SeeyonMemoryExtractionCapability)).Want(404)
	borrowed := request(testUserID, upload)
	borrowed.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, h.ClaimSeeyonUploadExtraction, borrowed).Want(403)
	testutil.Call(t, h.ReportSeeyonUploadExtraction, request(testUserID, upload)).Want(400)

}

func TestBackgroundExtractionIsRegisteredPerProvider(t *testing.T) {
	const cap = protocol.SeeyonMemoryExtractionCapability
	for _, c := range []struct {
		provider, profile, available, header string
		want                                 bool
	}{
		{"claude", "", cap, cap, true}, {"codex", "", cap, cap, true},
		{"claude", "", "", cap, false}, {"claude", "profile", cap, cap, false},
		{"codebuddy", "", cap, cap, true}, {"customcli", "", cap, cap, true}, {"customcli", "", "", cap, false},
		{"pi", "", cap, cap, true}, {"pi", "", "", cap, false}, {"codex", "", cap, "", false},
	} {
		req := httptest.NewRequest("POST", "/", nil)
		req.Header.Set("X-Client-Capabilities", "ldap-execution-lease-v1,"+c.header)
		got := extractionRegistrationCapabilities(req, c.profile, c.provider, c.available, strings.Repeat("a", 64))
		if slices.Contains(got, cap) != c.want || !slices.Contains(got, "ldap-execution-lease-v1") {
			t.Fatalf("%+v: %v", c, got)
		}
	}
}

func TestUploadCapabilityRequiresDocumentAwareProvider(t *testing.T) {
	const memory, upload = protocol.SeeyonMemoryExtractionCapability, protocol.SeeyonUploadExtractionCapability
	route := strings.Repeat("a", 64)
	for _, c := range []struct {
		header, available, provider, profile string
		want                                 bool
	}{
		{memory, memory, "claude", "", false},
		{memory + "," + upload, memory, "claude", "", true},
		{memory + "," + upload, memory, "codex", "", true},
		{memory + "," + upload, memory, "pi", "", true},
		{memory + "," + upload, "", "pi", "", false},
		{memory + "," + upload, memory, "claude", "custom", false},
		{memory + "," + upload, "", "claude", "", false},
	} {
		req := httptest.NewRequest("POST", "/", nil)
		req.Header.Set("X-Client-Capabilities", c.header)
		got := extractionRegistrationCapabilities(req, c.profile, c.provider, c.available, route)
		if slices.Contains(got, upload) != c.want {
			t.Fatalf("%+v registered %v", c, got)
		}
	}
}

func TestMemoryExtractionRouteIsRequiredAndNotShownToMembers(t *testing.T) {
	const cap = protocol.SeeyonMemoryExtractionCapability
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("X-Client-Capabilities", cap)
	for _, route := range []string{"", "abcd", strings.Repeat("g", 64)} {
		if slices.Contains(extractionRegistrationCapabilities(req, "", "codex", cap, route), cap) {
			t.Fatal("invalid route advertised")
		}
	}
	route := strings.Repeat("a", 64)
	raw, _ := json.Marshal(map[string]any{"capabilities": []string{cap}, "memory_extraction_route": route})
	meta := runtimeToResponse(db.AgentRuntime{Metadata: raw}).Metadata.(map[string]any)
	if _, exposed := meta["memory_extraction_route"]; exposed || meta["capabilities"] == nil {
		t.Fatal("incorrect runtime capability projection")
	}
}

func TestOptionalExtractionEnrollsOnlyOnFirstSuccessfulStart(t *testing.T) {
	if testHandler == nil {
		t.Skip("managed database required")
	}
	agent, runtime, daemon := createRuntimeGuardAgent(t, context.Background())
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	route := strings.Repeat("a", 64)
	dbfx.Exec(t, `UPDATE agent_runtime SET provider='claude',metadata=$2 WHERE id=$1`, runtime, `{"capabilities":["seeyon-memory-extraction-v1"],"memory_extraction_route":"`+route+`"}`)
	dbfx.Exec(t, `UPDATE agent SET model='example-model' WHERE id=$1`, agent)
	generation := time.Now().UTC().Truncate(time.Microsecond)
	project := dbfx.Project(t, "Capture project")
	issue := dbfx.Issue(t, "Capture origin", testutil.Cols{"project_id": project})
	origin := protocol.MemoryExtractionOrigin{OwnerInputDigest: sha256Hex("Capture origin"), DaemonID: daemon, Route: route, Provider: "claude", Model: "example-model", ProjectID: project}
	create := func() string {
		return dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "status": "dispatched", "dispatched_at": generation, "originator_user_id": testUserID, "accountable_user_id": testUserID, "originator_source": "direct_human"})
	}
	start := func(task string, o *protocol.MemoryExtractionOrigin) {
		t.Helper()
		r := withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+task+"/start", map[string]any{"runtime_id": runtime, "dispatched_at": generation, "memory_extraction_origin": o}), "taskId", task)
		r.Header.Set("X-Client-Capabilities", protocol.SeeyonMemoryExtractionCapability)
		testutil.Call(t, h.StartTask, r).Want(200)
	}
	for _, attest := range []bool{false, true} {
		id := create()
		dbfx.Cleanup(t, `DELETE FROM seeyon_agent_memory_extraction WHERE task_id=$1`, id)
		if attest {
			start(id, &origin)
		} else {
			start(id, nil)
		}
		start(id, &origin)
		var has bool
		dbfx.QueryRow(t, `SELECT EXISTS(SELECT 1 FROM seeyon_agent_memory_extraction WHERE task_id=$1 AND route=$2 AND project_id=$3 AND dispatch_generation=$4 AND status='prepared')`, id, route, project, generation).Scan(&has)
		if has != attest {
			t.Fatalf("first start carried origin %t but enrollment %t", attest, has)
		}
	}
}

func TestTeamIssueAndChatExtractionRouteIsIndependentOfPrivateDelivery(t *testing.T) {
	if testHandler == nil {
		t.Skip("managed database required")
	}
	ctx := context.Background()
	agent, runtime, _ := createRuntimeGuardAgent(t, ctx)
	colleague := dbfx.User(t, "Contributor", "team-"+plaza.NewID()+"@example.test")
	dbfx.Member(t, testWorkspaceID, colleague, "member")
	dbfx.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", agent)
	dbfx.Exec(t, "INSERT INTO agent_invocation_target(agent_id,target_type,target_id) VALUES ($1,'member',$2)", agent, colleague)
	dbfx.Cleanup(t, "DELETE FROM agent_invocation_target WHERE agent_id=$1", agent)
	issue := dbfx.Issue(t, "Team question")
	id := dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "workspace_id": testWorkspaceID, "originator_user_id": colleague, "accountable_user_id": colleague, "originator_source": "direct_human"})
	route := strings.Repeat("a", 64)
	a, err := testHandler.Queries.GetAgent(ctx, parseUUID(agent))
	if err != nil {
		t.Fatal(err)
	}
	rt := db.AgentRuntime{ID: parseUUID(runtime), WorkspaceID: a.WorkspaceID, OwnerID: a.OwnerID, RuntimeMode: "local", Metadata: []byte(`{"capabilities":["seeyon-memory-extraction-v1"],"memory_extraction_route":"` + route + `"}`)}
	task := db.AgentTaskQueue{ID: parseUUID(id), AgentID: a.ID, RuntimeID: rt.ID, WorkspaceID: a.WorkspaceID, IssueID: parseUUID(issue), OriginatorUserID: parseUUID(colleague), OriginatorSource: pgtype.Text{String: "direct_human", Valid: true}}
	if privateMemoryDestination(&task, rt, a, testWorkspaceID) || claimExtractionRoute(ctx, testHandler.Queries, &task, a, rt, testWorkspaceID) != route {
		t.Fatal("issue contribution incorrectly tied to private delivery")
	}
	task.ChatSessionID = parseUUID(plaza.NewID())
	if claimExtractionRoute(ctx, testHandler.Queries, &task, a, rt, testWorkspaceID) != "" {
		t.Fatal("private conversation received issue contribution route")
	}
	session := dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": colleague})
	chat := dbfx.Task(t, agent, testutil.Cols{"chat_session_id": session, "runtime_id": runtime, "workspace_id": testWorkspaceID, "originator_user_id": colleague, "accountable_user_id": colleague, "originator_source": "direct_human"})
	dbfx.Exec(t, "UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1", chat)
	task.ID = parseUUID(chat)
	task.ChatSessionID = parseUUID(session)
	task.IssueID = pgtype.UUID{}
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	seedClaimMemory(t, &h, agent)
	memoryID := plaza.NewID()
	data, _ := json.Marshal(plaza.Memory{ID: memoryID, AgentID: agent, Scope: "agent", UpdatedBy: uuidToString(a.OwnerID), LoadMode: "on_demand", SourceType: "auto_extracted", SourceTaskID: plaza.NewID(), SourceBasis: "chat_contributor_statement", Status: "active", Title: "Business rule", Kind: "experience", Content: "Shared convention", SourceEvidence: "Shared convention"})
	dbfx.Insert(t, "seeyon_agent_memory", testutil.Cols{"id": memoryID, "workspace_id": testWorkspaceID, "scope": "agent", "scope_id": agent, "data": string(data), "checksum": "test"})
	caps := []string{"seeyon-agent-memory-v2", agentmemory.IndexedExperiencesCapability, agentmemory.PrivateTaskFilesCapability, protocol.SeeyonMemoryExtractionCapability}
	rt.Metadata, _ = json.Marshal(map[string]any{"capabilities": caps, "memory_extraction_route": route})
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("X-Client-Capabilities", strings.Join(caps, ","))
	resp := &AgentTaskResponse{WorkspaceID: testWorkspaceID, Agent: &TaskAgentData{}}
	if err := h.applySeeyonMemory(ctx, req, &task, rt, a, resp); err != nil {
		t.Fatal(err)
	}
	if resp.SeeyonMemory == nil || len(resp.SeeyonMemory.Entries) != 1 || resp.SeeyonMemory.Entries[0].ID != memoryID || resp.teamMemoryOwner == "" || resp.privateMemoryRecipient {
		t.Fatal("expected only the team contribution")
	}
	if privateMemoryDestination(&task, rt, a, testWorkspaceID) || claimExtractionRoute(ctx, testHandler.Queries, &task, a, rt, testWorkspaceID) != route || !validMemoryDestination(ctx, testHandler.Queries, &task, rt, a, resp) {
		t.Fatal("member chat did not receive a scoped route")
	}
	dbfx.Exec(t, "DELETE FROM agent_invocation_target WHERE agent_id=$1", agent)
	if claimExtractionRoute(ctx, testHandler.Queries, &task, a, rt, testWorkspaceID) != "" || validMemoryDestination(ctx, testHandler.Queries, &task, rt, a, resp) {
		t.Fatal("revoked conversation retained access")
	}
}

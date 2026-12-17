package handler

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Stall only the specified SQL statement until its own budget expires.
// All other claim work, including authorization and token writes, uses Postgres.
type slowMemorySQL struct {
	query string
	hits  int
}

func (s *slowMemorySQL) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if fields := strings.Fields(q.SQL); len(fields) >= 3 && s.query != "" && slices.Contains(strings.Split(s.query, ","), fields[2]) {
		s.hits++
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	return ctx
}
func (*slowMemorySQL) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestSeeyonMemorySlowTeamClaim(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	for _, tc := range []struct {
		stage, query    string
		memory, extract bool
	}{
		{"normal", "", true, true},
		{"load", "SeeyonTeamMemoryViewer", false, true},
		{"recheck", "SeeyonTeamMemoryViewer", false, true},
		{"extraction", "SeeyonCanContributeExperience", true, false},
		{"both", "SeeyonTeamMemoryViewer,SeeyonCanContributeExperience", false, false},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			ctx := context.Background()
			agent, runtime, _ := createRuntimeGuardAgent(t, ctx)
			viewer := dbfx.User(t, "Contributor", "contributor-"+plaza.NewID()+"@example.test")
			dbfx.Member(t, testWorkspaceID, viewer, "member")
			dbfx.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", agent)
			dbfx.InsertNoID(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "member", "target_id": viewer}, "agent_id=$1", agent)
			caps := []string{"seeyon-agent-memory-v2", agentmemory.IndexedExperiencesCapability, agentmemory.PrivateTaskFilesCapability, protocol.SeeyonMemoryExtractionCapability}
			meta, _ := json.Marshal(map[string]any{"capabilities": caps, "memory_extraction_route": strings.Repeat("a", 64)})
			dbfx.Exec(t, "UPDATE agent_runtime SET metadata=$2,runtime_mode='local' WHERE id=$1", runtime, string(meta))
			issue := dbfx.Issue(t, "Shared job")
			id := dbfx.Task(t, agent, testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": issue, "runtime_id": runtime, "originator_user_id": viewer, "accountable_user_id": viewer, "originator_source": "direct_human", "status": "dispatched", "dispatched_at": time.Now()})
			dbfx.Cleanup(t, "DELETE FROM task_token WHERE task_id=$1", id)

			h := *testHandler
			h.ConfigureSeeyonAgents(testPool)
			seedClaimMemory(t, &h, agent)
			mid := plaza.NewID()
			m, _ := json.Marshal(plaza.Memory{ID: mid, AgentID: agent, Scope: "agent", UpdatedBy: testUserID, LoadMode: "on_demand", SourceType: "auto_extracted", SourceTaskID: plaza.NewID(), SourceBasis: "issue_contributor_statement", Status: "active", Title: "Team guide", Kind: "experience", Content: "Shared convention", SourceEvidence: "Shared convention"})
			dbfx.Insert(t, "seeyon_agent_memory", testutil.Cols{"id": mid, "workspace_id": testWorkspaceID, "scope": "agent", "scope_id": agent, "data": string(m), "checksum": "test"})
			tracer := &slowMemorySQL{query: tc.query}
			cfg := testPool.Config()
			cfg.ConnConfig.Tracer = tracer
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			if tc.stage == "load" {
				h.SeeyonAgentStore = &plaza.Store{Pool: pool}
			} else {
				h.TaskService = service.NewTaskService(db.New(pool), pool, nil, nil)
			}
			rt, err := h.Queries.GetAgentRuntime(ctx, parseUUID(runtime))
			if err != nil {
				t.Fatal(err)
			}
			task, err := h.Queries.GetAgentTask(ctx, parseUUID(id))
			if err != nil {
				t.Fatal(err)
			}
			claim, cancel := context.WithTimeout(ctx, 3750*time.Millisecond)
			defer cancel()
			r := httptest.NewRequest("POST", "/", nil).WithContext(claim)
			r.Header.Set("X-User-ID", testUserID)
			r.Header.Set("X-Client-Capabilities", strings.Join(caps, ","))
			resp, _, _, _, fail, err := h.finalizeClaimDeliveryForTestWithRuntime(r, &task, rt, runtime, testWorkspaceID)
			if err != nil || fail != nil || resp.AuthToken == "" || claim.Err() != nil {
				t.Fatalf("claim failed: %v %+v, probes %d", err, fail, tracer.hits)
			}
			if tc.query != "" && tracer.hits != len(strings.Split(tc.query, ",")) {
				t.Fatalf("slow SQL calls %d", tracer.hits)
			}
			if (resp.SeeyonExtractionRoute != "") != tc.extract {
				t.Fatalf("unexpected extraction eligibility in %s", tc.stage)
			}
			if tc.memory {
				if resp.SeeyonMemory == nil || len(resp.SeeyonMemory.Entries) != 1 || resp.SeeyonMemory.Entries[0].ID != mid {
					t.Fatal("expected only the shared entry")
				}
			} else if resp.SeeyonMemory != nil || resp.teamMemoryOwner != "" || resp.privateMemoryRecipient {
				t.Fatal("unverified memory escaped")
			}
			var tokens int
			dbfx.QueryRow(t, "SELECT count(*) FROM task_token WHERE task_id=$1", id).Scan(&tokens)
			if tokens != 1 {
				t.Fatalf("token count = %d", tokens)
			}
		})
	}
}

func TestSeeyonMemoryTimeoutClearsResumeState(t *testing.T) {
	resume := "prior session prompt"
	resp := AgentTaskResponse{
		Agent: &TaskAgentData{Instructions: "custom guidance"}, SeeyonMemory: &agentmemory.Bundle{}, SeeyonMemoryPrior: &agentmemory.PriorDelivery{},
		PriorSessionID: "previous", PriorWorkDir: "/prior", ChatResumeMessage: &resume,
		IssueStateDeltaKnown: true, IssueChangedFields: []string{"title"}, NewCommentCount: 2, NewCommentsSince: "previous", NewCommentsDeltaKnown: true,
		privateMemoryRecipient: true, teamMemoryOwner: "previous owner", ChatMessage: "current request",
	}
	dropClaimMemory(&resp)
	if resp.SeeyonMemory != nil || resp.SeeyonMemoryPrior != nil || resp.PriorSessionID != "" || resp.PriorWorkDir != "" || !resp.PriorSessionResumeUnavailable ||
		resp.ChatResumeMessage != nil || resp.IssueStateDeltaKnown || resp.IssueChangedFields != nil || resp.NewCommentCount != 0 || resp.NewCommentsSince != "" || resp.NewCommentsDeltaKnown ||
		resp.privateMemoryRecipient || resp.teamMemoryOwner != "" || resp.Agent.Instructions != "custom guidance" || resp.ChatMessage != "current request" {
		t.Fatal("fresh claim retained resume state or lost foreground work")
	}
}

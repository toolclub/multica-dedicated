package service

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// EffectiveAgentRuntime returns the runtime an agent runs on inside a given
// workspace.
//
// Sharing (and the is_global switch) carries the agent's DEFINITION, not a
// copy: the agent keeps its own runtime everywhere, so this is always
// agent.RuntimeID (spec: runtime follows the agent). The workspaceID and
// queries are kept in the signature so callers stay unchanged. by AI.Coding
func EffectiveAgentRuntime(_ context.Context, _ *db.Queries, agent db.Agent, _ pgtype.UUID) pgtype.UUID {
	return agent.RuntimeID
}

// WithEffectiveRuntime returns a copy of agent whose RuntimeID is the runtime
// it must use in workspaceID. Since that is now always the agent's own id,
// this is a pass-through kept for call-site compatibility. by AI.Coding
func WithEffectiveRuntime(ctx context.Context, q *db.Queries, agent db.Agent, workspaceID pgtype.UUID) db.Agent {
	agent.RuntimeID = EffectiveAgentRuntime(ctx, q, agent, workspaceID)
	return agent
}

// AgentBoundToRuntime reported whether some workspace had bound runtimeID to a
// global agent through the per-workspace binding table. That table is gone
// (spec: runtime follows the agent), so no such binding exists any more and
// this always reports false. Kept so claim/delivery guards keep compiling
// while their binding branch is removed. by AI.Coding
func AgentBoundToRuntime(_ context.Context, _ *db.Queries, _, _ pgtype.UUID) bool {
	return false
}

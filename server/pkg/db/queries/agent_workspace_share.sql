-- Cross-workspace agent sharing (spec: simplified sharing). by AI.Coding

-- name: CreateAgentWorkspaceShare :one
-- Idempotent: sharing an already-shared workspace returns the row to the active
-- state (a previous rejection is lifted by an explicit re-share, spec FR2).
-- It deliberately does NOT rewrite created_by: the sharer recorded first keeps
-- the share, so a later share cannot steal a shared built-in agent's invoke
-- right (spec FR17 / AC11).
INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by)
VALUES ($1, $2, $3)
ON CONFLICT (agent_id, workspace_id)
DO UPDATE SET status = 'active', decided_by = NULL, decided_at = NULL, updated_at = now()
RETURNING *;

-- name: SetAgentWorkspaceShareStatus :one
-- 状态决策：rejected（接收方软拒绝）或 active（解除拒绝）。
-- 只有**接收方** owner/admin 能走到这里：handler 强制"路径工作区 == 调用工作区"
-- （发布方要撤销就删记录，不做状态决策）。幂等：重复设置同一状态只刷新决策时间。
UPDATE agent_workspace_share
SET status = $1,
    decided_by = $2,
    decided_at = now(),
    updated_at = now()
WHERE agent_id = $3 AND workspace_id = $4
RETURNING *;

-- name: ListGovernanceSharesForWorkspace :many
-- 接收方治理清单：本工作区收到的共享 + 发布方信息 + 来源工作区。用量在 Go 侧聚合
-- （共享记录量级为十位数，见 design.md 决策 A5）。
SELECT s.id, s.agent_id, s.workspace_id, s.created_by, s.created_at, s.updated_at,
       s.status, s.decided_by, s.decided_at,
       a.name AS agent_name, a.system_key, a.owner_id, a.archived_at,
       a.workspace_id AS agent_workspace_id,
       a.instructions, a.runtime_id, a.mcp_config, a.custom_env, a.custom_args,
       a.mcp_config_sealed, a.custom_env_sealed, a.custom_args_sealed,
       w.name AS source_workspace_name, w.slug AS source_workspace_slug,
       -- 分享人是否仍是接收工作区成员：离开/被删（无 member 行）时治理清单要标注，
       -- 但记录本身仍然生效——普通共享的功能不依赖分享人的成员资格（spec LC-1/LC-3）。
       EXISTS (
           SELECT 1 FROM member m
           WHERE m.workspace_id = s.workspace_id AND m.user_id = s.created_by
       ) AS sharer_active
FROM agent_workspace_share s
JOIN agent a ON a.id = s.agent_id
JOIN workspace w ON w.id = a.workspace_id
WHERE s.workspace_id = $1
ORDER BY s.created_at DESC;

-- name: ListAgentShareTaskUsage :many
-- 用量来源：这些智能体的运行记录 + 每次运行的工作区上下文（issue → chat →
-- autopilot）。The autopilot key makes a run_only autopilot task attributable:
-- those tasks carry issue_id = NULL and autopilot_run_id = the run (spec AR-2).
-- 治理清单按接收方工作区、发布方摘要按目标工作区各自聚合（spec FR8/FR14）。
--
-- 聚合放在 SQL 里：一个跑了几个月的智能体会攒下成千上万条任务行，把它们全拉
-- 进 Go 只为了数个数，会随使用量线性变重（shared agent 的发布方摘要页尤其明显）。
-- 三类事实一次算完：
--   calls            该工作区上下文里的运行次数
--   last_used_at     最近一次运行
--   last_failure_at  最近一次**失败**运行（FR9 的"原因新鲜度"要它）
--   last_failure_reason  最近一次失败的原因码（比 last_failure_at 早的可能存在）
SELECT q.agent_id,
       COALESCE(i.workspace_id, cs.workspace_id, ap.workspace_id, CASE WHEN q.doc_id IS NOT NULL THEN q.workspace_id END) AS context_workspace_id,
       count(*)::int AS calls,
       max(q.created_at)::timestamptz AS last_used_at,
       max(q.created_at) FILTER (WHERE q.failure_reason IS NOT NULL AND q.failure_reason <> '')::timestamptz
         AS last_failure_at,
       COALESCE((array_agg(q.failure_reason ORDER BY q.created_at DESC)
          FILTER (WHERE q.failure_reason IS NOT NULL AND q.failure_reason <> ''))[1], '')::text
         AS last_failure_reason
FROM agent_task_queue q
LEFT JOIN issue i ON i.id = q.issue_id
LEFT JOIN chat_session cs ON cs.id = q.chat_session_id
-- Third attribution key: a run_only autopilot run has no issue/chat context.
LEFT JOIN autopilot_run apr ON apr.id = q.autopilot_run_id
LEFT JOIN autopilot ap ON ap.id = apr.autopilot_id
-- Doc discussions pin the receiver on the task, including after doc deletion.
WHERE q.agent_id = ANY(sqlc.arg('agent_ids')::uuid[])
GROUP BY 1, 2;

-- name: DeleteAgentWorkspaceShare :execrows
-- Used by BOTH sides: the publisher revokes, the receiving workspace removes.
DELETE FROM agent_workspace_share
WHERE agent_id = $1 AND workspace_id = $2;

-- name: DeleteAgentWorkspaceSharesByWorkspace :exec
-- Workspace teardown: clears the shares it received AND the ones it published
-- (its agents' shares). MUST run while the agent rows still exist, because the
-- published half is found through them (spec S-17).
DELETE FROM agent_workspace_share
WHERE agent_workspace_share.workspace_id = $1
   OR agent_workspace_share.agent_id IN (
       SELECT agent.id FROM agent WHERE agent.workspace_id = $1
   );

-- name: DeleteBuiltinSharesCreatedByMemberInWorkspace :execrows
-- 成员离开接收工作区时，清理他带进来的内建智能体共享（spec FR6）：内建共享只对
-- 分享人可见可用，分享人一走这条记录不再服务任何人（其他成员既看不到也调不动），
-- 留着只会占着接收方的治理清单。普通共享不在此列——它归属发布方工作区并保留
-- 治理动作（spec FR17），发布方仍可再次分享或自行撤销。
DELETE FROM agent_workspace_share s
USING agent a
WHERE s.agent_id = a.id
  AND s.workspace_id = @workspace_id
  AND s.created_by = @user_id
  AND a.system_key IS NOT NULL
  AND a.system_key <> '';

-- name: CountSharedBuiltinAgentsBySharer :one
-- A sharer may bring at most ONE built-in agent of each kind (e.g. one Mika)
-- into a receiving workspace: the receiver already has its own, and a second
-- shared copy would be indistinguishable from the first in its lists.
SELECT count(*) FROM agent_workspace_share s
JOIN agent a ON a.id = s.agent_id
WHERE s.workspace_id = $1 AND s.created_by = $2 AND a.system_key = $3;

-- name: GetAgentWorkspaceShare :one
-- The share row that brought an agent into a workspace, if any. The sharer
-- (created_by) is the only user who may chat with a shared built-in agent
-- (e.g. Mika), so the invoke gate and the list/detail responses read it here.
SELECT * FROM agent_workspace_share
WHERE agent_id = $1 AND workspace_id = $2;

-- name: ListAgentWorkspaceSharesByAgent :many
-- The publisher's share list (S-1/S-2).
SELECT * FROM agent_workspace_share
WHERE agent_id = $1 ORDER BY created_at ASC;

-- name: ListAgentWorkspaceSharesByWorkspace :many
-- Agents shared INTO this workspace.
SELECT * FROM agent_workspace_share
WHERE workspace_id = $1 ORDER BY created_at ASC;

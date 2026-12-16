-- 治理清单所需的补充查询（Seeyon 专属）。 by AI.Coding

-- name: CountWorkspaceMembersCoveringAllVariables :one
-- 治理清单的"变量面"：本工作区里把指定变量名**全部**配齐的成员数（个人变量是
-- 账户级的，所以要按成员过滤，且过期的等同于没配）。这才是"多少成员现在真能跑起
-- 这个智能体"的答案；按名字逐个计数会把只配了一半的人也算进去。
SELECT count(*)::int AS users FROM (
  SELECT uv.user_id
  FROM user_variable uv
  JOIN member m ON m.user_id = uv.user_id AND m.workspace_id = @workspace_id
  WHERE uv.status = 'active'
    AND (uv.expires_at IS NULL OR uv.expires_at > now())
    AND uv.name = ANY(@names::text[])
  GROUP BY uv.user_id
  HAVING count(DISTINCT uv.name) = cardinality(@names::text[])
) covered;

-- name: ListAutopilotsDependingOnAgents :many
-- 策略置为禁止前的预检清单：这些自动化会把工作派给即将被停用的外来智能体，
-- 因此禁止后它们不再产生新任务（在跑任务照常跑完）。直接指派与小队长两种
-- 归属都要覆盖（spec FR3 场景）。只读，不改变任何自动化状态。
SELECT a.id, a.title
FROM autopilot a
WHERE a.workspace_id = @workspace_id
  AND a.status <> 'archived'
  AND (
    (a.assignee_type = 'agent' AND a.assignee_id = ANY(@agent_ids::uuid[]))
    OR (
      a.assignee_type = 'squad'
      AND EXISTS (
        SELECT 1 FROM squad s
        WHERE s.id = a.assignee_id AND s.leader_id = ANY(@agent_ids::uuid[])
      )
    )
  )
ORDER BY a.title;

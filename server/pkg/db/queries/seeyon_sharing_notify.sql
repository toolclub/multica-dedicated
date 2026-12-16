-- 治理通知的落库支撑（Seeyon 专属）。 by AI.Coding

-- name: FindMergeableGovernanceInboxItem :one
-- 24 小时窗口内同一条共享的同类事件：合并到它，不再新增一行（spec FR11）。
-- 凭据接触面类事件恒不合并，调用方根本不会走这条查询。
SELECT * FROM inbox_item
WHERE workspace_id = @workspace_id
  AND recipient_type = 'member'
  AND recipient_id = @recipient_id
  AND type = @type
  AND archived = false
  AND created_at > now() - interval '24 hours'
  AND details->>'agent_id' = sqlc.arg('agent_id')::text
  AND details->>'target_workspace_id' = sqlc.arg('target_workspace_id')::text
ORDER BY created_at DESC
LIMIT 1;

-- name: RefreshGovernanceInboxItem :one
-- 合并：刷新同一行的标题/正文/时间与次数，并重新置为未读——摘要代表的是
-- "最近 24 小时的同类事件"，第二次发生时它必须重新浮到收件箱顶部。
UPDATE inbox_item
SET title = @title,
    body = @body,
    severity = @severity,
    details = @details,
    read = false,
    created_at = now()
WHERE id = @id
RETURNING *;

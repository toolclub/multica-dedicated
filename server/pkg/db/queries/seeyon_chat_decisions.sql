-- name: SeeyonLatestChatDecisionSource :one
-- The caller holds the direct-chat session lock. Include queued user replies
-- which ListChatMessagesPage hides until their task reaches the queue head.
SELECT m.id, m.role, m.message_kind, m.failure_reason, m.quick_actions
FROM chat_message m JOIN chat_session s ON s.id=m.chat_session_id
WHERE s.workspace_id=sqlc.arg(workspace_id) AND m.chat_session_id=sqlc.arg(chat_session_id)
  AND m.message_kind <> 'channel_command'
ORDER BY m.created_at DESC, m.id DESC
LIMIT 1;

-- Preserve the identity of the owner input actually delivered to the foreground
-- daemon. Existing jobs cannot establish it retroactively.
ALTER TABLE seeyon_agent_memory_extraction
 ADD COLUMN IF NOT EXISTS owner_input_digest text;

ALTER VIEW seeyon_memory_extraction_source RENAME TO seeyon_memory_extraction_launch;
CREATE VIEW seeyon_memory_extraction_source AS
SELECT s.*, verified.input AS owner_input
FROM seeyon_memory_extraction_launch s
JOIN seeyon_agent_memory_extraction j ON j.task_id=s.task_id
CROSS JOIN LATERAL (
 SELECT COALESCE(CASE WHEN s.chat_session_id IS NOT NULL THEN
 (SELECT string_agg(b.content,E'\n\n' ORDER BY b.created_at,b.id) FROM (
 SELECT cm.content,cm.created_at,cm.id FROM chat_message cm WHERE cm.chat_session_id=s.chat_session_id AND cm.task_id=s.chat_input_task_id
 AND cm.role='user' AND NOT cm.channel_ingested AND btrim(cm.content,E' \t\r\n')<>'' AND octet_length(cm.content)<=8192 ORDER BY cm.created_at DESC,cm.id DESC LIMIT 3) b)
 WHEN s.trigger_comment_id IS NOT NULL THEN
 (SELECT c.content FROM comment c WHERE c.id=s.trigger_comment_id AND c.issue_id=s.issue_id AND c.workspace_id=s.workspace_id AND c.author_type='member'
 AND c.author_id=s.owner_id AND c.deleted_at IS NULL AND octet_length(c.content)<=8192)
 ELSE (SELECT i.title FROM issue i WHERE i.id=s.issue_id AND i.workspace_id=s.workspace_id AND i.creator_type='member' AND i.creator_id=s.owner_id AND octet_length(i.title)<=8192)
 END,'')::text AS input
) verified
WHERE verified.input<>'' AND j.owner_input_digest=encode(sha256(convert_to(verified.input,'UTF8')),'hex');

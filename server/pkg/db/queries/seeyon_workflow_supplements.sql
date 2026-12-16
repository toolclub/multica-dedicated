-- name: SeeyonWorkflowRecentDiscussion :many
WITH RECURSIVE scope AS (
 SELECT i.id FROM issue i WHERE i.workspace_id=$1 AND i.id=ANY(sqlc.arg(issue_ids)::uuid[])
 UNION
 SELECT c.id FROM issue c JOIN scope s ON c.parent_issue_id=s.id WHERE c.workspace_id=$1
)
SELECT c.id,c.issue_id,c.author_type,c.author_id,c.created_at,c.content
FROM scope s JOIN LATERAL (
 SELECT c.id,c.issue_id,c.author_type,c.author_id,c.created_at,left(c.content,2000)::text AS content
 FROM comment c WHERE c.workspace_id=$1 AND c.issue_id=s.id AND c.deleted_at IS NULL
 ORDER BY c.created_at DESC,c.id DESC LIMIT 24
) c ON true
ORDER BY c.created_at DESC,c.id DESC LIMIT 24;

-- name: SeeyonWorkflowLatestDiscussion :many
SELECT i.id AS issue_id,c.id AS latest_comment_id,c.created_at AS latest_comment_created_at
FROM issue i LEFT JOIN LATERAL (
 SELECT id,created_at FROM comment WHERE workspace_id=i.workspace_id AND issue_id=i.id AND deleted_at IS NULL ORDER BY created_at DESC,id DESC LIMIT 1
) c ON true
WHERE i.workspace_id=$1 AND i.id=ANY(sqlc.arg(issue_ids)::uuid[]);

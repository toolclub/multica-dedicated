-- name: SeeyonWorkflowHandoffArtifacts :many
-- Surface recent delivery pointers in one read. Full artifacts stay on their Issues.
SELECT i.id AS issue_id, artifact.kind, artifact.label, artifact.reference
FROM issue i
CROSS JOIN LATERAL (
    (SELECT 'attachment'::text AS kind, a.filename AS label, a.id::text AS reference
     FROM attachment a
     WHERE a.issue_id = i.id AND a.workspace_id = i.workspace_id
     ORDER BY a.created_at DESC, a.id DESC LIMIT 6)
    UNION ALL
    (SELECT 'mr'::text AS kind, pr.html_url AS label, pr.head_sha AS reference
     FROM (
         SELECT p.html_url, p.head_sha, p.updated_at
         FROM issue_vcs_pull_request l JOIN vcs_pull_request p ON p.id = l.pull_request_id
         WHERE l.issue_id = i.id AND p.workspace_id = i.workspace_id AND p.html_url <> ''
         UNION ALL
         SELECT p.html_url, p.head_sha, p.updated_at
         FROM issue_pull_request l JOIN github_pull_request p ON p.id = l.pull_request_id
         WHERE l.issue_id = i.id AND p.workspace_id = i.workspace_id AND p.html_url <> ''
     ) pr
     ORDER BY pr.updated_at DESC, pr.html_url, pr.head_sha LIMIT 6)
) artifact
WHERE i.workspace_id = sqlc.arg(workspace_id) AND i.id = ANY(sqlc.arg(issue_ids)::uuid[]);

-- name: SeeyonSetReusedHandoffNote :one
-- RebindUnclaimedAssignmentTasks already locked the candidate rows. Update
-- only the run chosen to cover this step, never a later retry or comment.
UPDATE agent_task_queue t SET handoff_note = sqlc.arg(note)::text
FROM issue i
WHERE t.id = sqlc.arg(task_id) AND t.status IN ('queued', 'deferred')
  AND i.id = t.issue_id AND i.workspace_id = sqlc.arg(workspace_id)
RETURNING t.handoff_note;

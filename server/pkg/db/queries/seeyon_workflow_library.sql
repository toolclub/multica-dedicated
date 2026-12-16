-- name: SeeyonListWorkflowLibraryIssues :many
-- Only issue-bound executions are shared through the workspace library.
-- Private, unattached Mika drafts never enter either branch.
WITH instances AS (
  SELECT d.id, d.source_template_id, d.source_template_revision, d.issue_id,
         e.state, parent.title AS parent_title
  FROM seeyon_workflow_document d
  JOIN seeyon_workflow_execution e ON e.document_id = d.id AND e.workspace_id = d.workspace_id
  JOIN issue parent ON parent.id = d.issue_id AND parent.workspace_id = d.workspace_id
  WHERE d.workspace_id = sqlc.arg(workspace_id) AND d.kind = 'reference' AND d.deleted_at IS NULL
    AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(parent.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
    AND (sqlc.narg(template_id)::uuid IS NULL OR d.source_template_id = sqlc.narg(template_id))
), entries AS (
  SELECT d.id AS document_id, d.source_template_id, d.source_template_revision, p.id AS issue_id, p.number, p.title,
         d.parent_title, d.state, 0 AS round, p.in_review_at
  FROM instances d JOIN issue p ON p.id = d.issue_id
  WHERE (sqlc.arg(view_name)::text = 'runs' AND d.state <> 'completed')
     OR (sqlc.arg(view_name)::text = 'completed' AND d.state = 'completed')
  UNION ALL
  SELECT d.id, d.source_template_id, d.source_template_revision, i.id, i.number, i.title,
         d.parent_title, n.state, n.round, i.in_review_at
  FROM instances d
  JOIN seeyon_workflow_node n ON n.document_id = d.id AND n.workspace_id = sqlc.arg(workspace_id)
  JOIN issue i ON i.id = n.issue_id AND i.workspace_id = n.workspace_id
    AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
  WHERE (sqlc.arg(view_name)::text = 'mine' AND d.state = 'active'
    AND i.assignee_type = 'member' AND i.assignee_id = sqlc.arg(member_id)
    AND (n.state = 'review' OR (n.state = 'running' AND n.run_id IS NULL)))
  -- The inbox lists candidates. The selected execution supplies live actions
  -- after checking dependencies, unsettled runs and pending plan changes.
  OR (sqlc.arg(view_name)::text IN ('assigned','decisions') AND d.state IN ('active','paused')
    AND (sqlc.arg(view_name)::text = 'decisions' OR
         (i.assignee_type = 'member' AND i.assignee_id = sqlc.arg(member_id)))
    AND n.reason NOT IN ('workflow_acceptance_pending','workflow_takeover_pending')
    AND n.state NOT IN ('accepted','retired')
    AND (n.state = 'review' OR n.status_disposition = 'deferred'
      OR (n.state = 'running' AND n.run_id IS NULL AND i.assignee_type = 'member')
      OR (n.state = 'released' AND n.reason = 'workflow_acceptance_required')))
)
SELECT e.document_id, e.source_template_id, e.source_template_revision, e.issue_id, e.title, e.parent_title, e.state, e.round, e.in_review_at,
       (COALESCE(w.issue_prefix, '') || '-' || e.number::text)::text AS identifier
FROM entries e JOIN workspace w ON w.id = sqlc.arg(workspace_id)
WHERE (sqlc.narg(before_id)::uuid IS NULL OR e.issue_id < sqlc.narg(before_id))
ORDER BY e.issue_id DESC
LIMIT sqlc.arg(page_size);

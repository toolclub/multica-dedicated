-- Server-proxied GitLab MR audit (per-action append-only rows). by AI.Coding

-- name: RecordGitlabMrAudit :exec
INSERT INTO gitlab_mr_audit(task_id, action, project, mr_iid, status_code, ok)
VALUES ($1, $2, $3, $4, $5, $6);

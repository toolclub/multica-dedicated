-- Cross-workspace skill copy during agent duplication (shared-agent-skill-copy,
-- seeyon fork). by AI.Coding
--
-- One row when `skill_id` belongs to another workspace AND is attached to an
-- agent this workspace can reach: a global agent, or one with an ACTIVE share
-- row. `rejected` is the receiver's refusal, not a grant, so it must not open
-- the copy path (CP-14). An archived publisher agent is not reachable either:
-- the receiver's list hides it, so its skills must not stay copyable (CP-7
-- Delta). The extra agent/workspace columns are the provenance the clone
-- writes into `skill.config.origin`.
--
-- `LIMIT 1` prefers the source workspace's own agent, then a global one, so the
-- origin names the agent the skill actually came from whenever the data allows
-- it — a skill can be attached to several agents and any one of them grants
-- reachability.
--
-- This query is METADATA ONLY: the body is represented by `content_bytes`
-- (octet length), never selected. The copy path validates the caps before it
-- asks for the body, so an oversized SKILL.md is refused before its text is
-- loaded. `GetSharedSkillCopyContent` is the second step, called only after the
-- metadata pre-flight passes.

-- name: GetSkillCopyableThroughAgentShare :one
SELECT
    s.id,
    s.workspace_id,
    s.name,
    s.description,
    octet_length(s.content)::bigint AS content_bytes,
    a.id AS source_agent_id,
    a.name AS source_agent_name,
    w.slug AS source_workspace_slug
FROM skill s
JOIN workspace w ON w.id = s.workspace_id
JOIN agent_skill ask ON ask.skill_id = s.id
JOIN agent a ON a.id = ask.agent_id
WHERE s.id = sqlc.arg('skill_id')
  AND s.workspace_id <> sqlc.arg('workspace_id')
  AND s.visibility = 'workspace'
  AND a.archived_at IS NULL
  AND (
    a.is_global
    OR EXISTS (
        SELECT 1 FROM agent_workspace_share sh
        WHERE sh.agent_id = a.id
          AND sh.workspace_id = sqlc.arg('workspace_id')
          AND sh.status = 'active'
    )
  )
ORDER BY (a.workspace_id = s.workspace_id) DESC, a.is_global DESC, a.created_at ASC, a.id ASC
LIMIT 1 FOR SHARE OF s;

-- name: ListSharedSkillCopyFileSizes :many
-- Metadata-only pre-flight for the copy cap (CP-10), step 1 of the three-step
-- read: metadata (this + content_bytes) -> validate -> fetch content/files.
-- The clone validates the body length plus these sizes before
-- GetSharedSkillCopyContent / ListSkillFiles load any text, so a skill over the
-- per-file or bundle limit is refused without being read into memory. Callers
-- skip reserved content paths (SKILL.md) by the returned path, matching the
-- "reserved path is the body, not a file" rule.
--
-- The whole skill_file metadata set is loaded before the 256-file check runs.
-- That is path + size only and bounded by whatever a source skill already
-- holds, so it is accepted as a metadata-sized read rather than a content one.
SELECT
    path,
    octet_length(content)::bigint AS size
FROM skill_file
WHERE skill_id = sqlc.arg('skill_id')
ORDER BY path ASC;

-- name: GetSharedSkillCopyContent :one
-- Step 3 of the copy read, called only after the metadata pre-flight passed.
-- Keeping the body out of GetSkillCopyableThroughAgentShare is what makes the
-- cap a real read boundary for SKILL.md: an oversized body is rejected before
-- this query runs.
SELECT content FROM skill WHERE id = sqlc.arg('skill_id');

-- name: SeeyonLockWorkflowDependencies :exec
-- Serialize the final read across both writers without acquiring the native
-- blocker graph lock after document locks (issue deletion takes those first).
-- A generic plan overestimates the recursive fan-out enough to JIT hundreds
-- of expressions for a handful of links. Scope this to the writing transaction.
SELECT pg_advisory_xact_lock(hashtextextended('seeyon-dependencies:' || sqlc.arg(workspace_id)::uuid::text, 0)),
       set_config('jit', 'off', true);

-- name: SeeyonWorkflowBlockerCycle :one
-- Validation only: workflow edges must not arm a second native wakeup.
-- Follow a manual/stage wait, then switch freely between issues and nodes.
-- Keep the node key even before a newly inserted step has an issue. UNION
-- visits each key once per root, including an existing cycle elsewhere.
WITH RECURSIVE pending_links AS MATERIALIZED (
    -- Newly linked issues are not yet in the execution table while a plan
    -- waits for stop receipts. Only read the applied revision, never drafts.
    SELECT d.id AS document_id, node.value->>'id' AS node_id, i.id AS issue_id
    FROM seeyon_workflow_document d
    JOIN seeyon_workflow_revision r ON r.document_id=d.id AND r.revision=d.active_revision
    CROSS JOIN LATERAL jsonb_array_elements(r.graph->'nodes') node
    JOIN issue i ON i.workspace_id=d.workspace_id AND i.parent_issue_id=d.issue_id
                AND i.id::text=node.value->>'issue_id'
    WHERE d.workspace_id=sqlc.arg(workspace_id)::uuid AND d.deleted_at IS NULL
      AND (d.id=sqlc.narg(applying_document)::uuid OR EXISTS (
          SELECT 1 FROM seeyon_workflow_operation o
          WHERE o.workspace_id=d.workspace_id AND o.document_id=d.id AND o.kind='replan' AND o.state='pending'
      ))
      AND NOT EXISTS (SELECT 1 FROM seeyon_workflow_node n WHERE n.workspace_id=d.workspace_id
                      AND n.document_id=d.id AND n.node_id=node.value->>'id' AND n.state<>'retired')
), bindings AS NOT MATERIALIZED (
    SELECT n.document_id, n.node_id, n.issue_id FROM seeyon_workflow_node n
    WHERE n.workspace_id=sqlc.arg(workspace_id) AND n.state<>'retired'
    UNION ALL SELECT * FROM pending_links
), walk(root_id, issue_id, document_id, node_id) AS (
    SELECT b.issue_id, b.blocker_issue_id, NULL::uuid, NULL::text
    FROM effective_issue_blocker b
    WHERE b.workspace_id = sqlc.arg(workspace_id)::uuid
      AND b.issue_id = ANY(sqlc.arg(issue_ids)::uuid[])
    UNION ALL
    -- Moving a node can also make a later ordinary sibling wait on it.
    SELECT n.issue_id, NULL::uuid, n.document_id, n.node_id FROM bindings n
    WHERE sqlc.arg(stage_changed)::boolean AND n.issue_id=ANY(sqlc.arg(issue_ids)::uuid[])
    UNION
    SELECT w.root_id, link.issue_id, link.document_id, link.node_id
    FROM walk w
    CROSS JOIN LATERAL (
        SELECT b.blocker_issue_id AS issue_id, NULL::uuid AS document_id, NULL::text AS node_id
        FROM effective_issue_blocker b
        WHERE b.workspace_id = sqlc.arg(workspace_id) AND b.issue_id = w.issue_id
        UNION ALL
        SELECT NULL::uuid, n.document_id, n.node_id
        FROM bindings n WHERE w.document_id IS NULL AND n.issue_id = w.issue_id
        UNION ALL
        -- A newly applied revision can still be waiting for its stop receipts.
        -- Never mix the superseded edges or an unapplied draft into that DAG.
        SELECT src.issue_id, d.id, edge.value->>'source'
        FROM seeyon_workflow_document d
        JOIN seeyon_workflow_revision r ON r.document_id=d.id AND r.revision=d.active_revision
        CROSS JOIN LATERAL jsonb_array_elements(NULLIF(r.graph->'edges','null'::jsonb)) edge
        LEFT JOIN bindings src ON src.document_id=d.id AND src.node_id=edge.value->>'source'
        WHERE d.workspace_id = sqlc.arg(workspace_id) AND d.id=w.document_id AND d.deleted_at IS NULL
          AND edge.value->>'kind'='dependency' AND edge.value->>'target'=w.node_id
    ) link
)
SELECT EXISTS(SELECT 1 FROM walk WHERE issue_id=root_id)::boolean AS cyclic;

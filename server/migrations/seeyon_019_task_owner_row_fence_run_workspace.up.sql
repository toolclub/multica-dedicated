-- Seeyon-only. Extend the task-write fence to the run's own workspace.
--
-- 284 locks the workspace rows behind a task's agent, issue and runtime. Since
-- seeyon_016 a task also belongs to the workspace it ran in, and for a shared
-- agent's chat / autopilot / quick-create run none of those three owners lives
-- in that workspace — the receiver. A task enqueued while the receiver's
-- teardown runs would therefore never block, would commit after the sweep's
-- last page, and would leave a row filed under a workspace that no longer
-- exists. The three-pass verification cannot see it: the insert lands after the
-- final scan.
--
-- This is the same predicate with a fourth reference, the run workspace. It
-- joins the same ORDER BY id lock set, so the deterministic lock order that
-- keeps writers and teardown from deadlocking still holds. The run workspace is
-- verified with the other workspaces (step 1) but is not an owner row, so the
-- final owner check still counts only agent / issue / runtime.

CREATE OR REPLACE FUNCTION lock_task_owner_rows(
    p_agent_id uuid,
    p_issue_id uuid,
    p_runtime_id uuid,
    p_workspace_id uuid
)
RETURNS boolean
LANGUAGE plpgsql
AS $$
DECLARE
    required_owners int := (CASE WHEN p_agent_id IS NULL THEN 0 ELSE 1 END)
                  + (CASE WHEN p_issue_id IS NULL THEN 0 ELSE 1 END)
                  + (CASE WHEN p_runtime_id IS NULL THEN 0 ELSE 1 END);
    required int := required_owners
                  + (CASE WHEN p_workspace_id IS NULL THEN 0 ELSE 1 END);
    resolved int;
    distinct_workspaces int;
    locked int;
BEGIN
    -- A row with no owner reference at all cannot belong to any workspace.
    IF required = 0 THEN
        RETURN TRUE;
    END IF;

    WITH owners AS (
        SELECT a.workspace_id FROM agent a WHERE a.id = p_agent_id
        UNION ALL
        SELECT i.workspace_id FROM issue i WHERE i.id = p_issue_id
        UNION ALL
        SELECT r.workspace_id FROM agent_runtime r WHERE r.id = p_runtime_id
        UNION ALL
        SELECT w.id FROM workspace w WHERE w.id = p_workspace_id
    )
    SELECT count(*), count(DISTINCT workspace_id)
    INTO resolved, distinct_workspaces
    FROM owners;

    -- An owner reference that no longer resolves means its row has been deleted —
    -- by a teardown or a merge that already committed, most likely. Refuse without
    -- leaning on the foreign key to report it.
    IF resolved <> required THEN
        RETURN FALSE;
    END IF;

    -- Step 1: the workspaces.
    WITH locked_workspaces AS (
        SELECT w.id
        FROM workspace w
        WHERE w.id IN (
            SELECT a.workspace_id FROM agent a WHERE a.id = p_agent_id
            UNION
            SELECT i.workspace_id FROM issue i WHERE i.id = p_issue_id
            UNION
            SELECT r.workspace_id FROM agent_runtime r WHERE r.id = p_runtime_id
            UNION
            SELECT p_workspace_id
        )
        ORDER BY w.id
        FOR KEY SHARE
    )
    SELECT count(*) INTO locked FROM locked_workspaces;

    IF locked <> distinct_workspaces THEN
        RETURN FALSE;
    END IF;

    -- Step 2: the owner rows, agent then issue then runtime. Re-checking existence
    -- here is what closes the merge window: whoever is deleting one of these rows
    -- holds FOR UPDATE on it, so this either waits for them or finds the row gone.
    locked := 0;

    IF p_agent_id IS NOT NULL THEN
        PERFORM 1 FROM agent WHERE id = p_agent_id FOR KEY SHARE;
        IF FOUND THEN locked := locked + 1; END IF;
    END IF;

    IF p_issue_id IS NOT NULL THEN
        PERFORM 1 FROM issue WHERE id = p_issue_id FOR KEY SHARE;
        IF FOUND THEN locked := locked + 1; END IF;
    END IF;

    IF p_runtime_id IS NOT NULL THEN
        PERFORM 1 FROM agent_runtime WHERE id = p_runtime_id FOR KEY SHARE;
        IF FOUND THEN locked := locked + 1; END IF;
    END IF;

    RETURN locked = required_owners;
END;
$$;

-- The three-argument form keeps its behaviour for the non-insert callers
-- (LinkTaskToIssue, ReassignTasksToRuntime): they do not know the run workspace,
-- and their owner rows already pin it.
CREATE OR REPLACE FUNCTION lock_task_owner_rows(
    p_agent_id uuid,
    p_issue_id uuid,
    p_runtime_id uuid
)
RETURNS boolean
LANGUAGE plpgsql
AS $$
BEGIN
    RETURN lock_task_owner_rows(p_agent_id, p_issue_id, p_runtime_id, NULL);
END;
$$;

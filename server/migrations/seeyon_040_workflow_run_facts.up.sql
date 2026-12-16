CREATE OR REPLACE FUNCTION seeyon_workflow_run_unsettled(run_status text,run_started_at timestamptz,stop_ack_at timestamptz,require_stop_receipt boolean)
RETURNS boolean LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
 SELECT run_status NOT IN ('completed','failed','cancelled') OR (require_stop_receipt AND run_status='cancelled' AND run_started_at IS NOT NULL AND stop_ack_at IS NULL)
$$;

ALTER TABLE seeyon_workflow_task_snapshot
 DROP COLUMN IF EXISTS conversation_consumed_at,
 DROP COLUMN IF EXISTS conversation_credential_consent,
 DROP COLUMN IF EXISTS conversation_plan_hash,
 DROP COLUMN IF EXISTS conversation_proposal_message_id,
 DROP COLUMN IF EXISTS conversation_user_id;

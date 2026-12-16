ALTER TABLE seeyon_workflow_task_snapshot
 ADD COLUMN IF NOT EXISTS conversation_user_id uuid,
 ADD COLUMN IF NOT EXISTS conversation_proposal_message_id uuid,
 ADD COLUMN IF NOT EXISTS conversation_plan_hash text,
 ADD COLUMN IF NOT EXISTS conversation_credential_consent boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS conversation_consumed_at timestamptz;

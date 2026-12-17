-- Member chat eligibility excludes channel input regardless of message role.
-- The role-specific task indexes cannot serve this anti-join.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_seeyon_channel_message_task
    ON chat_message (task_id) WHERE channel_ingested;

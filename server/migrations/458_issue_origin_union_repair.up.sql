-- Migration 446 replaced the upstream origin CHECK with an older Octo-only
-- union, rejecting agent_create and DingTalk/WeCom/Telegram issue inserts.
-- Repair already-migrated databases without rewriting issue provenance.
-- Keep the exclusive lock short; migration 459 validates existing rows.
ALTER TABLE issue
    DROP CONSTRAINT IF EXISTS issue_origin_type_check,
    ADD CONSTRAINT issue_origin_type_check
        CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'octo_chat'))
        NOT VALID;

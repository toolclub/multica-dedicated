-- Only a scope digest travels with an accepted comment, never credential values.
-- Rows created by an older server have no recorded confirmation.
ALTER TABLE comment_delivery_obligation
    ADD COLUMN IF NOT EXISTS seeyon_credential_consent text NOT NULL DEFAULT '';

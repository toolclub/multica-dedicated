CREATE TABLE IF NOT EXISTS ldap_credential (
 token_hash text NOT NULL,
 user_id uuid NOT NULL,
 epoch uuid NOT NULL,
 expires_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);

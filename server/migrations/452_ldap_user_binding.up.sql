CREATE TABLE IF NOT EXISTS ldap_user_binding (
 directory_id text NOT NULL,
 subject_id text NOT NULL,
 user_id uuid NOT NULL,
 login_name text NOT NULL,
 state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','disabled','unavailable')),
 epoch uuid NOT NULL DEFAULT gen_random_uuid(),
 revoked_at timestamptz,
 checked_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now()
);

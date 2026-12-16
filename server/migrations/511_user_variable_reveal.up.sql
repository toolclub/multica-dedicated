-- Append-only audit: the owner revealed a personal variable's plaintext.
-- Records who, which name and when; never the value. by AI.Coding
CREATE TABLE user_variable_reveal (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL,
    name TEXT NOT NULL,
    revealed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

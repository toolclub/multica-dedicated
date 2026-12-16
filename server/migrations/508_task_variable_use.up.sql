-- Append-only audit: which personal variables each task consumed, by name.
-- Never contains the value itself. by AI.Coding
CREATE TABLE task_variable_use (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id UUID NOT NULL,
    name TEXT NOT NULL,
    user_id UUID NOT NULL,
    variable_id UUID NOT NULL,
    used_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

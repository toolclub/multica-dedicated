-- Seeyon-only. Filename prefix seeyon_ sorts after numeric upstream
-- migrations and does not share a number with community files.
--
-- Optional directory an agent is confined to on its runtime machine.
-- NULL keeps the historical unsandboxed working directory. A non-empty value
-- is an absolute path; the daemon refuses to run the task outside it.
ALTER TABLE agent
    ADD COLUMN IF NOT EXISTS confined_workdir TEXT;

COMMENT ON COLUMN agent.confined_workdir IS
    'Absolute directory on the runtime machine. NULL means the historical unsandboxed working directory. When set, the daemon confines the run to this directory and denies reads and writes outside it.';

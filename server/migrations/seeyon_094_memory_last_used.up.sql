ALTER TABLE seeyon_agent_memory ADD COLUMN IF NOT EXISTS last_used_at timestamptz NOT NULL DEFAULT now(),
 ADD COLUMN IF NOT EXISTS last_confirmed_at timestamptz;

CREATE OR REPLACE VIEW seeyon_memory_detail_read AS
SELECT msg.task_id, hit[1] AS id FROM task_message msg
 CROSS JOIN LATERAL regexp_matches(coalesce(msg.input->>'path',msg.input->>'file_path',msg.input->>'filePath',msg.input->>'command',msg.input->>'cmd',''),
 '(?:^|[/\\])experiences[/\\]([0-9a-f-]{36})[.]md(?:$|[^[:alnum:]_.-])','g') hit
 WHERE msg.type='tool_use' AND lower(msg.tool) IN ('read','read_file','bash','exec_command','shell','shell_command');

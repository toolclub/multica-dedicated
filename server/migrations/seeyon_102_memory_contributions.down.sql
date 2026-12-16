DROP TRIGGER IF EXISTS seeyon_memory_node_accepted ON seeyon_workflow_node;
DROP FUNCTION IF EXISTS seeyon_enqueue_accepted_memory();
DROP VIEW IF EXISTS seeyon_memory_extraction_input;
ALTER VIEW seeyon_memory_direct_input RENAME TO seeyon_memory_extraction_input;
DROP VIEW IF EXISTS seeyon_memory_node_run;
DROP VIEW IF EXISTS seeyon_memory_member_chat;

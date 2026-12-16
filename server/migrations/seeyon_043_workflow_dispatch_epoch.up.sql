ALTER TABLE seeyon_workflow_node ADD COLUMN IF NOT EXISTS dispatch_epoch bigint NOT NULL DEFAULT 1;
ALTER TABLE seeyon_workflow_run ADD COLUMN IF NOT EXISTS dispatch_epoch bigint NOT NULL DEFAULT 1;
ALTER TABLE seeyon_workflow_operation ADD COLUMN IF NOT EXISTS dispatch_epoch bigint NOT NULL DEFAULT 0;
UPDATE seeyon_workflow_operation SET dispatch_epoch=1,payload=jsonb_set(payload,'{dispatch_epoch}','1'::jsonb) WHERE node_id<>'' AND NOT(payload ? 'dispatch_epoch');
UPDATE seeyon_workflow_operation o SET payload=jsonb_set(o.payload,'{generation}',to_jsonb(e.generation)) FROM seeyon_workflow_execution e WHERE o.workspace_id=e.workspace_id AND o.document_id=e.document_id AND o.node_id='' AND NOT(o.payload ? 'generation');

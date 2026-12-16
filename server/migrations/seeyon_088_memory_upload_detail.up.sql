ALTER TABLE seeyon_memory_upload ADD COLUMN detail_requested boolean NOT NULL DEFAULT false;
ALTER TABLE seeyon_memory_upload_lineage ADD COLUMN detail_reviewed boolean NOT NULL DEFAULT false;

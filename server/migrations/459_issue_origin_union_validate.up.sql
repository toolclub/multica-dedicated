-- Validate under SHARE UPDATE EXCLUSIVE, allowing normal reads and writes.
ALTER TABLE issue VALIDATE CONSTRAINT issue_origin_type_check;

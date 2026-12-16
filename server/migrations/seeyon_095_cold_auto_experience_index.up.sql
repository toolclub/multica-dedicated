CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_cold_auto_experience_idx ON seeyon_agent_memory (greatest(last_used_at,updated_at),id)
 WHERE scope='agent' AND NOT deleted AND data->>'source_type'='auto_extracted'
 AND data->>'load_mode'='on_demand' AND data->>'status' IN ('active','searchable')
 AND NOT coalesce((data->>'manually_edited')::boolean,false) AND coalesce(data->>'edited_by','')='';

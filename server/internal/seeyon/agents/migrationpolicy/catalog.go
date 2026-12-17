// Package migrationpolicy guards the private Agent Plaza migration lineage.
package migrationpolicy

type Migration struct {
	LegacyVersion string
	Version       string
	UpIndex       string
}

// Catalog retains the exact historical ledger keys. They are never relabelled.
var Catalog = []Migration{
	{"512_seeyon_agent_plaza", "seeyon_002_agent_plaza", ""},
	{"513_seeyon_agent_listing_name", "seeyon_003_agent_listing_name", "seeyon_agent_listing_name_unique"},
	{"514_seeyon_agent_release_version", "seeyon_004_agent_release_version", "seeyon_agent_release_version_unique"},
	{"515_seeyon_agent_operation_request", "seeyon_005_agent_operation_request", "seeyon_agent_operation_request_unique"},
	{"516_seeyon_agent_operation_owner", "seeyon_006_agent_operation_owner", "seeyon_agent_operation_owner_created"},
	{"517_seeyon_agent_installation_operation", "seeyon_007_agent_installation_operation", "seeyon_agent_installation_operation_unique"},
	{"518_seeyon_agent_operation_session", "seeyon_008_agent_operation_session", "seeyon_agent_operation_session_idx"},
	{"519_seeyon_agent_listing_identity", "seeyon_009_agent_listing_identity", "seeyon_agent_listing_id_unique"},
	{"520_seeyon_agent_release_identity", "seeyon_010_agent_release_identity", "seeyon_agent_release_id_unique"},
	{"521_seeyon_agent_operation_identity", "seeyon_011_agent_operation_identity", "seeyon_agent_operation_id_unique"},
	{"522_seeyon_agent_installation_identity", "seeyon_012_agent_installation_identity", "seeyon_agent_installation_agent_id_unique"},
	{"523_seeyon_agent_conversations", "seeyon_013_agent_conversations", ""},
	{"524_seeyon_agent_conversation_identity", "seeyon_014_agent_conversation_identity", "seeyon_agent_conversation_attempt_unique"},
	{"525_seeyon_agent_conversation_messages", "seeyon_015_agent_conversation_messages", ""},
	{"526_seeyon_agent_conversation_message_request", "seeyon_016_agent_conversation_message_request", "seeyon_agent_conversation_message_request_unique"},
	{"527_seeyon_agent_listing_workspace_name", "seeyon_017_agent_listing_workspace_name", "seeyon_agent_listing_workspace_name_unique"},
	{"528_seeyon_agent_listing_global_name_retirement", "seeyon_018_agent_listing_global_name_retirement", ""},
	{"529_seeyon_agent_conversation_session", "seeyon_019_agent_conversation_session", "seeyon_agent_conversation_session_idx"},
	{"530_seeyon_bootstrap_registry", "seeyon_020_bootstrap_registry", ""},
	{"531_seeyon_bootstrap_identity", "seeyon_021_bootstrap_identity", "seeyon_bootstrap_id_unique"},
	{"532_seeyon_bootstrap_workspace_version", "seeyon_022_bootstrap_workspace_version", "seeyon_bootstrap_workspace_version_unique"},
	{"533_seeyon_bootstrap_default_workspace", "seeyon_023_bootstrap_default_workspace", "seeyon_bootstrap_default_workspace_unique"},
	{"534_seeyon_bootstrap_event_identity", "seeyon_024_bootstrap_event_identity", "seeyon_bootstrap_event_id_unique"},
	{"535_seeyon_bootstrap_event_workspace", "seeyon_025_bootstrap_event_workspace", "seeyon_bootstrap_event_workspace"},
	{"536_seeyon_bootstrap_legacy_pin", "seeyon_026_bootstrap_legacy_pin", "seeyon_bootstrap_legacy_operation_unique"},
}

func ConcurrentUpIndexes() map[string]string {
	out := map[string]string{
		"seeyon_104_memory_channel_task_index":           "idx_seeyon_channel_message_task",
		"seeyon_095_cold_auto_experience_index":          "seeyon_cold_auto_experience_idx",
		"seeyon_081_memory_upload_owner":                 "seeyon_memory_upload_owner_idx",
		"seeyon_082_memory_upload_ready":                 "seeyon_memory_upload_ready_idx",
		"seeyon_084_memory_upload_fingerprint":           "seeyon_memory_upload_fingerprint_idx",
		"seeyon_075_memory_extraction_identity":          "seeyon_memory_extraction_identity",
		"seeyon_076_memory_extraction_ready":             "seeyon_memory_extraction_ready",
		"seeyon_073_agent_workspace_link_identity":       "seeyon_agent_workspace_link_identity",
		"seeyon_049_agent_memory_identity":               "seeyon_agent_memory_identity",
		"seeyon_050_agent_memory_scope":                  "seeyon_agent_memory_scope",
		"seeyon_051_agent_memory_delivery_identity":      "seeyon_agent_memory_delivery_identity",
		"seeyon_053_agent_memory_delivery_scope":         "seeyon_agent_memory_delivery_scope",
		"seeyon_055_agent_memory_delivery_created":       "seeyon_agent_memory_delivery_created",
		"seeyon_056_agent_memory_delivery_uncompacted":   "seeyon_agent_memory_delivery_uncompacted",
		"seeyon_058_agent_memory_event_identity":         "seeyon_agent_memory_event_identity",
		"seeyon_059_agent_memory_event_scope":            "seeyon_agent_memory_event_scope",
		"seeyon_060_agent_memory_event_retention":        "seeyon_agent_memory_event_retention",
		"seeyon_062_workspace_file_operation_identity":   "seeyon_workspace_file_operation_identity",
		"seeyon_063_workspace_file_operation_pending":    "seeyon_workspace_file_operation_pending",
		"seeyon_064_workspace_file_operation_retention":  "seeyon_workspace_file_operation_retention",
		"seeyon_065_memory_sync_lookup":                  "seeyon_memory_sync_lookup",
		"seeyon_069_memory_sync_capture_index":           "seeyon_memory_sync_capture_idx",
		"seeyon_070_memory_sync_completed_capture_index": "seeyon_memory_sync_completed_capture_idx",
	}
	for _, m := range Catalog {
		if m.UpIndex != "" {
			out[m.Version] = m.UpIndex
		}
	}
	return out
}

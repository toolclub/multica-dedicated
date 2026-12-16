import { useT } from "../../i18n";

const messages = {
 runtime_busy: "busy", account_busy: "busy", busy: "busy",
 runtime_required: "no_runtime", runtime_offline: "runtime_offline",
 runtime_changed: "reconnect_notice", app_runtime_changed: "reconnect_notice",
 app_owner_changed: "owner_changed", app_binding_changed: "binding_changed", binding_changed: "binding_changed",
 daemon_update_required: "daemon_update_required", app_runtime_unsupported: "unsupported", runtime_unsupported: "unsupported",
 too_many_operations: "connection_limit", account_limit: "account_limit",
 credential_recovery_required: "credential_recovery", reauthorization_required: "needs_authorization", app_needs_authorization: "needs_authorization",
 authorization_expired: "authorization_expired", operation_expired: "authorization_expired",
 native_credentials_unavailable: "authorization_failed", authorization_changed: "authorization_failed",
 authorization_cancelled: "authorization_cancelled", authorization_failed: "authorization_failed", authorization_denied: "authorization_failed",
 runtime_unavailable: "authorization_runtime_unavailable", runtime_timeout: "authorization_runtime_unavailable",
 native_start_failed: "authorization_start_failed", native_request_failed: "authorization_start_failed", native_request_expired: "authorization_start_failed",
 authorizer_install_required: "install_connector", authorizer_unavailable: "install_connector",
 app_connection_unavailable: "needs_authorization", app_storage_unavailable: "credential_recovery", shared_app_authorization_required: "shared_unavailable",
 skills_unavailable: "skill_unavailable", app_skill_name_conflict: "skill_conflict",
 invalid_callback: "callback_mismatch", forbidden: "read_only", read_only: "read_only",
} as const;

export function useAppErrorText() {
 const { t } = useT("agents");
 return (code: unknown) => {
  const key = typeof code === "string" && Object.hasOwn(messages, code) ? messages[code as keyof typeof messages] : "action_failed";
  return t(($) => $.agent_apps[key]);
 };
}

import { View } from "react-native";
import { appTaskWarnings } from "@multica/core/seeyon/agentapps/task-warnings";
import type { TaskMessagePayload } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { useT } from "@/lib/i18n";

const reasons = {
  runtime_busy: "busy", account_busy: "busy",
  app_needs_authorization: "authorization", app_connection_unavailable: "authorization",
  reauthorization_required: "authorization", app_owner_changed: "authorization",
  runtime_changed: "runtime", app_runtime_changed: "runtime", runtime_offline: "runtime",
  daemon_update_required: "upgrade", app_runtime_unsupported: "upgrade",
  skills_unavailable: "skills", app_skill_name_conflict: "skills",
  shared_app_authorization_required: "shared",
  app_binding_changed: "changed",
} as const;

export function ApplicationTaskWarnings({ items }: { items: readonly TaskMessagePayload[] }) {
  const { t } = useT("chat");
  const warnings = appTaskWarnings(items);
  if (!warnings.length) return null;
  return (
    <View accessibilityRole="alert" className="gap-1 rounded-lg border border-border bg-muted/20 p-3">
      <Text className="text-sm font-medium">{t("app_warnings.title")}</Text>
      {warnings.map((warning) => {
        const reason = reasons[warning.code as keyof typeof reasons] ?? "unavailable";
        return <Text key={warning.plugin_id} className="text-sm text-muted-foreground">{warning.plugin_id}: {t(`app_warnings.${reason}`)}</Text>;
      })}
      <Text className="text-xs text-muted-foreground">{t("app_warnings.recovery")}</Text>
    </View>
  );
}

import type { AppStatus } from "@multica/core/seeyon/agentapps";
import { Check, AlertCircle, Loader2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

export function AppStatusLabel({ status, reason, className }: { status: AppStatus; reason?: string; className?: string }) {
  const { t } = useT("agents");
  const Icon = status === "connected" ? Check : status === "not_connected" || status === "disabled" ? null : AlertCircle;
  return <span className={cn("inline-flex items-center gap-1.5 text-caption", status === "connected" ? "text-success" : "text-muted-foreground", className)}>
    {Icon && <Icon aria-hidden="true" className="size-3.5 shrink-0" />}
    {status === "unsupported" && reason === "daemon_update_required" ? t(($) => $.agent_apps.daemon_update_required) : t(($) => $.agent_apps[status])}
  </span>;
}

export function AppLoading() {
  const { t } = useT("agents");
  return <p role="status" className="flex items-center gap-2 py-6 text-caption text-muted-foreground"><Loader2 aria-hidden="true" className="size-4 animate-spin motion-reduce:animate-none" />{t(($) => $.agent_apps.loading)}</p>;
}

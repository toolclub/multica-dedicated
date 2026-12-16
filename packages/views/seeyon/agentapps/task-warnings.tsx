import { AlertTriangle } from "@multica/ui/icons";
import { appTaskWarnings } from "@multica/core/seeyon/agentapps";
import { useT } from "../../i18n";
import { useAppErrorText } from "./app-errors";

export function ApplicationTaskWarnings({ items }: { items: readonly { type: string; tool?: string | null; input?: unknown }[] }) {
 const { t } = useT("agents");
 const errorText = useAppErrorText();
 const warnings = appTaskWarnings(items);
 if (!warnings.length) return null;
 return <div role="status" className="mx-4 my-2 flex shrink-0 items-start gap-2 rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-caption">
  <AlertTriangle aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-warning" />
  <div className="min-w-0"><p className="font-medium">{t(($) => $.agent_apps.task_apps_omitted)}</p>
   <ul className="mt-1 space-y-1">{warnings.map((warning) => <li key={warning.plugin_id} className="break-words">{warning.plugin_id}: {errorText(warning.code)}</li>)}</ul>
   <p className="mt-1 text-muted-foreground">{t(($) => $.agent_apps.task_apps_recovery)}</p>
  </div>
 </div>;
}

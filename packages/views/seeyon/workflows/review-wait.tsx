"use client";

import { useT, useTimeAgo } from "../../i18n";

export function ReviewWait({ since }: { since?: string | null }) {
  const { t } = useT("workflowOrchestration");
  const ago = useTimeAgo();
  if (!since || !Number.isFinite(Date.parse(since))) return null;
  return <time dateTime={since} className="text-caption text-muted-foreground">
    {t($ => $.library.submitted, { time: ago(since) })}
  </time>;
}

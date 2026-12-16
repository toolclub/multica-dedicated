"use client";

import { useEffect, useState } from "react";
import { ExternalLink } from "@multica/ui/icons";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import type { WorkflowWaitingRun } from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { AppLink } from "../../navigation";
import { useLocale } from "../../i18n";
import { useExecutionCopy } from "./execution-copy";

/** One batched observation describes the runs that delay this applied plan. */
export function WorkflowWaitingRuns({ runs, pending = false, canConfirm, onConfirm }: { runs: WorkflowWaitingRun[]; pending?:boolean; canConfirm?:(run:WorkflowWaitingRun)=>boolean; onConfirm?:(run:WorkflowWaitingRun)=>void }) {
  const c = useExecutionCopy();
  const paths = useWorkspacePaths();
  const locale = useLocale();
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 10_000);
    return () => clearInterval(timer);
  }, []);
  return <ul aria-label={c.waitingRuns} className="max-h-48 space-y-2 overflow-y-auto">
    {runs.map((run) => {
      const since = run.waitingSince ? Date.parse(run.waitingSince) : NaN;
      const minutes = Number.isFinite(since) ? Math.max(0, Math.floor((now - since) / 60_000)) : undefined;
      const elapsed = minutes === undefined ? "" : minutes === 0 ? c.waitingBrief : c.waitingMinutes.replace("{{count}}", new Intl.NumberFormat(locale).format(minutes));
      return <li key={run.taskId} className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg bg-muted/50 px-3 py-2 text-caption">
        <span className="font-medium">{run.agentName || c.waitingAgent}</span>
        <span title={run.taskId} className="text-muted-foreground">{c.waitingRun} {run.taskId.slice(-8)}</span>
        {(run.runtimeId || run.runtimeLabel) && <span className="text-muted-foreground">{run.runtimeLabel || c.waitingRuntime}</span>}
        {elapsed && <span className="text-muted-foreground">{elapsed}</span>}
        {run.issueId && <AppLink href={paths.issueDetail(issueRouteRef({ id: run.issueId, identifier: run.issueIdentifier }))} target="_blank" aria-label={`${c.waitingIssue}: ${run.issueIdentifier || c.waitingRun}`} className="inline-flex items-center gap-1 text-brand hover:underline">{run.issueIdentifier || c.waitingIssue}<ExternalLink className="size-3" /></AppLink>}
        {run.canConfirmStopped && run.dispatchedAt && canConfirm?.(run) && <Button type="button" variant="outline" size="xs" disabled={pending} onClick={()=>onConfirm?.(run)}>{c.confirmStopped}</Button>}
      </li>;
    })}
  </ul>;
}

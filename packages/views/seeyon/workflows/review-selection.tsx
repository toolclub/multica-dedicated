"use client";

import { useEffect, useRef, useState } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { WorkflowRefreshNotice } from "./refresh-notice";

// Pin the initial item as well as explicit choices. A refresh must not put a
// different task's approval under the pointer when the current one disappears.
export function useReviewSelection<T>(scope: string, items: T[], key: (item: T) => string) {
  const first = items[0];
  const [selection, setSelection] = useState<{ scope: string; key: string }>();
  const selected = selection?.scope === scope ? selection.key : undefined;
  if (first && !selected) setSelection({ scope, key: key(first) });
  if (!first && selection) setSelection(undefined);
  const current = selected ? items.find(item => key(item) === selected) : first;
  return { current, select: (item: T) => setSelection({ scope, key: key(item) }) };
}

// The graph and its execution are fetched on different schedules. Refresh
// both once per mismatched pair without looping on repeated renders.
export function ReviewPlanRefresh({ referenceId, graphHash, planHash, failed, onRetry }: {
  referenceId: string;
  graphHash: string;
  planHash: string;
  failed: boolean;
  onRetry: () => void;
}) {
  const { t } = useT("workflowOrchestration");
  const requested = useRef<string | null>(null);
  useEffect(() => {
    const key = JSON.stringify([referenceId, graphHash, planHash]);
    if (requested.current === key) return;
    requested.current = key;
    onRetry();
  }, [referenceId, graphHash, planHash, onRetry]);
  if (failed) return <WorkflowRefreshNotice failed onRetry={onRetry}/>;
  return <div className="flex flex-wrap items-center gap-2 p-2 text-body-sm text-muted-foreground">
    <span role="status">{t($ => $.inbox.updating)}</span>
    <Button type="button" size="xs" variant="ghost" onClick={onRetry}>{t($ => $.execution.refresh)}</Button>
  </div>;
}

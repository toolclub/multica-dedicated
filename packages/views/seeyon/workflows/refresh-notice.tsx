"use client";

import { Button } from "@multica/ui/components/ui/button";
import { useWorkflowCopy } from "./copy";

export function WorkflowRefreshNotice({ failed, onRetry }: { failed: boolean; onRetry: () => void }) {
  const c = useWorkflowCopy();
  if (!failed) return null;
  return (
    <p role="alert" className="mt-2 flex flex-wrap items-center gap-2 text-caption text-destructive">
      {c.refreshFailed}
      <Button type="button" variant="link" size="xs" onClick={onRetry}>{c.retry}</Button>
    </p>
  );
}

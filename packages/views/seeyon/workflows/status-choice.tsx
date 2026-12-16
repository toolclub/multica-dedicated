"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { workflowConfigOptions, workflowKeys, workflowStatusContexts, type WorkflowStatusContext } from "@multica/core/seeyon/workflows";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import type { Issue, IssueStatus, UpdateIssueRequest } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { useT } from "../../i18n";
import { nodeIntent } from "./node-intent";

type Subject = Pick<Issue, "id" | "status">;
type Choice = {
  nodes: WorkflowStatusContext[];
  single: boolean;
  completing: boolean;
  workspaceId: string;
  apply: (intent: Partial<UpdateIssueRequest>, managed?: boolean) => void;
};

// Drops, batch selections and shortcuts specify a target status but not whether the
// member wants to advance the workflow. Resolve bindings before persisting.
export function useWorkflowStatusChoice(workspaceId: string) {
  const cache = useQueryClient();
  const { categoryOf } = useIssueStatuses(workspaceId);
  const { t } = useT("workflowOrchestration");
  const [choice, setChoice] = useState<Choice | null>(null);
  const generation = useRef(0);
  useEffect(() => () => { generation.current++; }, [workspaceId]);
  const choose = useCallback(async (issues: Subject[], target: IssueStatus, apply: Choice["apply"], cancel?: () => void) => {
    const version = ++generation.current;
    const completing = categoryOf(target) === "done";
    const closing = categoryOf(target) === "closed";
    const candidates = issues.filter(i => i.status !== target && !(completing && categoryOf(i.status) === "done"));
    if (!candidates.length) { apply({}); return; }
    try {
      const config = await cache.fetchQuery({ ...workflowConfigOptions(workspaceId), retry: false }).catch(error => {
        if (error instanceof ApiError && [404, 405].includes(error.status)) return null;
        throw error;
      });
      if (version !== generation.current) { cancel?.(); return; }
      const ids = candidates.map(i => i.id);
      const nodes = config?.supports_status_intent ? await cache.fetchQuery({
        queryKey: [...workflowKeys.statusContexts(workspaceId), ids],
        queryFn: () => workflowStatusContexts(ids),
        staleTime: 0,
        retry: false,
      }) : [];
      if (version !== generation.current) { cancel?.(); return; }
      if (!nodes.length) { apply({}); return; }
      const affected = nodes.filter(n => !closing && (completing ? n.state !== "accepted" : n.state === "accepted"));
      if (!affected.length) { apply({}, true); return; }
      cancel?.();
      setChoice({ nodes: affected, single: issues.length === 1, completing, workspaceId, apply });
    } catch (err) {
      cancel?.();
      if (version === generation.current) toast.error(err instanceof Error ? err.message : t($ => $.execution.failed));
    }
  }, [cache, categoryOf, t, workspaceId]);
  function settle(intent: "advance" | "status_only") {
    if (!choice || choice.workspaceId !== workspaceId) return;
    setChoice(null);
    // Native transitions already advance eligible nodes. Without a per-node
    // observation, don't consume a deferred result by rewriting an unchanged
    // done status elsewhere in the same batch.
    choice.apply(nodeIntent(intent, choice.nodes, !choice.single));
  }
  const dialog = choice && choice.workspaceId === workspaceId && <Dialog open onOpenChange={open => { if (!open) setChoice(null); }}>
    <DialogContent className="grid-cols-1 sm:max-w-lg">
      <DialogHeader>
        <DialogTitle>{t($ => $.statusIntent.question)}</DialogTitle>
        <DialogDescription>{t($ => $.statusIntent.affected, { count: choice.nodes.length })}</DialogDescription>
      </DialogHeader>
      <DialogFooter className="min-w-0 sm:flex-wrap [&>button]:h-auto [&>button]:min-h-8 [&>button]:max-w-full [&>button]:whitespace-normal">
        <Button variant="ghost" onClick={()=>setChoice(null)}>{t($=>$.statusIntent.cancel)}</Button>
        <Button variant="outline" onClick={()=>settle("status_only")}>{t($=>$.statusIntent.onlyStatus)}</Button>
        <Button onClick={()=>settle("advance")}>{choice.completing ? t($=>$.statusIntent.advance) : t($=>$.statusIntent.reopen)}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>;
  return { choose, dialog };
}

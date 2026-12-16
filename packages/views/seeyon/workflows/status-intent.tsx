"use client";

import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { workflowConfigOptions, workflowKeys, workflowStatusContexts } from "@multica/core/seeyon/workflows";
import type { IssueStatus, UpdateIssueRequest } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

import { nodeIntent } from "./node-intent";
import { useWorkflowStatusChoice } from "./status-choice";

function useMenuContexts(workspaceId: string, ids: string[]) {
  const config = useQuery({ ...workflowConfigOptions(workspaceId), retry: false });
  const contexts = useQuery({
    queryKey: [...workflowKeys.statusContexts(workspaceId), ids],
    queryFn: () => workflowStatusContexts(ids),
    enabled: config.data?.supports_status_intent === true,
    retry: false,
  });
  if (config.isError || config.isPending) return undefined;
  if (!config.data.supports_status_intent) return [];
  return contexts.isError ? undefined : contexts.data;
}

// Resolve only while the picker is open. If the user clicked before the
// consequence was visible, use the same choice as a board drop.
export type StatusSelection = (
  target: IssueStatus, completing: boolean,
  apply: (updates: Partial<UpdateIssueRequest>) => void,
) => { select: () => void; consequence?: string };

export function WorkflowStatusRows({ workspaceId, issueId, status, children, chooseAfterClose }: {
  workspaceId: string;
  issueId: string;
  status: IssueStatus;
  chooseAfterClose?: ReturnType<typeof useWorkflowStatusChoice>["choose"];
  children: (selection: StatusSelection, managed: boolean) => ReactNode;
}) {
  const { t } = useT("workflowOrchestration");
  const nodes = useMenuContexts(workspaceId, [issueId]);
  const { choose, dialog } = useWorkflowStatusChoice(workspaceId);
  const node = nodes?.find(n => n.issue_id === issueId);
  const selection: StatusSelection = (target, completing, apply) => {
    const changing = node && (completing ? node.state !== "accepted" : node.state === "accepted");
    return {
      consequence: changing ? t($ => completing ? $.statusIntent.finishStep : $.statusIntent.resumeStep) : undefined,
      select() {
        if (!nodes) {
          void (chooseAfterClose ?? choose)([{id: issueId, status}], target, apply);
          return;
        }
        apply(changing ? nodeIntent("advance", [node]) : {});
      },
    };
  };
  return <>{children(selection, !!node)}{dialog}</>;
}

/** Mounted only in an open status menu; large boards don't subscribe per card. */
export function WorkflowStatusOptions({ workspaceId, ids, single, done, ongoing, status, apply, renderItem }: {
  workspaceId: string;
  ids: string[];
  single: boolean;
  renderItem?: (label: string, select: () => void) => ReactNode;
  done?: IssueStatus;
  ongoing?: IssueStatus;
  status: IssueStatus | null;
  apply: (updates: Partial<UpdateIssueRequest>) => void;
}) {
  const { t } = useT("workflowOrchestration");
  const nodes = useMenuContexts(workspaceId, ids) ?? [];
  if (!nodes.length) return null;
  const accepted = nodes.some(node => node.state === "accepted");
  const deferred = nodes.some(node => node.status_disposition === "deferred");
  const preserved = nodes.some(node => node.status_disposition === "accepted_preserved");
  function select(target: IssueStatus, intent: "advance" | "status_only") {
    // Earlier servers support a shared batch intent but ignore per-Issue observations.
    const updates = !single && nodes.every(node => node.issue_revision === undefined)
      ? {workflow_status_intent: intent}
      : nodeIntent(intent, nodes, !single);
    apply({ status: target, ...updates });
  }
  const actions: {label: string; select: () => void}[] = [];
  if (done && deferred) actions.push({label: t($ => $.statusIntent.advance), select: () => select(done, "advance")});
  if (ongoing && status === ongoing && preserved) actions.push({label: t($ => $.statusIntent.reopen), select: () => select(ongoing, "advance")});
  if (done && status !== done) actions.push({label: t($ => $.statusIntent.onlyDone), select: () => select(done, "status_only")});
  if (ongoing && status !== ongoing && accepted) actions.push({label: t($ => $.statusIntent.keepAcceptance), select: () => select(ongoing, "status_only")});
  if (!actions.length) return null;
  if (renderItem) return <>{actions.map(action => renderItem(action.label, action.select))}</>;
  return (
    <div className="grid gap-0.5 border-t px-1 py-1" data-testid="workflow-status-options">
      {actions.map(action => <Button key={action.label} type="button" variant="ghost" size="sm" className="justify-start" onClick={action.select}>
        {action.label}
      </Button>)}
    </div>
  );
}

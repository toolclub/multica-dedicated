"use client";

import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useUpdateIssueBlockers, useUpdateIssueBlocking } from "@multica/core/issues/blockers";
import {
  workflowExecutionOptions,
  workflowReferencesOptions,
  type WorkflowExecution,
  type WorkflowGraph,
} from "@multica/core/seeyon/workflows";
import { IssuePickerModal } from "./issue-picker-modal";
import { useT } from "../i18n";

const workflowCycle = "This would create a cycle with workflow dependencies. Remove the conflicting blocker or use a rework edge.";

// Follow the applied graph, including steps whose issue hasn't been created
// yet. Only the execution tells us which issues currently belong to its nodes.
function reversePathIssues(
  graph: WorkflowGraph, execution: WorkflowExecution, issueId: string, direction: "blocked_by" | "blocking",
): string[] {
  const retired = new Set(execution.nodes.filter((node) => node.state === "retired").map((node) => node.nodeId));
  const current = execution.nodes.find((node) => node.issueId === issueId && !retired.has(node.nodeId));
  if (!current) return [];
  const next = new Map<string, string[]>();
  for (const { source, target, kind } of graph.edges) {
    if (kind !== "dependency" || retired.has(source) || retired.has(target)) continue;
    const [from, to] = direction === "blocked_by" ? [source, target] : [target, source];
    const links = next.get(from) ?? [];
    links.push(to);
    next.set(from, links);
  }
  const reached = new Set([current.nodeId]);
  for (const id of reached) {
    for (const linked of next.get(id) ?? []) reached.add(linked);
  }
  return execution.nodes.flatMap((node) =>
    node.issueId && node.issueId !== issueId && reached.has(node.nodeId) ? [node.issueId] : [],
  );
}

/**
 * Adds a manual blocker edge (MUL-8860). `blocked_by` picks an issue this one
 * waits for; `blocking` picks an issue that waits for this one, written on
 * that issue (MUL-10050). Shared by the sidebar's Relations section, its add
 * row and the Relations submenu of the issue actions menu, so every entry
 * point writes through the same path. The picker stays open while the write
 * is in flight and shows the server's error in place (a cycle, an issue the
 * caller can't see), closing only once the edge is saved.
 */
export function AddBlockerIssueModal({
  open = true,
  onClose,
  onOpenChangeComplete,
  data,
  direction = "blocked_by",
}: {
  open?: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data: Record<string, unknown> | null;
  direction?: "blocked_by" | "blocking";
}) {
  const { t } = useT("issues");
  const { t: tWorkflow } = useT("workflowOrchestration");
  const issueId = (data?.issueId as string) || "";
  const wsId = useWorkspaceId();
  const blockedBy = useUpdateIssueBlockers(wsId, issueId);
  const blocking = useUpdateIssueBlocking(wsId, issueId);
  const mutation = direction === "blocking" ? blocking : blockedBy;

  // List rows don't carry blocked_by or blocking, so read the detail for
  // what to exclude.
  const { data: issue } = useQuery({
    ...issueDetailOptions(wsId, issueId),
    enabled: !!issueId,
  });
  const linked = direction === "blocking" ? issue?.blocking : issue?.blocked_by;
  const parent = issue?.parent_issue_id;
  const references = useQuery({
    ...workflowReferencesOptions(wsId, { issueId: parent ?? "" }, true),
    enabled: open && !!parent,
    refetchInterval: false,
    retry: false,
  });
  const reference = parent && !references.isError
    ? references.data?.find((doc) => doc.activeRevision && doc.activeGraph)
    : undefined;
  const execution = useQuery({
    ...workflowExecutionOptions(wsId, reference?.id ?? ""),
    enabled: open && !!reference,
    refetchInterval: false,
    retry: false,
  });
  const stale = execution.isError || (reference?.activePlanHash && execution.data?.planHash &&
    reference.activePlanHash !== execution.data.planHash);
  const excludeIds = [
    issueId,
    ...(issue?.parent_issue_id ? [issue.parent_issue_id] : []),
    ...(linked ?? []).filter((b) => b.via === "manual").map((b) => b.id),
    ...(reference?.activeGraph && execution.data && !stale
      ? reversePathIssues(reference.activeGraph, execution.data, issueId, direction)
      : []),
  ];
  const error = mutation.isError ? mutation.error.message : undefined;
  const callbacks = {
    onSuccess: onClose,
    onError: (err: Error) => {
      if (!parent || err.message !== workflowCycle) return;
      void references.refetch({ cancelRefetch: false });
      if (reference) void execution.refetch({ cancelRefetch: false });
    },
  };

  return (
    <IssuePickerModal
      open={open}
      onOpenChange={(v) => {
        if (!v) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
      title={direction === "blocking" ? t(($) => $.relations.block_title) : t(($) => $.relations.wait_title)}
      description={direction === "blocking" ? t(($) => $.relations.blocking_picker_hint) : t(($) => $.waiting.picker_hint)}
      error={error === workflowCycle ? tWorkflow(($) => $.editor.cycle) : error}
      pending={mutation.isPending}
      closeOnSelect={false}
      excludeIds={excludeIds}
      // A parent and its sub-issues can't block each other either way.
      isSelectable={(candidate) => candidate.parent_issue_id !== issueId}
      onSelect={(candidate) =>
        direction === "blocking"
          ? blocking.mutate({ dependentId: candidate.id }, callbacks)
          : blockedBy.mutate({ blocked_by: [candidate.id] }, callbacks)
      }
    />
  );
}

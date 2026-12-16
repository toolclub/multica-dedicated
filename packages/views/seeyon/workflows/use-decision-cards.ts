"use client";

import { useState } from "react";
import { useAuthStore } from "@multica/core/auth";
import type { WorkflowAcceptanceEvidence, WorkflowExecution, WorkflowGraph } from "@multica/core/seeyon/workflows";
import type { WorkflowReworkDraft } from "./execution-controls";
import { needsWorkflowDecision, showNodeCard } from "./node-progress-state";

type DraftContent = {
  rework?: WorkflowReworkDraft;
  evidence?: WorkflowAcceptanceEvidence;
  evidenceRevision?: number;
};

type DecisionDraft = DraftContent & { scope: string; round: number; pinned: boolean };
export type DecisionEdit = {
  delivery: string;
  draft?: DecisionDraft;
  updateDraft: (patch: DraftContent) => void;
  previous: [string, DecisionDraft][];
  discard: (key: string) => void;
};

// Hold drafts above conditional cards. An old request settling can clear
// only its own delivery, even after the node has changed rounds.
export function useDecisionCards(wsId: string, referenceId?: string, execution?: WorkflowExecution) {
  const userId = useAuthStore(state => state.user?.id);
  const [drafts, setDrafts] = useState<Map<string, DecisionDraft>>(() => new Map());
  const nodes = new Map(execution?.nodes.map(node => [node.nodeId, node]));
  const key = (id: string) => JSON.stringify([userId, wsId, referenceId, id, nodes.get(id)?.issueId]);
  const active = execution?.state === "active" || execution?.state === "paused";

  function decisionsFor(graph: WorkflowGraph) {
    const pinned = new Set([...drafts.values()].filter(item => item.pinned).map(item => item.scope));
    const visible = graph.nodes.filter(def => (active && showNodeCard(nodes.get(def.id))) || pinned.has(key(def.id)));
    const priority = (id: string) => needsWorkflowDecision(nodes.get(id)) ? 0 : pinned.has(key(id)) ? 1 : 2;
    return visible.sort((a, b) => priority(a.id) - priority(b.id));
  }

  function draftProps(id: string): DecisionEdit {
    const scope = key(id);
    const node = nodes.get(id);
    const delivery = JSON.stringify([scope, node?.round, node?.dispatchEpoch, node?.state === "accepted"]);
    return {
      delivery,
      draft: drafts.get(delivery),
      previous: [...drafts].filter(([k, item]) => item.scope === scope && k !== delivery),
      discard(k) {
        setDrafts(current => {
          const next = new Map(current);
          next.delete(k);
          return next;
        });
      },
      updateDraft(patch) {
        if (!node) return;
        setDrafts(current => {
          const next = new Map(current);
          const updated = { scope, round: node.round, pinned: showNodeCard(node), ...current.get(delivery), ...patch };
          if (updated.rework || updated.evidence) next.set(delivery, updated);
          else next.delete(delivery);
          return next;
        });
      },
    };
  }

  return { decisionsFor, draftProps };
}

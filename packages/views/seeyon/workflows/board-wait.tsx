"use client";

import { createContext, useContext, useMemo, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Clock3 } from "@multica/ui/icons";
import type { Issue } from "@multica/core/types";
import { workflowConfigOptions, workflowKeys, workflowStatusContexts } from "@multica/core/seeyon/workflows";
import { useT } from "../../i18n";

const WaitingRounds = createContext<ReadonlyMap<string, number>>(new Map());
const ManagedIssues = createContext<ReadonlySet<string>>(new Set());

export function useManagedBoardIssues() {
  return useContext(ManagedIssues);
}

// One batched read for the board. A workflow wait does not move the native
// card, change a custom status, or trigger the project's handoff rules.
export function WorkflowBoardWaits({ wsId, issues, children }: {
  wsId: string;
  issues: Pick<Issue, "id" | "parent_issue_id">[];
  children: ReactNode;
}) {
  const ids = useMemo(() => issues.filter(issue => issue.parent_issue_id).map(issue => issue.id).sort(), [issues]);
  const config = useQuery({ ...workflowConfigOptions(wsId), enabled: !!ids.length, retry: false });
  const contexts = useQuery({
    queryKey: [...workflowKeys.statusContexts(wsId), ids],
    queryFn: () => workflowStatusContexts(ids),
    enabled: !!ids.length && config.data?.supports_status_intent === true,
    refetchInterval: 15_000,
    retry: false,
  });
  const waiting = useMemo(() => new Map(contexts.data?.filter(row => row.state === "waiting")
    .map(row => [row.issue_id, row.round])), [contexts.data]);
  const managed = useMemo(() => new Set(contexts.data?.map(row => row.issue_id)), [contexts.data]);
  return (
    <ManagedIssues.Provider value={managed}>
      <WaitingRounds.Provider value={waiting}>{children}</WaitingRounds.Provider>
    </ManagedIssues.Provider>
  );
}

export function WorkflowBoardWait({ issueId }: { issueId: string }) {
  const round = useContext(WaitingRounds).get(issueId);
  const { t } = useT("workflowOrchestration");
  if (!round) return null;
  return <div className="mt-1 inline-flex max-w-full items-center gap-1 rounded-sm bg-warning/10 px-1.5 py-0.5 text-caption text-warning">
    <Clock3 aria-hidden="true" className="size-3 shrink-0"/>
    {round > 1 ? t($ => $.progress.reworkWait, {round}) : t($ => $.execution.waiting)}
  </div>;
}

"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, ListChecks as ClipboardCheck, RefreshCw } from "@multica/ui/icons";
import { useReviews } from "./review-inbox-entry";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { workflowApi, workflowExecutionOptions, workflowKeys } from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { JoinSummary, WorkflowNodeProgress } from "./node-progress";
import { ReviewPlanRefresh, useReviewSelection } from "./review-selection";
import { ReviewWait } from "./review-wait";
import { useDecisionCards } from "./use-decision-cards";
import { WorkflowRefreshNotice } from "./refresh-notice";

type QueueRow = Awaited<ReturnType<typeof workflowApi.library>>["items"][number];

export function ReviewInbox({ wsId }: { wsId: string }) {
  const { t } = useT("workflowOrchestration");
  const { t: inbox } = useT("inbox");
  const paths = useWorkspacePaths();
  const client = useQueryClient();
  const [team, setTeam] = useState(false);
  const query = useReviews(wsId, team);
  const rows = query.data?.pages.flatMap(p => p.items) ?? [];
  const {current:row, select} = useReviewSelection(team ? "team" : "mine", rows,
    item => JSON.stringify([item.document_id, item.issue_id]));
  return <section aria-label={t($ => $.inbox.title)} className="flex h-full min-h-0 flex-1 flex-col">
    <header className="flex flex-wrap items-center gap-3 border-b px-4 py-3">
      <AppLink href={paths.inbox()} className="inline-flex items-center gap-1 text-body-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft aria-hidden className="size-4"/>{inbox($ => $.page.title)}
      </AppLink>
      <h1 className="text-body font-semibold">{t($ => $.inbox.title)}</h1>
      <Button className="ms-auto" type="button" size="icon-sm" variant="ghost" aria-label={t($ => $.execution.refresh)}
        disabled={query.isFetching} onClick={() => void client.invalidateQueries({queryKey:workflowKeys.all(wsId)})}><RefreshCw/></Button>
    </header>
    <div className="grid min-h-0 flex-1 grid-rows-[auto_minmax(0,1fr)] md:grid-cols-[minmax(230px,30%)_1fr] md:grid-rows-1">
      <div className="flex min-h-0 min-w-0 flex-col border-b md:border-e md:border-b-0">
        <div className="flex gap-1 p-2">
          {[false,true].map(all => <Button key={String(all)} type="button" size="sm"
            variant={team === all ? "brandSubtle" : "ghost"} aria-pressed={team === all}
            onClick={() => setTeam(all)}>{all ? t($ => $.inbox.team) : t($ => $.inbox.mine)}</Button>)}
        </div>
        <WorkflowRefreshNotice failed={query.isError} onRetry={() => void query.refetch()}/>
        <div className="flex max-h-36 min-h-0 gap-1 overflow-auto px-2 pb-2 md:block md:max-h-none">
          {rows.map(item => <button key={item.issue_id} type="button" aria-pressed={item === row}
            onClick={() => select(item)}
            className="w-56 shrink-0 space-y-1 rounded-lg border border-transparent p-3 text-start hover:bg-accent focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring aria-pressed:border-brand/30 aria-pressed:bg-brand/5 md:w-full">
            <span className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
              {item.identifier}<span className="text-brand">{t($ => $.library.round,{count:item.round})}</span>
            </span>
            <span className="line-clamp-2 break-words text-body-sm font-medium">{item.title}</span>
            <span className="block truncate text-caption text-muted-foreground">{item.parent_title}</span>
            <ReviewWait since={item.in_review_at}/>
          </button>)}
          {query.hasNextPage && <Button type="button" size="sm" variant="ghost"
            disabled={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>{t($ => $.library.more)}</Button>}
        </div>
      </div>
      <div className="min-w-0 overflow-y-auto p-4 md:p-6">
        {query.isPending && <p role="status">{t($ => $.execution.loading)}</p>}
        {query.isSuccess && !row && <div className="mx-auto mt-12 max-w-sm space-y-3 text-center text-body-sm text-muted-foreground">
          <ClipboardCheck aria-hidden className="mx-auto size-7"/>
          <p>{team ? t($ => $.inbox.empty) : t($ => $.library.noMine)}</p>
          {!team && <Button size="sm" variant="outline" onClick={() => setTeam(true)}>{t($ => $.inbox.team)}</Button>}
        </div>}
        {!row && rows.length > 0 && <p role="status" className="text-body-sm text-muted-foreground">{t($ => $.inbox.selectNext)}</p>}
        <ReviewDetail wsId={wsId} row={row}/>
      </div>
    </div>
  </section>;
}

function ReviewDetail({ wsId, row }: { wsId: string; row?: QueueRow }) {
  const { t } = useT("workflowOrchestration");
  const paths = useWorkspacePaths();
  const id = row?.document_id ?? "";
  const doc = useQuery({
    queryKey: [...workflowKeys.all(wsId), "reference", id],
    queryFn: () => workflowApi.get(id),
    enabled: !!id,
    refetchInterval: 30_000,
  });
  const status = useQuery({...workflowExecutionOptions(wsId,id), enabled:!!id});
  const execution = status.data;
  const { draftProps } = useDecisionCards(wsId, id, execution);
  if (!row) return null;
  const retry = () => { void doc.refetch(); void status.refetch(); };
  const failed = doc.isError || status.isError;
  if (execution && doc.data?.activePlanHash && doc.data.activePlanHash !== execution.planHash) {
    return <ReviewPlanRefresh referenceId={id} graphHash={doc.data.activePlanHash} planHash={execution.planHash} failed={failed} onRetry={retry}/>;
  }
  const graph = doc.data?.activeGraph;
  const live = execution?.nodes.find(item => item.issueId === row.issue_id);
  const node = graph?.nodes.find(item => item.id === live?.nodeId);
  return <div className="mx-auto max-w-3xl space-y-4">
    {doc.data?.issueId && <AppLink href={paths.issueDetail(issueRouteRef({ id: doc.data.issueId, identifier: null }))}
      className="text-body-sm text-muted-foreground hover:underline">{row.parent_title}</AppLink>}
    <WorkflowRefreshNotice failed={failed} onRetry={retry}/>
    {doc.isPending || status.isPending ? <p role="status">{t($ => $.execution.loading)}</p>
      : execution && node && graph ? <div className="space-y-3 rounded-xl border border-surface-border bg-surface p-4">
        <JoinSummary execution={execution} graph={graph} nodeId={node.id}/>
        <WorkflowNodeProgress {...draftProps(node.id)} wsId={wsId} referenceId={id}
          execution={execution} graph={graph} node={node} disabled={failed}
          issueBatch={{facts:execution.issueFacts, pending:false, failed, retry}}/>
      </div> : <AppLink href={paths.issueDetail(issueRouteRef({ id: row.issue_id, identifier: row.identifier }))} className="text-brand hover:underline">{t($ => $.progress.viewSubtask)}</AppLink>}
  </div>;
}

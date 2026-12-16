"use client";

import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { ChevronRight, ListChecks as ClipboardCheck } from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import { useCurrentMember } from "@multica/core/permissions";
import { useWorkspacePaths } from "@multica/core/paths";
import { workflowApi, workflowConfigOptions, workflowKeys } from "@multica/core/seeyon/workflows";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";

export function useReviews(wsId: string, team: boolean) {
  const userId = useAuthStore(s => s.user?.id);
  const view = team ? "decisions" : "assigned";
  return useInfiniteQuery({
    queryKey: [...workflowKeys.all(wsId), "library", view, userId],
    queryFn: ({ pageParam }) => workflowApi.library(view, "", pageParam),
    initialPageParam: "",
    getNextPageParam: last => last.next || undefined,
    refetchInterval: 30_000,
    staleTime: 10_000,
    retry: false,
  });
}

export function ReviewInboxEntry({ wsId, active = false }: { wsId: string; active?: boolean }) {
  const { role } = useCurrentMember(wsId);
  const enabled = !!role && role !== "guest";
  const config = useQuery({ ...workflowConfigOptions(wsId), enabled, retry: false });
  return enabled && config.data?.supports_workflow_decisions ? <ReviewLink wsId={wsId} active={active} /> : null;
}

function ReviewLink({ wsId, active }: { wsId: string; active: boolean }) {
  const { t } = useT("workflowOrchestration");
  const paths = useWorkspacePaths();
  const { data } = useReviews(wsId, false);
  const page = data?.pages[0];
  return <AppLink href={paths.inbox() + "?view=workflow"} aria-current={active ? "page" : undefined}
    className="flex shrink-0 items-center gap-2 border-b px-3 py-2 text-body-sm font-medium hover:bg-accent aria-[current=page]:bg-surface-selected aria-[current=page]:text-foreground focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring">
    <ClipboardCheck aria-hidden className="size-4 text-brand"/>
    <span className="min-w-0 flex-1 truncate">{t($ => $.inbox.title)}</span>
    {!!page?.items.length && <span className="rounded-md bg-brand/10 px-1.5 text-caption text-brand">{page.items.length}{page.next && "+"}</span>}
    <ChevronRight aria-hidden className="size-3.5 text-muted-foreground"/>
  </AppLink>;
}

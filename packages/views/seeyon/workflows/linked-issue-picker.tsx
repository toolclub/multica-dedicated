"use client";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link2, X } from "@multica/ui/icons";
import { childIssuesOptions } from "@multica/core/issues/queries";
import type { WorkflowNode } from "@multica/core/seeyon/workflows";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogDescription } from "@multica/ui/components/ui/dialog";
import { LinkedIssueSummary, type WorkflowIssueBatch } from "./linked-issue-summary";
import { useWorkflowCopy } from "./copy";
export function LinkedIssuePicker({ wsId, value, onChange, disabled, parentIssueId, linkedIssueIds = [], plannedAssignee, batch, linkUnavailable = false }: {
  wsId: string;
  value?: string;
  linkUnavailable?:boolean;
  onChange: (id?: string) => void;
  disabled: boolean;
  parentIssueId?: string;
  linkedIssueIds?: string[];
  plannedAssignee?: WorkflowNode["assignee"];
  batch?: WorkflowIssueBatch;
}) {
  const c = useWorkflowCopy();
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const { data: children = [], isPending, isError, refetch } = useQuery({
    ...childIssuesOptions(wsId, parentIssueId ?? ""),
    enabled: open && !!parentIssueId,
    staleTime: 0,
  });
  const choices = children.filter((issue) =>
    !linkedIssueIds.includes(issue.id) &&
    `${issue.identifier} ${issue.title}`.toLocaleLowerCase().includes(search.toLocaleLowerCase()),
  );
  return (
    <div className="space-y-2 rounded-xl border border-surface-border bg-background p-3">
      <p className="text-caption font-medium">{c.issue}</p>
      <LinkedIssueSummary wsId={wsId} issueId={value} showAction plannedAssignee={plannedAssignee} batch={batch} linkUnavailable={linkUnavailable} />
      {!value && !linkUnavailable && <p className="text-caption text-muted-foreground">{c.issueHint}</p>}
      {!disabled && (
        <details className="pt-1">
          <summary className="cursor-pointer text-caption text-muted-foreground hover:text-foreground">{c.repairIssue}</summary>
          {!parentIssueId && <p className="mt-2 text-caption text-muted-foreground">{c.linkParentFirst}</p>}
          <div className="mt-2 flex gap-1">
            <Button variant="outline" size="sm" className="min-w-0 flex-1 justify-start" disabled={!parentIssueId} onClick={() => { setSearch(""); setOpen(true); }}>
              <Link2 className="size-3.5 shrink-0" />
              <span className="truncate">{value ? c.changeIssue : c.chooseIssue}</span>
            </Button>
            {value && <Button variant="ghost" size="icon-sm" aria-label={c.unlinkIssue} onClick={() => onChange(undefined)}><X className="size-3.5" /></Button>}
          </div>
        </details>
      )}
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent>
          <DialogHeader><DialogTitle>{c.childIssues}</DialogTitle><DialogDescription>{c.linkRestriction}</DialogDescription></DialogHeader>
          <Input aria-label={c.chooseIssue} value={search} onChange={(e) => setSearch(e.target.value)} />
          <div className="max-h-72 space-y-1 overflow-y-auto">
            {isPending ? <p role="status">{c.loading}</p> : isError ? <Button variant="outline" onClick={() => void refetch()}>{c.retry}</Button> : choices.length ? choices.map((issue) => (
              <Button key={issue.id} variant={issue.id === value ? "secondary" : "ghost"} className="h-auto w-full justify-start py-2 text-left" onClick={() => { onChange(issue.id); setOpen(false); }}>
                <span className="shrink-0 text-caption text-muted-foreground">{issue.identifier}</span><span className="min-w-0 truncate">{issue.title}</span>
              </Button>
            )) : <p className="py-4 text-caption text-muted-foreground">{c.noAvailableChildren}</p>}
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}

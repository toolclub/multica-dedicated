"use client";

import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ListChecks as ClipboardCheck, ExternalLink, FileText, Paperclip, X } from "@multica/ui/icons";
import { deriveChecksStatus, deriveMergeStatus, issuePullRequestsOptions } from "@multica/core/github";
import type { GitHubPullRequest } from "@multica/core/types";
import { issueAttachmentsOptions } from "@multica/core/issues/queries";
import { toUploadResult } from "@multica/core/hooks/use-file-upload";
import type { WorkflowAcceptanceEvidence } from "@multica/core/seeyon/workflows";
import { useDownloadAttachment } from "../../editor/use-download-attachment";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";
import { useOpenAttachment } from "../../issues/components/deliverables/use-open-attachment";
import { WorkflowDetails } from "./workflow-details";
import { WorkflowRefreshNotice } from "./refresh-notice";

const maxEvidenceItems = 16;

type EvidenceProps = {
  issueId?: string;
  value: WorkflowAcceptanceEvidence;
  onChange: (value: WorkflowAcceptanceEvidence) => void;
  canChoose: boolean;
  preview?: boolean;
  accepted?: WorkflowAcceptanceEvidence | null;
};

function checkKind(pr: GitHubPullRequest) {
  return pr.snapshot_stale ? "unavailable" : deriveChecksStatus(pr).kind;
}

function PullRequestCheck({ pr }: { pr: GitHubPullRequest }) {
  const { t } = useT("issues");
  const { t: workflowT } = useT("workflowOrchestration");
  const checks = checkKind(pr);
  const labels = {
    passed: t($=>$.detail.pull_request_verdict_passed), failed: workflowT($=>$.progress.checkFailed),
    pending: workflowT($=>$.progress.checkPending), none:t($=>$.detail.pull_request_checks_none),
    unavailable: workflowT($=>$.progress.checkUnknown),
  };
  const conflict = !pr.snapshot_stale && deriveMergeStatus(pr).kind === "conflicting";
  return <span className={checks === "failed" || conflict ? "text-destructive" : "text-muted-foreground"}>
    {pr.snapshot_stale ? t($=>$.detail.pull_request_snapshot_stale_unknown) : labels[checks]}
    {conflict && <> · {t($ => $.detail.pull_request_merge_conflicting)}</>}
  </span>;
}

function RecordedAttachment({file}: {file:{id:string;label?:string}}) {
  const download = useDownloadAttachment();
  return <Button type="button" variant="link" size="xs" className="max-w-full px-0 text-brand" onClick={() => void download(file.id)}>
    <FileText aria-hidden="true"/><span className="truncate">{file.label || file.id}</span>
  </Button>;
}

export function IssueOutputEvidence(props: EvidenceProps) {
  const { t } = useT("workflowOrchestration");
  const [open, setOpen] = useState(() => !!(props.canChoose && (props.value.merge_requests?.length || props.value.attachments?.length || props.value.note)));
  const preview = !!props.issueId && props.canChoose && props.preview !== false;
  const files = useQuery({ ...issueAttachmentsOptions(props.issueId ?? ""), enabled: preview, refetchInterval: 30_000 });
  const prs = useQuery({ ...issuePullRequestsOptions(props.issueId ?? ""), enabled: preview, refetchInterval: 30_000 });
  const requests = prs.data?.pull_requests ?? [];
  const attachments = files.data ?? [];
  const risks = requests.filter(pr => checkKind(pr) !== "passed" || deriveMergeStatus(pr).kind === "conflicting");
  const passed = requests.filter(pr => checkKind(pr) === "passed").length;
  const highlighted = risks.find(pr => checkKind(pr) === "failed" || (!pr.snapshot_stale && deriveMergeStatus(pr).kind === "conflicting"))
    ?? risks[0] ?? requests[0];
  const failed = files.isError || prs.isError;
  const summary = !open && preview && !failed && files.isSuccess && prs.isSuccess &&
    <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 ps-5.5 text-caption font-normal text-muted-foreground">
      {requests.length || attachments.length ? t($ => $.inbox.outputs, {files:attachments.length, mrs:requests.length}) : t($ => $.progress.noOutputs)}
      {requests.length > 1 && <span>{t($ => $.inbox.ci,{passed,total:requests.length})}</span>}
      {highlighted ? <>
        <span className="max-w-full truncate">{highlighted.repo_name} #{highlighted.number}</span>
        {highlighted.head_sha && <code>{highlighted.head_sha.slice(0,8)}</code>}
        <PullRequestCheck pr={highlighted}/>
      </> : <span className="truncate">{attachments[0]?.filename}</span>}
    </span>;
  return <>
    {props.accepted && <section className="min-w-0 space-y-1 py-1 text-label leading-5 [overflow-wrap:anywhere]" aria-label={t($ => $.progress.receipt)}>
      <h4 className="flex items-center gap-2 font-medium">
        <ClipboardCheck aria-hidden="true" className="size-3.5 text-success"/>
        {t($ => $.progress.receipt)}
      </h4>
      <div className="min-w-0 space-y-1 ps-5.5">
        {props.accepted.note && <p className="whitespace-pre-wrap leading-relaxed text-foreground">{props.accepted.note}</p>}
        {props.accepted.attachments?.map(file => <RecordedAttachment key={file.id} file={file}/>)}
        {props.accepted.merge_requests?.map(pr => <p key={pr.url} className="break-all">
          <a className="text-brand hover:underline" href={pr.url} target="_blank" rel="noreferrer">{pr.url}</a>
          {pr.head_sha && <code className="ms-1 rounded-sm bg-muted px-1 text-caption">{pr.head_sha}</code>}
        </p>)}
      </div>
    </section>}
    {preview && !open && <WorkflowRefreshNotice failed={failed} onRetry={()=>{void files.refetch();void prs.refetch();}}/>}
    {props.issueId && <WorkflowDetails icon={Paperclip} open={open} onToggle={event => setOpen(event.currentTarget.open)}
      label={props.canChoose ? t($ => $.progress.selectEvidence) : t($ => $.progress.outputs)}>
      {open && <IssueOutputList {...props} issueId={props.issueId}/>}
    </WorkflowDetails>}
    {summary}
  </>;
}

type CitationProps = { onCite?: (text: string) => void; remaining?: number };

export function WorkflowIssueCitations({issueId, onCite, remaining}: CitationProps & {issueId:string}) {
  const { t } = useT("workflowOrchestration");
  const [open,setOpen]=useState(false);
  return <WorkflowDetails icon={Paperclip} label={t($=>$.progress.linkSource)}
    className="me-auto max-w-full open:w-full" onToggle={event=>setOpen(event.currentTarget.open)}>
    {open && <IssueOutputList issueId={issueId} canChoose={false} onCite={onCite} remaining={remaining}/>}
  </WorkflowDetails>;
}

function IssueOutputList({ issueId, value = {}, onChange, canChoose, onCite, remaining }: Partial<EvidenceProps> & {issueId: string} & CitationProps) {
  const { t } = useT("workflowOrchestration");
  const files = useQuery(issueAttachmentsOptions(issueId));
  const prs = useQuery(issuePullRequestsOptions(issueId));
  const fileCount = value.attachments?.length ?? 0;
  const mrCount = value.merge_requests?.length ?? 0;
  const changed = [
    ...(files.isSuccess ? value.attachments?.filter(file => !files.data.some(item => item.id === file.id)).map(file => ({
      label: file.label ?? file.id,
      clear: () => onChange?.({ ...value, attachments: value.attachments?.filter(item => item.id !== file.id) }),
    })) ?? [] : []),
    ...(prs.isSuccess ? value.merge_requests?.filter(mr => !prs.data.pull_requests.some(item =>
      item.html_url === mr.url && (item.head_sha ?? "") === (mr.head_sha ?? ""))).map(mr => ({
      label: [mr.url, mr.head_sha].filter(Boolean).join(" · "),
      clear: () => onChange?.({ ...value, merge_requests: value.merge_requests?.filter(item => item.url !== mr.url) }),
    })) ?? [] : []),
  ];
  const viewer = useOpenAttachment();
  const [where,setWhere]=useState("");
  const citationButton = (label:string, url:string) => {
    if (!onCite) return null;
    const title = label.replaceAll("\\", "\\\\").replaceAll("[", "\\[").replaceAll("]", "\\]");
    const href = url.replaceAll("<","%3C").replaceAll(">","%3E");
    const citation = `[${title}](<${href}>)` + (where.trim() ? "\n" + where.trim().split(/\r?\n/).map(line=>"> "+line).join("\n") : "");
    const tooLong = remaining !== undefined && citation.length > remaining;
    return <Button type="button" size="xs" variant="outline" disabled={tooLong} title={tooLong ? t($=>$.progress.reasonLimit) : undefined}
      aria-label={t($=>$.progress.citeSource,{name:label})} onClick={()=>onCite(citation)}>{t($=>$.progress.cite)}</Button>;
  };
  return <>
    <div className="space-y-2 py-1 text-label leading-5">
      {(files.isPending || prs.isPending) && <p role="status">{t($ => $.execution.loading)}</p>}
      {onCite && <label className="block">{t($=>$.progress.sourceLocation)}
        <Input value={where} maxLength={1000} onChange={event=>setWhere(event.target.value)}/>
      </label>}
      <WorkflowRefreshNotice failed={files.isError || prs.isError} onRetry={() => { void files.refetch(); void prs.refetch(); }} />
      {canChoose && (fileCount > 0 || mrCount > 0) && <p className="text-muted-foreground" role="status">
        {t($ => $.progress.evidenceCount, { files: fileCount, mrs: mrCount, limit: maxEvidenceItems })}
      </p>}
      {canChoose && changed.map(item => <div key={item.label} className="flex items-center gap-1 text-warning" role="alert">
        <span className="min-w-0 break-all">{t($ => $.progress.changedEvidence)} · {item.label}</span>
        <Button type="button" variant="ghost" size="xs" onClick={item.clear}><X aria-hidden="true"/>{t($ => $.progress.removeEvidence)}</Button>
      </div>)}
      {files.data?.map(file => <div className="flex min-w-0 items-center gap-2" key={file.id}>
        {canChoose && onChange && <Checkbox className="size-3.5 shrink-0" aria-label={file.filename} disabled={fileCount >= maxEvidenceItems && !value.attachments?.some(item => item.id === file.id)} checked={!!value.attachments?.some(item => item.id === file.id)}
          onCheckedChange={checked => onChange({ ...value, attachments: checked
            ? [...(value.attachments ?? []), { id: file.id }] : value.attachments?.filter(item => item.id !== file.id) })}/>}
        <Button size="xs" variant="link" className="min-w-0" onClick={() => viewer.open(file)}><FileText/><span className="truncate">{file.filename}</span></Button>
        {citationButton(file.filename,toUploadResult(file).markdownLink)}
      </div>)}
      {prs.data?.pull_requests.map(pr => <div className="flex min-w-0 flex-wrap items-center gap-2" key={pr.id}>
        {canChoose && onChange && <Checkbox className="size-3.5 shrink-0" aria-label={pr.title} disabled={mrCount >= maxEvidenceItems && !value.merge_requests?.some(item => item.url === pr.html_url)}
          checked={!!value.merge_requests?.some(item => item.url === pr.html_url && (item.head_sha ?? "") === (pr.head_sha ?? ""))}
          onCheckedChange={checked => onChange({ ...value, merge_requests: checked
            ? [...(value.merge_requests ?? []).filter(item => item.url !== pr.html_url), { url: pr.html_url, ...(pr.head_sha && { head_sha: pr.head_sha }) }] : value.merge_requests?.filter(item => item.url !== pr.html_url) })}/>}
        <a className="inline-flex items-center gap-1 text-brand hover:underline" href={pr.html_url} target="_blank" rel="noreferrer"><ExternalLink className="size-3 shrink-0"/>{pr.repo_name} #{pr.number} · {pr.title}</a>
        {pr.head_sha && <code title={pr.head_sha}>{pr.head_sha.slice(0, 8)}</code>}
        <PullRequestCheck pr={pr}/>
        {citationButton(pr.repo_name+" #"+pr.number,pr.html_url)}
      </div>)}
      {files.isSuccess && prs.isSuccess && !files.data.length && !prs.data.pull_requests.length && <p className="text-caption text-muted-foreground">{t($ => $.progress.noOutputs)}</p>}
      {canChoose && onChange && <label className="block space-y-1.5">{t($ => $.progress.acceptanceNote)}
        <Textarea className="mt-1.5 bg-background focus-visible:border-brand/70 focus-visible:ring-2 focus-visible:ring-brand/15" value={value.note ?? ""} maxLength={2000} rows={2} onChange={e => onChange({ ...value, note: e.target.value })}/>
      </label>}
    </div>
    {viewer.modal}
  </>;
}

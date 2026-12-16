"use client";

import { useAuthStore } from "@multica/core/auth";
import { useCommentDraftStore, type CommentDraftKey } from "@multica/core/issues/stores";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { useIssueTimeline } from "../../issues/hooks/use-issue-timeline";
import { CommentInput } from "../../issues/components/comment-input";
import { descriptionPreview } from "../../issues/components/description-preview";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { WorkflowIssueCitations } from "./issue-output-evidence";

export function NodeDiscussion({issueId, nodeId, round, onSend, onSettled}: {
  issueId: string;
  nodeId: string;
  round: number;
  onSend: () => void;
  onSettled: (saved: boolean) => Promise<void>;
}) {
  const { t } = useT("workflowOrchestration");
  const paths = useWorkspacePaths();
  const userId = useAuthStore(state => state.user?.id);
  // Decision evidence can link only to a persisted comment.
  const { timeline, submitComment } = useIssueTimeline(issueId, userId, undefined, { persistedOnly: true });
  const recent = timeline.filter(item => item.type === "comment" && !item.deleted_at && item.content?.trim()).slice(-3).reverse();
  const draftKey: CommentDraftKey = `new:${issueId}:workflow:${nodeId}:${round}`;
  return <section data-testid="workflow-node-discussion" aria-label={t($=>$.progress.discussion)} className="space-y-2 border-t border-surface-border pt-3">
    <h4 className="text-caption font-medium">{t($=>$.progress.discussion)}</h4>
    {recent.length > 0 && <ul className="space-y-1">
      {recent.map(item=><li key={item.id}>
        <AppLink className="line-clamp-2 break-words text-caption text-brand hover:underline"
          href={`${paths.issueDetail(issueRouteRef({ id: issueId, identifier: null }))}#comment-${encodeURIComponent(item.id)}`}>
          {item.actor_name && <strong>{item.actor_name} · </strong>}{descriptionPreview(item.content ?? "")}
        </AppLink>
      </li>)}
    </ul>}
    <WorkflowIssueCitations issueId={issueId} onCite={text=>useCommentDraftStore.getState().appendToDraftContent(draftKey,text)}/>
    <CommentInput key={draftKey} issueId={issueId} draftKey={draftKey} startEditing onSubmit={async (...args) => {
      onSend();
      let saved = false;
      try {
        const id = await submitComment(...args);
        saved = !!id;
        return id;
      } finally { await onSettled(saved); }
    }}/>
  </section>;
}

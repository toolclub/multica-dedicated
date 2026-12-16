import { isDeletedComment } from "../../issues/comment-deletion";
import type { AgentTask, TimelineEntry } from "../../types";

function isDirectDeliveryRun(issueId: string, run: AgentTask, runsById: ReadonlyMap<string, AgentTask>): boolean {
  const seen = new Set<string>();
  let source: AgentTask | undefined = run;
  while (source && !seen.has(source.id)) {
    if (source.issue_id !== issueId || source.kind !== "direct" || source.wakeup_id
      || source.trigger_comment_id || source.trigger_summary || source.coalesced_comment_ids?.length
      || source.delivered_comment_ids?.length || source.attribution?.evidence?.kind === "comment") return false;
    const sourceId: string | undefined = source.attribution?.rerun_of_task_id
      ?? source.attribution?.retry_of_task_id ?? source.parent_task_id;
    if (!sourceId) return true;
    seen.add(source.id);
    source = runsById.get(sourceId);
  }
  return false;
}

function isLater(
  candidate: { created_at: string; id: string },
  current: { created_at: string; id: string },
): boolean {
  const timeDelta = Date.parse(candidate.created_at) - Date.parse(current.created_at);
  return timeDelta > 0 || (timeDelta === 0 && candidate.id > current.id);
}

export function selectDelivery(
  issueId: string,
  runs: readonly AgentTask[],
  timeline: readonly TimelineEntry[],
): TimelineEntry | undefined {
  const runsById = new Map(runs.map((run) => [run.id, run]));
  const eligibleRuns = new Map(runs
    .filter((run) => run.status === "completed" && isDirectDeliveryRun(issueId, run, runsById))
    .map((run) => [run.id, run]));
  let latest: { run: AgentTask; comment: TimelineEntry } | undefined;
  for (const comment of timeline) {
    if (comment.type !== "comment" || comment.comment_type !== "comment"
      || comment.actor_type !== "agent" || comment.parent_id != null || isDeletedComment(comment)
      || (!comment.content?.trim() && !comment.attachments?.length)) continue;
    const run = comment.source_task_id ? eligibleRuns.get(comment.source_task_id) : undefined;
    if (!run || run.agent_id !== comment.actor_id) continue;
    if (!latest || isLater(run, latest.run)
      || (run.id === latest.run.id && isLater(comment, latest.comment))) {
      latest = { run, comment };
    }
  }
  return latest?.comment;
}

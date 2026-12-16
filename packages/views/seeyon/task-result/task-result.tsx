import { useId, useMemo } from "react";
import { FileText } from "@multica/ui/icons";
import { selectDelivery } from "@multica/core/seeyon/task-result";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { descriptionPreview } from "../../issues/components/description-preview";
import { useOpenAttachment } from "../../issues/components/deliverables/use-open-attachment";

export function TaskResult({
  issueId, runs, timeline, onLocate,
}: {
  issueId: string;
  runs?: readonly AgentTask[];
  timeline: readonly TimelineEntry[];
  onLocate: (origin: { kind: "comment"; commentId: string }) => void;
}) {
  const delivery = useMemo(() => runs && selectDelivery(issueId, runs, timeline), [issueId, runs, timeline]);
  return delivery ? <DeliveryResult delivery={delivery} onLocate={onLocate} /> : null;
}

function DeliveryResult({
  delivery, onLocate,
}: {
  delivery: TimelineEntry;
  onLocate: (origin: { kind: "comment"; commentId: string }) => void;
}) {
  const { t } = useT("issues");
  const headingId = useId();
  const { open, modal } = useOpenAttachment();
  const preview = descriptionPreview(delivery.content ?? "");

  return (
    <section aria-labelledby={headingId} className="mt-6 min-w-0 rounded-lg border border-border p-3">
      <div className="flex items-center justify-between gap-2">
        <h2 id={headingId} className="text-body font-medium">{t(($) => $.task_result.title)}</h2>
        <Button
          type="button"
          size="xs"
          variant="ghost"
          onClick={() => onLocate({ kind: "comment", commentId: delivery.id })}
        >
          {t(($) => $.task_result.view_original)}
        </Button>
      </div>
      {preview && <p className="mt-1 line-clamp-3 break-words text-body">{preview}</p>}
      {!!delivery.attachments?.length && (
        <ul className="mt-2 flex flex-wrap gap-1.5">
          {delivery.attachments.map((attachment) => (
            <li key={attachment.id} className="min-w-0 max-w-full">
              <Button type="button" size="xs" variant="outline" className="max-w-full" onClick={() => open(attachment)}>
                <FileText data-icon="inline-start" />
                <span className="truncate">{attachment.filename}</span>
              </Button>
            </li>
          ))}
        </ul>
      )}
      {modal}
    </section>
  );
}

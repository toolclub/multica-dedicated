import "./workflow-mark.css";

/** Motion identifies the reference document; it never implies task execution. */
export function WorkflowMark() {
  return (
    <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-brand/10 text-brand" aria-hidden="true">
      <svg viewBox="0 0 28 28" className="size-6" fill="none">
        <path d="M6 14H11L17 6H22M11 14L17 22H22" stroke="currentColor" strokeWidth="1.5" opacity=".3" />
        <path className="seeyon-workflow-path" d="M6 14H11L17 6H22M11 14L17 22H22" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" />
        <circle cx="5" cy="14" r="3" fill="currentColor" />
        <rect x="20" y="3" width="6" height="6" rx="2" fill="currentColor" />
        <rect x="20" y="19" width="6" height="6" rx="2" fill="currentColor" />
      </svg>
    </span>
  );
}

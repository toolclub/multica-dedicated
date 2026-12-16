import type { useT } from "../../i18n";

type AgentsT = ReturnType<typeof useT<"agents">>["t"];

export function executionStopPending(task: {
  status: string;
  execution_stop_pending?: boolean;
}): boolean {
  return task.status === "cancelled" && task.execution_stop_pending === true;
}

export function executionStopPendingLabel(
  task: { status: string; execution_stop_pending?: boolean },
  t: AgentsT,
): string | null {
  return executionStopPending(task)
    ? t(($) => $.task_failure.execution_stop_pending)
    : null;
}

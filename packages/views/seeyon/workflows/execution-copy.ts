import { useMemo } from "react";
import { useT } from "../../i18n";
import english from "../../locales/en/workflowOrchestration.json";

export type ExecutionCopy = typeof english.execution;
export function useExecutionCopy(): ExecutionCopy {
  const { t } = useT("workflowOrchestration");
  return useMemo(
    () =>
      Object.fromEntries(
        Object.keys(english.execution).map((key) => [
          key,
          t(($) => $.execution[key as keyof ExecutionCopy]),
        ]),
      ) as ExecutionCopy,
    [t],
  );
}
